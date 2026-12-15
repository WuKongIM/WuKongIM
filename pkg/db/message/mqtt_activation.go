package message

import (
	"context"
	"math"
	"strings"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/rowcodec"
	"github.com/WuKongIM/WuKongIM/pkg/quorumlog"
)

func mqttActivationKey(key ChannelKey) []byte {
	return encodeMessageSystemPrefix(key, messageSystemIDMQTTActivation)
}

func decodeMQTTActivation(key, value []byte) (DurableProposalManifest, error) {
	if len(value) != rowcodec.EnvelopeLen(durableProposalRecordSize) {
		return DurableProposalManifest{}, dberrors.ErrCorruptValue
	}
	env, err := rowcodec.UnwrapBorrowed(key, value)
	if err != nil {
		return DurableProposalManifest{}, err
	}
	if env.Version != 1 || env.Codec != rowcodec.CodecFixed || env.Flags != rowcodec.FlagChecksum {
		return DurableProposalManifest{}, dberrors.ErrCorruptValue
	}
	r, err := decodeDurableProposalRecord(env.Payload)
	if err != nil || r.manifest.Version != quorumlog.MQTTSourceProposalManifestVersion {
		return DurableProposalManifest{}, dberrors.ErrCorruptValue
	}
	return r.manifest, nil
}

func loadMQTTActivation(view proposalReadView, key ChannelKey) (DurableProposalManifest, bool, error) {
	k := mqttActivationKey(key)
	b, ok, err := view.Get(k)
	if err != nil || !ok {
		return DurableProposalManifest{}, ok, err
	}
	m, err := decodeMQTTActivation(k, b)
	return m, err == nil, err
}

// mqttActivationEvidence is read under checkpoint ownership or one pinned
// snapshot. Separate uncoordinated reads could straddle materialization.
type mqttActivationEvidence struct {
	// manifest identifies the first control, including while it is uncommitted.
	manifest DurableProposalManifest
	present  bool
	// source is materialized only when the same view's HW covers the control.
	source            MQTTSourceState
	sourcePresent     bool
	checkpoint        Checkpoint
	checkpointPresent bool
}

// readMQTTActivationEvidence rejects missing or contradictory projections; it
// never repairs them from a checkpoint or treats a local marker as authority.
func readMQTTActivationEvidence(view proposalReadView, key ChannelKey) (mqttActivationEvidence, error) {
	var out mqttActivationEvidence
	keyScratch := borrowKeyScratch()
	defer releaseKeyScratch(keyScratch)
	sysPrefix := appendMessageTableKey(keyScratch[:0], key, keycodec.SpaceSystem)
	prefixLen := len(sysPrefix)

	k := keycodec.AppendUint16(sysPrefix[:prefixLen], messageSystemIDMQTTActivation)
	b, ok, err := view.Get(k)
	if err != nil {
		return out, err
	}
	if ok {
		out.manifest, err = decodeMQTTActivation(k, b)
		if err != nil {
			return out, err
		}
		out.present = true
	}

	k = keycodec.AppendUint16(sysPrefix[:prefixLen], messageSystemIDMQTTSource)
	b, ok, err = view.Get(k)
	if err != nil {
		return out, err
	}
	out.sourcePresent = ok
	if ok {
		out.source, err = decodeMQTTSourceState(k, b)
		if err != nil {
			return out, err
		}
	}

	k = keycodec.AppendUint16(sysPrefix[:prefixLen], messageSystemIDCheckpoint)
	b, ok, err = view.Get(k)
	if err != nil {
		return out, err
	}
	out.checkpointPresent = ok
	if ok {
		out.checkpoint, err = decodeCheckpoint(b)
		if err != nil {
			return out, err
		}
	}
	if out.sourcePresent && (!ok || validateCheckpoint(out.checkpoint) != nil || out.source.CopiedThrough > out.checkpoint.HW) {
		return out, dberrors.ErrCorruptState
	}
	if !out.present {
		if strings.HasPrefix(out.source.Generation, "mqtt-log-v1:") {
			return out, dberrors.ErrCorruptState
		}
		return out, nil
	}
	if !ok || validateCheckpoint(out.checkpoint) != nil {
		return out, dberrors.ErrCorruptState
	}
	committed := out.checkpoint.HW >= out.manifest.LastOffset
	if committed != out.sourcePresent {
		return out, dberrors.ErrCorruptState
	}
	if committed && (out.source.Generation != quorumlog.MQTTSourceGeneration(out.manifest.CommandID) || out.source.StartAfter != out.manifest.BaseOffset) {
		return out, dberrors.ErrCorruptState
	}
	return out, nil
}

