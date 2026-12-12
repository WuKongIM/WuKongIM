package replication

import (
	"context"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// AuthorityID is the complete durable write authority for one Channel
// generation. Every component is non-zero and participates in entry identity.
type AuthorityID struct {
	ChannelEpoch uint64
	LeaderTerm   uint64
	FenceVersion uint64
}

// Authority is the authoritative voter configuration installed before a
// Channel becomes writable through the durable quorum log.
type Authority struct {
	Key       ch.ChannelKey
	ChannelID ch.ChannelID
	ID        AuthorityID
	Leader    ch.NodeID
	// Learners receive exact committed history but never contribute a quorum vote.
	Learners    []ch.NodeID
	Voters      []ch.NodeID
	WriteQuorum int
	WriteFence  ch.WriteFence
}

// Proposal is one retry-stable immutable append or explicit source activation.
// The durable quorum log assigns its exact contiguous range before physical I/O.
type Proposal struct {
	Key       ch.ChannelKey
	Expected  AuthorityID
	CommandID ch.CommandID
	Records   []ch.Record
	// PayloadsImmutable promises that Records payload buffers have an owner that
	// will never mutate them. The durable log still owns the record metadata.
	PayloadsImmutable bool
	// ServerAllocatedMessageIDs proves every record ID came from the node-scoped allocator.
	ServerAllocatedMessageIDs bool
	// MQTTSourceActivation explicitly selects the protected-source control
	// format. It requires one canonical internal record and capable replicas.
	MQTTSourceActivation bool
	// MQTTReplayAnchor selects one canonical content-checkpoint control. It is
	// mutually exclusive with other controls; business callers leave all false.
	MQTTReplayAnchor bool
	// MQTTReplayRetirement selects one canonical accepted-anchor retirement.
	// Its caller must establish consumer permission before entering the sequencer.
	MQTTReplayRetirement bool
}

// Receipt proves that one exact proposal is durable on the local leader and
// an intersecting current-voter quorum.
type Receipt struct {
	Authority AuthorityID
	CommandID ch.CommandID
	First     uint64
	Last      uint64
	HW        uint64
}

// Installed is the ready frontier after quorum recovery. A non-empty frontier
// from another authority includes a quorum-durable current-term barrier; an
// empty frontier defers that proof into its first business proposal.
type Installed struct {
	Authority AuthorityID
	LEO       uint64
	HW        uint64
}

// DurableQuorumLog is the complete external Channel durability surface.
// Implementations hide sequencing, recovery, peer batching, and quorum math.
type DurableQuorumLog interface {
	Install(context.Context, Authority) (Installed, error)
	Commit(context.Context, Proposal) (Receipt, error)
	// Release discards process-local state only when expected still identifies
	// the installed authority. The caller must first quiesce that generation.
	Release(ch.ChannelKey, AuthorityID) bool
}

// PendingProposalResolver optionally resolves an ambiguous pending proposal
// retained on a Channel sequencer after an earlier durability round ended with
// unknown outcome, without weakening Commit's exact-CommandID fencing.
type PendingProposalResolver interface {
	// ResolvePending re-drives the retained pending proposal under expected.
	// It returns resolved=false, err=nil when no proposal is pending.
	ResolvePending(context.Context, ch.ChannelKey, AuthorityID) (Receipt, bool, error)
}
