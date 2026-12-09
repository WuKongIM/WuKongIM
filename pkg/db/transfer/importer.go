package transfer

import (
	"context"
	"errors"
	"fmt"

	"github.com/WuKongIM/WuKongIM/pkg/db"
	msgdb "github.com/WuKongIM/WuKongIM/pkg/db/message"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	defaultSubscriberBatchSize = 1024
	defaultMessageBatchSize    = 1024
	defaultMessageBatchBytes   = 4 << 20
)

// ImportBundle validates a WKDB import bundle and writes it through typed NodeStore APIs.
func ImportBundle(ctx context.Context, root string, store *db.NodeStore, opts ImportOptions) (ImportStats, error) {
	if store == nil {
		return ImportStats{}, fmt.Errorf("import bundle: nil target store")
	}
	opts = normalizeImportOptions(opts)
	stats, err := ValidateBundle(ctx, root, opts)
	if err != nil {
		return stats, err
	}
	manifest, err := LoadManifest(root)
	if err != nil {
		return stats, err
	}
	if _, err := validateHashSlotCount(manifest, opts); err != nil {
		return stats, err
	}
	if opts.RequireEmpty {
		if err := checkTargetEmpty(ctx, store); err != nil {
			return stats, err
		}
	}

	entries := groupManifestEntries(manifest)
	for _, kind := range []FileKind{
		FileKindMetaUsers,
		FileKindMetaDevices,
		FileKindMetaChannels,
		FileKindMetaSubscriberSequences,
		FileKindMetaSubscribers,
		FileKindMetaUserChannelMemberships,
		FileKindMetaUserCMDChannelMemberships,
		FileKindMetaChannelLatest,
		FileKindMetaPersonDirectoryTasks,
		FileKindMetaMessageUpdates,
		FileKindMetaAgentGroupPolicies,
		FileKindMetaAgentGroupMembers,
	} {
		for _, entry := range entries[kind] {
			if err := importMetaEntry(ctx, root, entry, store, opts, &stats); err != nil {
				return stats, err
			}
		}
	}

	channels := newMessageChannelStream(ctx, root, entries[FileKindMessageChannels], nil)
	defer channels.Close()
	messageState := newMessageImportState(ctx, store.Messages(), channels, opts, &stats)
	for _, entry := range entries[FileKindMessageMessages] {
		if err := importMessageEntry(ctx, root, entry, messageState); err != nil {
			return stats, messageState.abort(err)
		}
	}
	if err := messageState.finish(); err != nil {
		return stats, err
	}
	return stats, nil
}

func normalizeImportOptions(opts ImportOptions) ImportOptions {
	if opts.SubscriberBatchSize <= 0 {
		opts.SubscriberBatchSize = defaultSubscriberBatchSize
	}
	if opts.SubscriberBatchSize > 4096 {
		opts.SubscriberBatchSize = 4096
	}
	if opts.MessageBatchSize <= 0 {
		opts.MessageBatchSize = defaultMessageBatchSize
	}
	if opts.MessageBatchBytes <= 0 {
		opts.MessageBatchBytes = defaultMessageBatchBytes
	}
	return opts
}

func groupManifestEntries(manifest Manifest) map[FileKind][]FileEntry {
	entries := make(map[FileKind][]FileEntry)
	for _, entry := range manifest.Files {
		entries[entry.Kind] = append(entries[entry.Kind], entry)
	}
	return entries
}

func checkTargetEmpty(ctx context.Context, store *db.NodeStore) error {
	meta := store.Meta()
	if present, err := meta.HasSubscriberSequences(ctx); err != nil {
		return err
	} else if present {
		return fmt.Errorf("non-empty target: subscriber allocation sequence")
	}
	for _, table := range metadb.InspectTables() {
		nonEmpty, err := metaTableHasAnyRow(ctx, meta, table.Name)
		if err != nil {
			return err
		}
		if nonEmpty {
			return fmt.Errorf("non-empty target: meta table %q", table.Name)
		}
	}
	result, err := msgdb.InspectChannels(ctx, store.Messages(), msgdb.InspectMessageRequest{Limit: 1})
	if err != nil {
		return fmt.Errorf("inspect target message channels: %w", err)
	}
	if len(result.Rows) > 0 {
		return fmt.Errorf("non-empty target: message channels")
	}
	return nil
}

func metaTableHasAnyRow(ctx context.Context, meta *metadb.MetaDB, tableName string) (bool, error) {
	result, err := metadb.InspectScan(ctx, meta, metadb.InspectScanRequest{
		Table:         tableName,
		HashSlotCount: ^uint16(0),
		Limit:         1,
	})
	if err != nil {
		return false, fmt.Errorf("inspect target meta table %q: %w", tableName, err)
	}
	if len(result.Rows) > 0 {
		return true, nil
	}
	result, err = metadb.InspectScan(ctx, meta, metadb.InspectScanRequest{
		Table:       tableName,
		HashSlot:    ^uint16(0),
		HashSlotSet: true,
		Limit:       1,
	})
	if err != nil {
		return false, fmt.Errorf("inspect target meta table %q: %w", tableName, err)
	}
	return len(result.Rows) > 0, nil
}

