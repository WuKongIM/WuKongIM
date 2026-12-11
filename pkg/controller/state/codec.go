package state

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"sync"
	"time"
)

type checksumClusterState struct {
	SchemaVersion     uint32                `json:"schema_version"`
	ClusterID         string                `json:"cluster_id"`
	Revision          uint64                `json:"revision"`
	AppliedRaftIndex  uint64                `json:"applied_raft_index"`
	UpdatedAt         time.Time             `json:"updated_at"`
	Config            ClusterConfig         `json:"config"`
	Controllers       []ControllerVoter     `json:"controllers"`
	Nodes             []Node                `json:"nodes"`
	Slots             []SlotAssignment      `json:"slots"`
	NodeHealthReports []NodeHealthReport    `json:"node_health_reports,omitempty"`
	HashSlots         HashSlotTable         `json:"hash_slots"`
	Tasks             []ReconcileTask       `json:"tasks"`
	ScheduledBackup   *ScheduledBackupState `json:"scheduled_backup,omitempty"`
	OpsMCP            *OpsMCPState          `json:"ops_mcp,omitempty"`
	Presence          *PresenceState        `json:"presence,omitempty"`
	// ChannelAuthorityPromise is omitted before activation, so checksums of
	// pre-activation state are unchanged.
	ChannelAuthorityPromise *ChannelAuthorityPromiseState `json:"channel_authority_promise,omitempty"`
}

// Encode returns normalized canonical JSON with a CRC32C checksum.
func Encode(st ClusterState) ([]byte, error) {
	if !st.IsNormalized() {
		st = st.Clone()
		st.Normalize()
	}
	if err := st.Validate(); err != nil {
		return nil, err
	}
	checksum, err := Checksum(st)
	if err != nil {
		return nil, err
	}
	st.Checksum = checksum
	return json.Marshal(st)
}

// Decode parses, verifies, normalizes, and validates a cluster-state JSON payload.
func Decode(data []byte) (ClusterState, error) {
	var st ClusterState
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&st); err != nil {
		return ClusterState{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return ClusterState{}, invalid("trailing JSON token")
		}
		return ClusterState{}, err
	}
	if st.SchemaVersion != CurrentSchemaVersion {
		return ClusterState{}, fmt.Errorf("%w: %d", ErrUnsupportedSchema, st.SchemaVersion)
	}
	actual := st.Checksum
	if actual == "" {
		return ClusterState{}, fmt.Errorf("%w: missing checksum", ErrChecksumMismatch)
	}
	expected, err := Checksum(st)
	if err != nil {
		return ClusterState{}, err
	}
	if actual != expected {
		return ClusterState{}, fmt.Errorf("%w: expected %s got %s", ErrChecksumMismatch, expected, actual)
	}
	st.Normalize()
	st.Checksum = expected
	if err := st.Validate(); err != nil {
		return ClusterState{}, err
	}
	st.Checksum = expected
	return st, nil
}

var castagnoliTable = crc32.MakeTable(crc32.Castagnoli)

const checksumHexDigits = "0123456789abcdef"

// trailingNewlineCRC32Writer hashes streamed json.Encoder output while stripping
// the single trailing newline appended by Encode so the digest matches
// crc32.Checksum(json.Marshal(...), castagnoliTable) with zero output buffer copy.
type trailingNewlineCRC32Writer struct {
	sum        uint32
	hasPending bool
	pending    byte
}

func (w *trailingNewlineCRC32Writer) reset() {
	w.sum = 0
	w.hasPending = false
	w.pending = 0
}

func (w *trailingNewlineCRC32Writer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if w.hasPending {
		var b [1]byte
		b[0] = w.pending
		w.sum = crc32.Update(w.sum, castagnoliTable, b[:])
	}
	if len(p) > 1 {
		w.sum = crc32.Update(w.sum, castagnoliTable, p[:len(p)-1])
	}
	w.pending = p[len(p)-1]
	w.hasPending = true
	return len(p), nil
}

func (w *trailingNewlineCRC32Writer) finalize() uint32 {
	if w.hasPending && w.pending != '\n' {
		var b [1]byte
		b[0] = w.pending
		w.sum = crc32.Update(w.sum, castagnoliTable, b[:])
	}
	return w.sum
}

type checksumEncoder struct {
	w       trailingNewlineCRC32Writer
	enc     *json.Encoder
	view    checksumClusterState
	viewAny any
}

var checksumEncoderPool = sync.Pool{
	New: func() any {
		ce := &checksumEncoder{}
		ce.enc = json.NewEncoder(&ce.w)
		ce.viewAny = &ce.view
		return ce
	},
}

func formatCRC32C(sum uint32) string {
	var buf [15]byte
	copy(buf[:7], "crc32c:")
	for i := range 8 {
		buf[7+i] = checksumHexDigits[(sum>>(28-4*i))&0x0f]
	}
	return string(buf[:])
}

// Checksum returns the CRC32C Castagnoli checksum over canonical JSON without checksum.
func Checksum(st ClusterState) (string, error) {
	if !st.IsNormalized() {
		st = st.Clone()
		st.Normalize()
	}
	st.Checksum = ""
	ce := checksumEncoderPool.Get().(*checksumEncoder)
	ce.w.reset()
	ce.view = checksumView(st)
	err := ce.enc.Encode(ce.viewAny)
	sum := ce.w.finalize()
	// Clear references before returning to pool so old states remain GC-eligible.
	ce.view = checksumClusterState{}
	if err != nil {
		// Do not reuse a json.Encoder after an encode error because Encoder caches err.
		return "", err
	}
	checksumEncoderPool.Put(ce)
	return formatCRC32C(sum), nil
}

func checksumView(st ClusterState) checksumClusterState {
	return checksumClusterState{
		SchemaVersion:           st.SchemaVersion,
		ClusterID:               st.ClusterID,
		Revision:                st.Revision,
		AppliedRaftIndex:        st.AppliedRaftIndex,
		UpdatedAt:               st.UpdatedAt,
		Config:                  st.Config,
		Controllers:             st.Controllers,
		Nodes:                   st.Nodes,
		Slots:                   st.Slots,
		NodeHealthReports:       st.NodeHealthReports,
		HashSlots:               st.HashSlots,
		Tasks:                   st.Tasks,
		ScheduledBackup:         st.ScheduledBackup,
		OpsMCP:                  st.OpsMCP,
		Presence:                st.Presence,
		ChannelAuthorityPromise: st.ChannelAuthorityPromise,
	}
}
