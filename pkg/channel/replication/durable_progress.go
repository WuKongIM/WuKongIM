package replication

import (
	"sync"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// DurableProgressReader exposes process-local durability proofs per voter for
// retention safety. A durable-quorum round reaches only a write quorum in the
// foreground and writes trailing voters afterwards, so the leader learns every
// ISR member's position only from these proofs. Proofs never grant quorum,
// commit or read authority, and a voter without a proof is unknown (0).
type DurableProgressReader interface {
	// DurableProgress returns the authority the proofs belong to and a copy of
	// each proven voter's highest durable log index. ok is false when the
	// Channel has no loaded quorum state on this node.
	DurableProgress(key ch.ChannelKey) (authority AuthorityID, through map[ch.NodeID]uint64, ok bool)
}

// DurableCommittedProgressReader exposes process-local committed checkpoint
// proofs per voter for retention physical trim safety. A multi-replica leader
// must not trim tail proposals before every ISR voter persists Committed >= throughSeq.
type DurableCommittedProgressReader interface {
	DurableCommittedProgress(key ch.ChannelKey) (authority AuthorityID, committed map[ch.NodeID]uint64, ok bool)
}

// VoterProgress tracks one voter's highest durable and committed offsets under one authority.
type VoterProgress struct {
	Durable   uint64
	Committed uint64
}

// durableProofSink receives one voter's exact durable and committed proofs.
type durableProofSink func(voter ch.NodeID, durableThrough uint64, committedThrough uint64)

const inlineDurableProgressVoters = 4

type voterProgressEntry struct {
	voter    ch.NodeID
	progress VoterProgress
}

// durableProgress records the highest proven durable and committed indexes per
// voter under one authority. It uses its own lock so retention reads never wait
// for Install, which holds the Channel sequencer lock across recovery. Typical
// 1..4 voter clusters stay inline without allocating a map; larger voter sets
// spill to through while remaining bounded by MaxVoters and cleared on reset.
type durableProgress struct {
	mu        sync.Mutex
	authority AuthorityID
	inline    [inlineDurableProgressVoters]voterProgressEntry
	inlineLen uint8
	through   map[ch.NodeID]VoterProgress
}

// reset discards proofs from any previous authority. A new leader may
// truncate divergent suffixes, so older proofs are not evidence for it.
func (p *durableProgress) reset(authority AuthorityID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.authority = authority
	p.inline = [inlineDurableProgressVoters]voterProgressEntry{}
	p.inlineLen = 0
	clear(p.through)
}

// record advances voter's durable and committed proofs when the proof belongs
// to the current authority. Proofs never move a voter backwards.
func (p *durableProgress) record(authority AuthorityID, voter ch.NodeID, durableThrough uint64, committedThrough uint64) {
	if voter == 0 || (durableThrough == 0 && committedThrough == 0) {
		return
	}
	if committedThrough > durableThrough && durableThrough > 0 {
		committedThrough = durableThrough
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if authority != p.authority || authority == (AuthorityID{}) {
		return
	}
	if p.through == nil {
		for i := uint8(0); i < p.inlineLen; i++ {
			if p.inline[i].voter == voter {
				cur := p.inline[i].progress
				if durableThrough > cur.Durable {
					cur.Durable = durableThrough
				}
				if committedThrough > cur.Committed && committedThrough <= cur.Durable {
					cur.Committed = committedThrough
				}
				p.inline[i].progress = cur
				return
			}
		}
		if int(p.inlineLen) < len(p.inline) {
			var cur VoterProgress
			if durableThrough > 0 {
				cur.Durable = durableThrough
			}
			if committedThrough > 0 && committedThrough <= cur.Durable {
				cur.Committed = committedThrough
			}
			p.inline[p.inlineLen] = voterProgressEntry{voter: voter, progress: cur}
			p.inlineLen++
			return
		}
		p.through = make(map[ch.NodeID]VoterProgress, int(p.inlineLen)+1)
		for i := uint8(0); i < p.inlineLen; i++ {
			p.through[p.inline[i].voter] = p.inline[i].progress
		}
		p.inline = [inlineDurableProgressVoters]voterProgressEntry{}
		p.inlineLen = 0
	}
	cur := p.through[voter]
	if durableThrough > cur.Durable {
		cur.Durable = durableThrough
	}
	if committedThrough > cur.Committed && committedThrough <= cur.Durable {
		cur.Committed = committedThrough
	}
	p.through[voter] = cur
}

// sink binds proofs to authority, so late proofs from a fenced round are ignored.
func (p *durableProgress) sink(authority AuthorityID) durableProofSink {
	return func(voter ch.NodeID, durableThrough uint64, committedThrough uint64) {
		p.record(authority, voter, durableThrough, committedThrough)
	}
}

// snapshot returns the current authority and a copy of its durable proofs.
func (p *durableProgress) snapshot() (AuthorityID, map[ch.NodeID]uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.through == nil {
		out := make(map[ch.NodeID]uint64, int(p.inlineLen))
		for i := uint8(0); i < p.inlineLen; i++ {
			if p.inline[i].progress.Durable > 0 {
				out[p.inline[i].voter] = p.inline[i].progress.Durable
			}
		}
		return p.authority, out
	}
	out := make(map[ch.NodeID]uint64, len(p.through))
	for voter, progress := range p.through {
		if progress.Durable > 0 {
			out[voter] = progress.Durable
		}
	}
	return p.authority, out
}

// snapshotAll returns the current authority and a copy of both durable and committed proofs.
func (p *durableProgress) snapshotAll() (AuthorityID, map[ch.NodeID]VoterProgress) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.through == nil {
		out := make(map[ch.NodeID]VoterProgress, int(p.inlineLen))
		for i := uint8(0); i < p.inlineLen; i++ {
			out[p.inline[i].voter] = p.inline[i].progress
		}
		return p.authority, out
	}
	out := make(map[ch.NodeID]VoterProgress, len(p.through))
	for voter, progress := range p.through {
		out[voter] = progress
	}
	return p.authority, out
}

// DurableProgress implements DurableProgressReader for loaded Channels.
func (l *quorumLog) DurableProgress(key ch.ChannelKey) (AuthorityID, map[ch.NodeID]uint64, bool) {
	if l == nil {
		return AuthorityID{}, nil, false
	}
	state := l.existingChannel(key)
	if state == nil {
		return AuthorityID{}, nil, false
	}
	authority, through := state.progress.snapshot()
	return authority, through, authority != (AuthorityID{})
}

// DurableCommittedProgress implements DurableCommittedProgressReader for loaded Channels.
func (l *quorumLog) DurableCommittedProgress(key ch.ChannelKey) (AuthorityID, map[ch.NodeID]uint64, bool) {
	if l == nil {
		return AuthorityID{}, nil, false
	}
	state := l.existingChannel(key)
	if state == nil {
		return AuthorityID{}, nil, false
	}
	authority, progressMap := state.progress.snapshotAll()
	if authority == (AuthorityID{}) {
		return AuthorityID{}, nil, false
	}
	out := make(map[ch.NodeID]uint64, len(progressMap))
	for voter, progress := range progressMap {
		if progress.Committed > 0 {
			out[voter] = progress.Committed
		}
	}
	return authority, out, true
}

// recordDurableProof records a dual-watermark proof for an already-resident Channel.
func (l *quorumLog) recordDurableProof(key ch.ChannelKey, authority AuthorityID, voter ch.NodeID, durableThrough, committedThrough uint64) {
	if l == nil || key == "" || authority == (AuthorityID{}) {
		return
	}
	state := l.existingChannel(key)
	if state == nil {
		return
	}
	state.progress.record(authority, voter, durableThrough, committedThrough)
}