func importMetaEntry(ctx context.Context, root string, entry FileEntry, store *db.NodeStore, opts ImportOptions, stats *ImportStats) error {
	switch entry.Kind {
	case FileKindMetaSubscribers:
		return importSubscriberEntry(ctx, root, entry, store.Meta(), opts, stats)
	default:
		return importBundleEntry(ctx, root, entry, func(record any) error {
			if err := importMetaRecord(ctx, store.Meta(), entry.Kind, record); err != nil {
				return err
			}
			stats.RowsWritten++
			if entry.Kind == FileKindMetaChannels {
				stats.ChannelsImported++
			}
			return nil
		})
	}
}

func importMetaRecord(ctx context.Context, meta *metadb.MetaDB, kind FileKind, record any) error {
	switch kind {
	case FileKindMetaSubscriberSequences:
		row := record.(SubscriberSequenceRecord)
		return meta.HashSlot(row.HashSlot).ImportSubscriberSequence(ctx, uint64(row.Sequence))
	case FileKindMetaMessageUpdates:
		row := record.(MessageUpdateRecord)
		return meta.ImportMessageUpdate(ctx, metadb.HashSlot(row.HashSlot), row.MessageUpdateImport)
	case FileKindMetaUsers:
		row := record.(UserRecord)
		return meta.HashSlot(row.HashSlot).UpsertUser(ctx, metadb.User{
			SendBan: row.SendBan, SendBanVersion: uint64(row.SendBanVersion),
			UID:         row.UID,
			Token:       row.Token,
			DeviceFlag:  row.DeviceFlag,
			DeviceLevel: row.DeviceLevel,
		})
	case FileKindMetaDevices:
		row := record.(DeviceRecord)
		return meta.HashSlot(row.HashSlot).UpsertDevice(ctx, metadb.Device{
			UID:         row.UID,
			DeviceFlag:  row.DeviceFlag,
			Token:       row.Token,
			DeviceLevel: row.DeviceLevel,
		})
	case FileKindMetaChannels:
		row := record.(ChannelRecord)
		return meta.HashSlot(row.HashSlot).UpsertChannel(ctx, metadb.Channel{
			ChannelID:                     row.ChannelID,
			ChannelType:                   row.ChannelType,
			Ban:                           row.Ban,
			Disband:                       row.Disband,
			SendBan:                       row.SendBan,
			SendBanVersion:                uint64(row.SendBanVersion),
			AllowStranger:                 row.AllowStranger,
			Large:                         row.Large,
			SubscriberMutationVersion:     uint64(row.SubscriberMutationVersion),
			DirectoryProjectionState:      metadb.DirectoryProjectionState(row.DirectoryProjectionState),
			DirectoryProjectionGeneration: uint64(row.DirectoryProjectionGeneration),
		})
	case FileKindMetaUserChannelMemberships:
		row := record.(UserChannelMembershipRecord)
		return meta.HashSlot(row.HashSlot).UpsertUserChannelMembership(ctx, metadb.UserChannelMembership{
			UID: row.UID, ChannelID: row.ChannelID, ChannelType: row.ChannelType,
			JoinSeq: uint64(row.JoinSeq), ReadSeq: uint64(row.ReadSeq), DeletedToSeq: uint64(row.DeletedToSeq),
			ActivatedAt: row.ActivatedAt, Tombstone: row.Tombstone, TombstoneAt: row.TombstoneAt,
			SourceVersion: uint64(row.SourceVersion), UpdatedAt: row.UpdatedAtMS,
		})
	case FileKindMetaUserCMDChannelMemberships:
		row := record.(UserCMDChannelMembershipRecord)
		return meta.HashSlot(row.HashSlot).UpsertUserCMDChannelMembership(ctx, metadb.UserCMDChannelMembership{
			UID: row.UID, CommandChannelID: row.CommandChannelID, ChannelType: row.ChannelType,
			StartSeq: uint64(row.StartSeq), AckSeq: uint64(row.AckSeq), Tombstone: row.Tombstone,
			TombstoneAt: row.TombstoneAt, UpdatedAt: row.UpdatedAtMS,
		})
	case FileKindMetaChannelLatest:
		row := record.(ChannelLatestRecord)
		return meta.HashSlot(row.HashSlot).UpsertChannelLatest(ctx, metadb.ChannelLatest{
			ChannelID:      row.ChannelID,
			ChannelType:    row.ChannelType,
			LastMessageID:  uint64(row.LastMessageID),
			LastMessageSeq: uint64(row.LastMessageSeq),
			LastAt:         row.LastAt,
			FromUID:        row.FromUID,
			ClientMsgNo:    row.ClientMsgNo,
			Payload:        row.Payload,
			UpdatedAt:      row.UpdatedAt,
		})
	case FileKindMetaPersonDirectoryTasks:
		row := record.(PersonDirectoryTaskRecord)
		batch := meta.NewBatch()
		defer batch.Close()
		if err := batch.EnsurePersonDirectoryTask(metadb.HashSlot(row.HashSlot), metadb.PersonDirectoryTask{
			ChannelID: row.ChannelID, ChannelType: row.ChannelType,
			CommittedTail: uint64(row.CommittedTail), CreatedAt: row.CreatedAt, Generation: uint64(row.Generation),
		}); err != nil {
			return err
		}
		return batch.Commit(ctx)
	case FileKindMetaAgentGroupPolicies:
		row := record.(AgentGroupPolicyRecord)
		batch := meta.NewBatch()
		defer batch.Close()
		if err := batch.UpsertAgentGroupPolicy(metadb.HashSlot(row.HashSlot), metadb.AgentGroupPolicy{
			ChannelID:                row.ChannelID,
			ChannelType:              row.ChannelType,
			MaxConsecutiveAgentTurns: row.MaxConsecutiveAgentTurns,
			MaxHopDepth:              row.MaxHopDepth,
			PolicyVersion:            uint64(row.PolicyVersion),
			UpdatedAt:                row.UpdatedAt,
		}); err != nil {
			return err
		}
		return batch.Commit(ctx)
	case FileKindMetaAgentGroupMembers:
		row := record.(AgentGroupMemberRecord)
		batch := meta.NewBatch()
		defer batch.Close()
		if err := batch.UpsertAgentGroupMember(metadb.HashSlot(row.HashSlot), metadb.AgentGroupMember{
			ChannelID:   row.ChannelID,
			ChannelType: row.ChannelType,
			UID:         row.UID,
			ActorKind:   row.ActorKind,
			WakeMode:    row.WakeMode,
			ReadOnly:    row.ReadOnly,
			AttrVersion: uint64(row.AttrVersion),
			UpdatedAt:   row.UpdatedAt,
		}); err != nil {
			return err
		}
		return batch.Commit(ctx)
	default:
		return fmt.Errorf("%w: unsupported import kind %q", ErrValidation, kind)
	}
}