// stageMQTTActivation projects exact controls and HW in their owning physical
// batch. keepThrough is MaxUint64 unless replacing/truncating an uncommitted
// suffix. The caller owns checkpointMu; new controls also own appendMu.
// When an MQTT activation or source key is staged, it returns a non-nil finish
// callback that the caller must invoke after the physical commit completes or
// aborts so database-wide MQTT absence witnesses remain fenced across commits.
func (e *channelEntry) loadMQTTActivationCached() (DurableProposalManifest, bool, error) {
	generation, stable := e.db.retentionReadGeneration()
	if stable && e.mqttActivationAbsentGen.Load() == generation+1 {
		return DurableProposalManifest{}, false, nil
	}
	keyScratch := borrowKeyScratch()
	defer releaseKeyScratch(keyScratch)
	key := e.appendKeyCache.appendSystemPrefix(keyScratch[:0], e.key, messageSystemIDMQTTActivation)
	var manifest DurableProposalManifest
	ok, err := e.db.engine.View(key, func(value []byte) error {
		var decErr error
		manifest, decErr = decodeMQTTActivation(key, value)
		return decErr
	})
	if err != nil {
		return DurableProposalManifest{}, false, err
	}
	if !ok && stable {
		if current, idle := e.db.retentionReadGeneration(); idle && current == generation {
			e.mqttActivationAbsentGen.Store(generation + 1)
		}
	}
	return manifest, ok, nil
}

func (e *channelEntry) stageMQTTActivation(batch *engine.Batch, checkpoint *Checkpoint, proposals []durableProposalRecord, keepThrough uint64) (func(), error) {
	hasControl := false
	for _, p := range proposals {
		hasControl = hasControl || p.manifest.Version == quorumlog.MQTTSourceProposalManifestVersion
	}
	if checkpoint == nil && !hasControl && keepThrough == math.MaxUint64 {
		return nil, nil
	}
	_, exists, err := e.loadMQTTActivationCached()
	if err != nil {
		return nil, err
	}
	if !exists && !hasControl {
		return nil, nil
	}
	var finish func()
	succeeded := false
	defer func() {
		if !succeeded && finish != nil {
			finish()
		}
	}()
	beginMutation := func() {
		if finish == nil {
			finish = e.db.beginRetentionMutation()
		}
		e.mqttActivationAbsentGen.Store(0)
		e.mqttSourceAbsentGen.Store(0)
	}
	current, err := readMQTTActivationEvidence(e.db.engine, e.key)
	if err != nil {
		return nil, err
	}
	candidate, present := current.manifest, current.present
	if present && candidate.LastOffset > keepThrough {
		if current.sourcePresent || current.checkpoint.HW >= candidate.LastOffset {
			return nil, dberrors.ErrConflict
		}
		present = false
		beginMutation()
		if err := batch.Delete(mqttActivationKey(e.key)); err != nil {
			return nil, err
		}
	}
	for _, p := range proposals {
		if p.manifest.Version != quorumlog.MQTTSourceProposalManifestVersion {
			continue
		}
		if !present {
			if current.sourcePresent {
				return nil, dberrors.ErrConflict
			}
			candidate, present = p.manifest, true
			beginMutation()
			key := mqttActivationKey(e.key)
			value := rowcodec.Wrap(key, 1, rowcodec.CodecFixed, rowcodec.FlagChecksum, encodeDurableProposalRecord(p))
			if err := batch.Set(key, value); err != nil {
				return nil, err
			}
		}
	}
	if !present {
		succeeded = true
		return finish, nil
	}
	next := current.checkpoint
	if checkpoint != nil {
		next = *checkpoint
	}
	if !current.checkpointPresent && checkpoint == nil {
		return nil, dberrors.ErrCorruptState
	}
	if next.HW < current.checkpoint.HW || validateCheckpoint(next) != nil {
		return nil, dberrors.ErrConflict
	}
	limit := candidate.BaseOffset
	if current.sourcePresent {
		limit = current.source.CopiedThrough
	}
	if b, ok, err := e.db.engine.Get(encodeRetentionStateKey(e.key)); err != nil {
		return nil, err
	} else if ok {
		r, err := decodeRetentionState(b)
		if err != nil {
			return nil, err
		}
		if r.PhysicalRetentionThroughSeq > limit {
			return nil, dberrors.ErrCorruptState
		}
	}
	if next.HW >= candidate.LastOffset && !current.sourcePresent {
		beginMutation()
		source := MQTTSourceState{Generation: quorumlog.MQTTSourceGeneration(candidate.CommandID), Revision: 1, StartAfter: candidate.BaseOffset, CopiedThrough: candidate.BaseOffset}
		key := mqttSourceKey(e.key)
		if err := batch.Set(key, encodeMQTTSourceState(key, source)); err != nil {
			return nil, err
		}
	}
	succeeded = true
	return finish, nil
}