type subscriberGroup struct {
	hashSlot    uint16
	channelID   string
	channelType int64
}

func importSubscriberEntry(ctx context.Context, root string, entry FileEntry, meta *metadb.MetaDB, opts ImportOptions, stats *ImportStats) error {
	var current subscriberGroup
	var haveCurrent bool
	rows := make([]metadb.Subscriber, 0, opts.SubscriberBatchSize)

	flush := func() error {
		if !haveCurrent || len(rows) == 0 {
			return nil
		}
		if err := meta.HashSlot(current.hashSlot).ImportSubscribers(ctx, current.channelID, current.channelType, rows); err != nil {
			return err
		}
		rows = rows[:0]
		return nil
	}

	err := importBundleEntry(ctx, root, entry, func(record any) error {
		row := record.(SubscriberRecord)
		next := subscriberGroup{hashSlot: row.HashSlot, channelID: row.ChannelID, channelType: row.ChannelType}
		if haveCurrent && current != next {
			if err := flush(); err != nil {
				return err
			}
		}
		current = next
		haveCurrent = true
		rows = append(rows, metadb.Subscriber{ChannelID: row.ChannelID, ChannelType: row.ChannelType, UID: row.UID, Incarnation: uint64(row.Incarnation)})
		stats.RowsWritten++
		stats.SubscribersImported++
		if len(rows) >= opts.SubscriberBatchSize {
			return flush()
		}
		return nil
	})
	if err != nil {
		return err
	}
	return flush()
}

func importMessageEntry(ctx context.Context, root string, entry FileEntry, state *messageImportState) error {
	err := importBundleEntry(ctx, root, entry, func(record any) error {
		return state.visit(record.(MessageRecord))
	})
	if err != nil {
		return err
	}
	// Preserve the previous file-level durability boundary while retaining the
	// current channel lease for the next contiguous file.
	return state.flush()
}