// mqttActivationCheckpoint pins only activated/pending logs. Native checkpoints
// use one additional bounded marker lookup and do not allocate a snapshot.
func (l *ChannelLog) mqttActivationCheckpoint(ctx context.Context, source MQTTSourceState) (Checkpoint, bool, bool, error) {
	if err := ctx.Err(); err != nil {
		return Checkpoint{}, false, true, err
	}
	_, present, err := l.channelEntry.loadMQTTActivationCached()
	if err != nil {
		return Checkpoint{}, false, true, err
	}
	if !present && !strings.HasPrefix(source.Generation, "mqtt-log-v1:") {
		return Checkpoint{}, false, false, nil
	}
	view, err := l.db.engine.NewSnapshot()
	if err != nil {
		return Checkpoint{}, false, true, err
	}
	defer view.Close()
	evidence, err := readMQTTActivationEvidence(view, l.key)
	return evidence.checkpoint, evidence.checkpointPresent, true, err
}

func validateMQTTActivationBackup(key ChannelKey, hw uint64, entries []backupRawEntry, proposals map[uint64]durableProposalRecord) error {
	var activation DurableProposalManifest
	var source MQTTSourceState
	for _, entry := range entries {
		switch string(entry.Key) {
		case string(mqttActivationKey(key)):
			m, err := decodeMQTTActivation(entry.Key, entry.Value)
			if err != nil {
				return err
			}
			activation = m
		case string(mqttSourceKey(key)):
			s, err := decodeMQTTSourceState(entry.Key, entry.Value)
			if err != nil {
				return err
			}
			source = s
		}
	}
	var first DurableProposalManifest
	for _, p := range proposals {
		if p.manifest.Version == quorumlog.MQTTSourceProposalManifestVersion && (first.LastOffset == 0 || p.manifest.LastOffset < first.LastOffset) {
			first = p.manifest
		}
	}
	if first.LastOffset == 0 && activation.LastOffset == 0 && !strings.HasPrefix(source.Generation, "mqtt-log-v1:") {
		return nil
	}
	if activation.LastOffset == 0 || activation != first || activation.LastOffset > hw || source.Generation != quorumlog.MQTTSourceGeneration(activation.CommandID) || source.StartAfter != activation.BaseOffset || source.CopiedThrough > hw {
		return dberrors.ErrCorruptState
	}
	return nil
}