// messageImportState owns the one active channel lease used by the ordered message stream.
// A lease remains open across batch and file flushes so LEO recovery happens once per
// contiguous channel instead of once per batch.
type messageImportState struct {
	// ctx governs channel lookup and durable append work.
	ctx context.Context
	// messages acquires typed channel-log leases.
	messages *msgdb.MessageDB
	// channels resolves stable channel identities from the ordered bundle catalog.
	channels *messageChannelStream
	// opts bounds in-memory batches.
	opts ImportOptions
	// stats records accepted rows using the existing importer accounting semantics.
	stats *ImportStats

	// currentKey identifies the active contiguous channel.
	currentKey msgdb.ChannelKey
	// log is the active lease and must be closed exactly once on switch or termination.
	log *msgdb.ChannelLog

	// records is the not-yet-durable batch for the active channel.
	records []msgdb.Record
	// batchBaseSeq is the strict append base of records.
	batchBaseSeq uint64
	// recordBytes bounds body and publication metadata memory held by records.
	recordBytes int
}

func newMessageImportState(ctx context.Context, messages *msgdb.MessageDB, channels *messageChannelStream, opts ImportOptions, stats *ImportStats) *messageImportState {
	return &messageImportState{
		ctx:      ctx,
		messages: messages,
		channels: channels,
		opts:     opts,
		stats:    stats,
		records:  make([]msgdb.Record, 0, opts.MessageBatchSize),
	}
}

func (s *messageImportState) visit(row MessageRecord) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if s.log == nil || string(s.currentKey) != row.ChannelKey {
		if err := s.switchChannel(row.ChannelKey); err != nil {
			return err
		}
	}
	if len(s.records) == 0 {
		s.batchBaseSeq = uint64(row.MessageSeq)
	}
	s.records = append(s.records, msgdb.Record{
		ID:                  uint64(row.MessageID),
		ClientMsgNo:         row.ClientMsgNo,
		FromUID:             row.FromUID,
		Payload:             row.Payload,
		PublicationMetadata: row.PublicationMetadata,
		SizeBytes:           len(row.Payload) + len(row.PublicationMetadata),
		ServerTimestampMS:   row.ServerTimestampMS,
	})
	s.recordBytes += len(row.Payload) + len(row.PublicationMetadata)
	s.stats.RowsWritten++
	s.stats.MessagesImported++
	if len(s.records) >= s.opts.MessageBatchSize || s.recordBytes >= s.opts.MessageBatchBytes {
		return s.flush()
	}
	return nil
}

func (s *messageImportState) switchChannel(channelKey string) error {
	if s.log != nil {
		if err := s.flush(); err != nil {
			return s.closeWithError(err)
		}
		if err := s.closeCurrent(); err != nil {
			return err
		}
	}
	channelRecord, ok, err := s.channels.Lookup(channelKey)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: missing message channel channel_key=%q", ErrValidation, channelKey)
	}
	id := msgdb.ChannelID{ID: channelRecord.ChannelID, Type: channelRecord.ChannelType}
	log, err := s.messages.Channel(msgdb.ChannelKey(channelKey), id)
	if err != nil {
		return err
	}
	s.currentKey = msgdb.ChannelKey(channelKey)
	s.log = log
	return nil
}

func (s *messageImportState) flush() error {
	if s.log == nil || len(s.records) == 0 {
		return nil
	}
	_, err := s.log.Append(s.ctx, s.records, msgdb.AppendOptions{
		Mode:    msgdb.AppendStrict,
		BaseSeq: s.batchBaseSeq,
	})
	if err != nil {
		return err
	}
	s.records = s.records[:0]
	s.batchBaseSeq = 0
	s.recordBytes = 0
	return nil
}

func (s *messageImportState) finish() error {
	if err := s.flush(); err != nil {
		return s.closeWithError(err)
	}
	return s.closeCurrent()
}

// abort releases the active lease without retrying a buffered append.
func (s *messageImportState) abort(primary error) error {
	return s.closeWithError(primary)
}

func (s *messageImportState) closeWithError(primary error) error {
	closeErr := s.closeCurrent()
	if closeErr == nil {
		return primary
	}
	if primary == nil {
		return closeErr
	}
	return errors.Join(primary, closeErr)
}

func (s *messageImportState) closeCurrent() error {
	log := s.log
	s.log = nil
	s.currentKey = ""
	s.records = s.records[:0]
	s.batchBaseSeq = 0
	s.recordBytes = 0
	if log == nil {
		return nil
	}
	return log.Close()
}

func importBundleEntry(ctx context.Context, root string, entry FileEntry, visit func(any) error) error {
	file, _, err := openBundleFile(root, entry)
	if err != nil {
		return err
	}

	var fileRows int64
	err = readJSONL(ctx, file, entry.Kind, func(record any) error {
		if err := visit(record); err != nil {
			return err
		}
		fileRows++
		return nil
	})
	closeErr := file.Close()
	if err != nil {
		return fmt.Errorf("import %q: %w", entry.Path, err)
	}
	if closeErr != nil {
		return fmt.Errorf("%w: close %q: %v", ErrValidation, entry.Path, closeErr)
	}
	if err := validateFileRowCount(entry, fileRows); err != nil {
		return err
	}
	return nil
}
