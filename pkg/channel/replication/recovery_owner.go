package replication

import (
	"context"
	"errors"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/workqueue"
)

// maxRecoveryProbeVoters is a defensive topology bound checked before any
// fanout allocation. Normal Channel replica sets are much smaller.
const maxRecoveryProbeVoters = 256

// recoveryProbeRequest is one bounded leader-owned proof operation. It never
// mutates replica state or makes the Channel writable.
type recoveryProbeRequest struct {
	ChannelKey ch.ChannelKey
	ChannelID  ch.ChannelID
	Leader     ch.NodeID
	Voters     []ch.NodeID
	Quorum     int
	// Timeout bounds one accepted recovery attempt independently of its caller.
	Timeout      time.Duration
	Continuation *recoveryContinuation
	// Promise, when set, makes every probe of this round a durable authority
	// promise before the voter reports its frontier. Only promised voters then
	// count toward the recovery quorum, and any higher promise aborts it.
	Promise AuthorityID
}

// recoveryContinuation binds one next page to the exact frontier and stable
// voter subset that proved every preceding page. It carries no log payload.
type recoveryContinuation struct {
	ChannelKey         ch.ChannelKey
	ChannelID          ch.ChannelID
	Leader             ch.NodeID
	Voters             []ch.NodeID
	Quorum             int
	CertifiedCommitted uint64
	CertifiedIdentity  ch.EntryIdentity
	QuorumLEO          uint64
	NextIndex          uint64
	SelectedIndex      uint64
	SelectedIdentity   ch.EntryIdentity
	Stable             []recoveryContinuationVoter
}

type recoveryContinuationVoter struct {
	Voter ch.NodeID
	State ReplicaState
}

// recoveryProbeQuery asks one current voter for the exact frontier and one
// optional position-stable identity page.
type recoveryProbeQuery struct {
	ChannelKey ch.ChannelKey
	ChannelID  ch.ChannelID
	Leader     ch.NodeID
	Voter      ch.NodeID
	Indexes    []uint64
	// Promise is the authority the voter durably promises before reading.
	Promise AuthorityID
}

// recoveryProbeDispatcher transfers one admitted query to a bounded local or
// peer owner. A nil return transfers exactly one completion callback.
type recoveryProbeDispatcher interface {
	submitRecoveryProbe(context.Context, recoveryProbeQuery, func(ProbeResult, error)) error
}

type recoveryProbeCompletion struct {
	voter  ch.NodeID
	result ProbeResult
	err    error
}

// recoveryFetchQuery asks one previously proved supporter for an exact,
// proposal-aligned donor range. Expected is the supporter's immutable frontier
// from the quorum proof; Previous binds the returned suffix to the proof cut.
type recoveryFetchQuery struct {
	ChannelKey ch.ChannelKey
	ChannelID  ch.ChannelID
	Leader     ch.NodeID
	Donor      ch.NodeID
	Expected   ReplicaState
	From       uint64
	Through    uint64
	Previous   ch.EntryIdentity
	MaxBytes   int
}

type localRecoveryProbeItem struct {
	query    recoveryProbeQuery
	complete func(ProbeResult, error)
}

// batchingRecoveryProbeDispatcher routes local recovery probes through a
// dedicated bounded batch pool (falling back to executor when absent in unit
// tests) and remote reads through the shared per-target peer owner.
type batchingRecoveryProbeDispatcher struct {
	local         ch.NodeID
	ownerContext  context.Context
	localTimeout  time.Duration
	store         ReplicaStore
	peers         *peerBatcher
	executor      peerExecutor
	localProbes   *workqueue.BoundedBatchPool[localRecoveryProbeItem]
	maxBatchBytes int
	timers        *ownerTimeoutPool
}

func (d *batchingRecoveryProbeDispatcher) submitRecoveryProbe(ctx context.Context, query recoveryProbeQuery, complete func(ProbeResult, error)) error {
	if d == nil || ctx == nil || d.local == 0 || d.ownerContext == nil || d.localTimeout <= 0 || d.store == nil || (d.localProbes == nil && d.executor == nil) ||
		complete == nil || query.ChannelKey == "" || query.ChannelID.ID == "" || query.Leader != d.local || query.Voter == 0 ||
		len(query.Indexes) > maxRecoveryProbeIndexes || !validProbeIndexes(query.Indexes) {
		return ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.ownerContext.Err(); err != nil {
		return ch.ErrClosed
	}
	query.Indexes = append([]uint64(nil), query.Indexes...)
	if query.Voter != d.local {
		if d.peers == nil {
			return ch.ErrInvalidConfig
		}
		request := ProbeRequest{
			ChannelKey: query.ChannelKey, ChannelID: query.ChannelID,
			Leader: query.Leader, Follower: query.Voter, Indexes: query.Indexes, Promise: query.Promise,
		}
		return d.peers.submitProbe(ctx, query.Voter, request, complete)
	}
	if d.localProbes != nil {
		return d.localProbes.Submit(ctx, localRecoveryProbeItem{
			query:    query,
			complete: complete,
		})
	}
	return d.executor.Submit(func() {
		d.runLocalRecoveryProbe(query, complete)
	})
}

func (d *batchingRecoveryProbeDispatcher) submitRecoveryFetch(ctx context.Context, query recoveryFetchQuery, complete func(FetchResult, error)) error {
	if d == nil || ctx == nil || d.local == 0 || d.ownerContext == nil || d.localTimeout <= 0 || d.store == nil || d.executor == nil ||
		complete == nil || query.ChannelKey == "" || query.ChannelID.ID == "" || query.Leader != d.local || query.Donor == 0 ||
		!validReplicaState(query.Expected) || query.From == 0 || query.Through < query.From ||
		query.Through-query.From >= maxRecoveryProbeIndexes || query.Through > query.Expected.LEO || query.MaxBytes <= 0 ||
		(query.From == 1 && query.Previous != (ch.EntryIdentity{})) ||
		(query.From > 1 && (!validEntryIdentity(query.Previous) || query.Previous.Index != query.From-1)) {
		return ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.ownerContext.Err(); err != nil {
		return ch.ErrClosed
	}
	request := FetchRequest{
		ChannelKey: query.ChannelKey, ChannelID: query.ChannelID,
		Leader: query.Leader, Follower: query.Donor, Expected: query.Expected,
		From: query.From, Through: query.Through, Previous: query.Previous, MaxBytes: query.MaxBytes,
	}
	if query.Donor != d.local {
		if d.peers == nil {
			return ch.ErrInvalidConfig
		}
		return d.peers.submitFetch(ctx, query.Donor, request, complete)
	}
	return d.executor.Submit(func() {
		d.runLocalRecoveryFetch(request, complete)
	})
}

func (d *batchingRecoveryProbeDispatcher) runLocalRecoveryProbeBatch(_ context.Context, items []localRecoveryProbeItem) error {
	if len(items) == 0 {
		return nil
	}
	if d.maxBatchBytes <= 0 || len(items) == 1 {
		d.executeLocalRecoveryProbeSubBatch(items)
		return nil
	}
	start := 0
	for start < len(items) {
		end := start
		batchBytes := 0
		for end < len(items) {
			itemBytes := estimateLocalLoadRequestBytes(items[end].query)
			if end > start && (itemBytes > d.maxBatchBytes || batchBytes > d.maxBatchBytes-itemBytes) {
				break
			}
			batchBytes += itemBytes
			end++
		}
		d.executeLocalRecoveryProbeSubBatch(items[start:end])
		start = end
	}
	return nil
}

func estimateLocalLoadRequestBytes(query recoveryProbeQuery) int {
	return 64 + len(query.ChannelKey) + len(query.ChannelID.ID) + len(query.Indexes)*192
}

func (d *batchingRecoveryProbeDispatcher) executeLocalRecoveryProbeSubBatch(items []localRecoveryProbeItem) {
	loaded, err := d.loadLocalRecoveryProbeBatch(items)
	if err != nil || len(loaded.Items) != len(items) {
		if err == nil {
			err = errInvalidExchangeResult
		}
		for _, item := range items {
			if item.complete != nil {
				item.complete(ProbeResult{}, err)
			}
		}
		return
	}
	for index, item := range items {
		if item.complete == nil {
			continue
		}
		if loaded.Items[index].Err != nil {
			item.complete(ProbeResult{}, loaded.Items[index].Err)
			continue
		}
		request := ProbeRequest{
			ChannelKey: item.query.ChannelKey, ChannelID: item.query.ChannelID,
			Leader: item.query.Leader, Follower: item.query.Voter, Indexes: item.query.Indexes,
		}
		result, ok := mapProbeResult(request, loaded.Items[index])
		if !ok {
			item.complete(ProbeResult{}, errInvalidExchangeResult)
			continue
		}
		item.complete(result, nil)
	}
}

func (d *batchingRecoveryProbeDispatcher) loadLocalRecoveryProbeBatch(items []localRecoveryProbeItem) (loaded LoadBatchResult, err error) {
	defer func() {
		if recover() != nil {
			loaded = LoadBatchResult{}
			err = errPeerExchangePanic
		}
	}()
	requests := make([]LoadRequest, len(items))
	for index, item := range items {
		requests[index] = LoadRequest{
			ChannelKey: item.query.ChannelKey, ChannelID: item.query.ChannelID,
			ProbeIndexes: item.query.Indexes, Promise: item.query.Promise,
		}
	}
	if d.timers != nil {
		ownedCtx := d.timers.acquire(d.localTimeout)
		loaded, err = d.store.Load(ownedCtx, LoadBatch{Items: requests})
		ownedCtx.cancel()
		return loaded, err
	}
	loadContext, cancel := context.WithTimeout(d.ownerContext, d.localTimeout)
	defer cancel()
	return d.store.Load(loadContext, LoadBatch{Items: requests})
}

func (d *batchingRecoveryProbeDispatcher) runLocalRecoveryProbe(query recoveryProbeQuery, complete func(ProbeResult, error)) {
	result, err := d.loadLocalRecoveryProbe(query)
	complete(result, err)
}

func (d *batchingRecoveryProbeDispatcher) loadLocalRecoveryProbe(query recoveryProbeQuery) (result ProbeResult, err error) {
	defer func() {
		if recover() != nil {
			result = ProbeResult{}
			err = errPeerExchangePanic
		}
	}()
	loadContext, cancel := context.WithTimeout(d.ownerContext, d.localTimeout)
	defer cancel()
	loaded, err := d.store.Load(loadContext, LoadBatch{Items: []LoadRequest{{
		ChannelKey: query.ChannelKey, ChannelID: query.ChannelID,
		ProbeIndexes: append([]uint64(nil), query.Indexes...), Promise: query.Promise,
	}}})
	if err != nil || len(loaded.Items) != 1 {
		if err == nil {
			err = errInvalidExchangeResult
		}
		return ProbeResult{}, err
	}
	if loaded.Items[0].Err != nil {
		return ProbeResult{}, loaded.Items[0].Err
	}
	request := ProbeRequest{
		ChannelKey: query.ChannelKey, ChannelID: query.ChannelID,
		Leader: query.Leader, Follower: query.Voter, Indexes: query.Indexes,
	}
	result, ok := mapProbeResult(request, loaded.Items[0])
	if !ok {
		return ProbeResult{}, errInvalidExchangeResult
	}
	return result, nil
}

func (d *batchingRecoveryProbeDispatcher) runLocalRecoveryFetch(request FetchRequest, complete func(FetchResult, error)) {
	result, err := d.loadLocalRecoveryFetch(request)
	complete(result, err)
}

func (d *batchingRecoveryProbeDispatcher) loadLocalRecoveryFetch(request FetchRequest) (result FetchResult, err error) {
	defer func() {
		if recover() != nil {
			result = FetchResult{}
			err = errPeerExchangePanic
		}
	}()
	fetchContext, cancel := context.WithTimeout(d.ownerContext, d.localTimeout)
	defer cancel()
	fetched := d.store.Fetch(fetchContext, []FetchRange{{
		ChannelKey: request.ChannelKey, ChannelID: request.ChannelID, Expected: request.Expected,
		From: request.From, Through: request.Through, Previous: request.Previous, MaxBytes: request.MaxBytes,
	}})
	if len(fetched) != 1 {
		return FetchResult{}, errInvalidExchangeResult
	}
	if fetched[0].Err != nil {
		return FetchResult{}, fetched[0].Err
	}
	mapped, ok := mapFetchResult(request, fetched[0])
	if !ok {
		return FetchResult{}, errInvalidExchangeResult
	}
	return mapped, nil
}

// recoverQuorumPrefix proves the greatest quorum-identical prefix using one
// frontier round followed by bounded identity pages. Every voter retained in
// the final proof must report one unchanged frontier across all pages.
func recoverQuorumPrefix(ctx context.Context, request recoveryProbeRequest, dispatcher recoveryProbeDispatcher) (selection recoverySelection, err error) {
	if ctx == nil || dispatcher == nil || request.ChannelKey == "" || request.ChannelID.ID == "" || request.Leader == 0 || request.Timeout <= 0 {
		return recoverySelection{}, ch.ErrInvalidConfig
	}
	configured, err := validateRecoveryTopology(request.Voters, request.Quorum)
	if err != nil {
		return recoverySelection{}, err
	}
	if _, leaderIsVoter := configured[request.Leader]; !leaderIsVoter {
		return recoverySelection{}, ch.ErrInvalidConfig
	}
	if request.Continuation != nil && !validRecoveryContinuationShape(request, configured) {
		return recoverySelection{}, ch.ErrInvalidConfig
	}
	operationContext, cancel := context.WithTimeout(ctx, request.Timeout)
	defer cancel()

	frontierReports, err := collectRecoveryProbeRound(operationContext, request, nil, dispatcher)
	if err != nil {
		return recoverySelection{}, err
	}
	if len(frontierReports) < request.Quorum {
		return recoverySelection{}, errRecoveryQuorumUnavailable
	}
	defer func() {
		if err == nil {
			for _, report := range frontierReports {
				selection.NeedsConvergence = selection.NeedsConvergence || report.Result.State.LEO > selection.Index
				if report.Voter == request.Leader {
					selection.LocalState = report.Result.State
					selection.HasLocalState = true
				}
			}
		}
	}()
	committed := make([]uint64, 0, len(frontierReports))
	leos := make([]uint64, 0, len(frontierReports))
	for _, report := range frontierReports {
		committed = append(committed, report.Result.State.Committed)
		leos = append(leos, report.Result.State.LEO)
	}
	certifiedCommitted := quorumFrontier(committed, request.Quorum)
	quorumLEO := quorumFrontier(leos, request.Quorum)
	if certifiedCommitted > quorumLEO {
		return recoverySelection{}, ch.ErrLogConflict
	}
	if quorumLEO == 0 {
		return recoverySelection{CertifiedCommitted: certifiedCommitted}, nil
	}
	if request.Continuation == nil && request.Promise != (AuthorityID{}) && certifiedCommitted == quorumLEO {
		if fastSelected, ok := promisedCleanFrontierSelection(request.Voters, frontierReports, quorumLEO, request.Quorum); ok {
			return fastSelected, nil
		}
	}
	selected := recoverySelection{CertifiedCommitted: certifiedCommitted}
	firstIndex := certifiedCommitted
	if firstIndex == 0 {
		firstIndex = 1
	}
	stable := make(map[ch.NodeID]ReplicaState, len(frontierReports))
	if request.Continuation == nil {
		for _, report := range frontierReports {
			stable[report.Voter] = report.Result.State
		}
	} else {
		continuation := request.Continuation
		if continuation.CertifiedCommitted != certifiedCommitted || continuation.QuorumLEO != quorumLEO {
			return recoverySelection{}, errRecoveryProbeIncomplete
		}
		selected.Index = continuation.SelectedIndex
		selected.Identity = continuation.SelectedIdentity
		selected.CertifiedIdentity = continuation.CertifiedIdentity
		selected.Continuation = cloneRecoveryContinuation(continuation)
		firstIndex = continuation.NextIndex
		current := make(map[ch.NodeID]ReplicaState, len(frontierReports))
		for _, report := range frontierReports {
			current[report.Voter] = report.Result.State
		}
		for _, voter := range continuation.Stable {
			state, ok := current[voter.Voter]
			if !ok || state != voter.State {
				continue
			}
			stable[voter.Voter] = voter.State
		}
		if len(stable) < request.Quorum {
			return selected, errRecoveryProbeIncomplete
		}
		selected.Supporters = recoverySupportersFromStable(request.Voters, stable)
	}
	for pageStart := firstIndex; ; {
		pageSize := quorumLEO - pageStart + 1
		if pageSize > maxRecoveryProbeIndexes {
			pageSize = maxRecoveryProbeIndexes
		}
		indexes := ascendingRecoveryIndexes(pageStart, int(pageSize))
		pageRequest := request
		pageRequest.Voters = stableRecoveryVoters(request.Voters, stable)
		pageRequest.Continuation = nil
		pageReports, roundErr := collectRecoveryProbeRound(operationContext, pageRequest, indexes, dispatcher)
		if roundErr != nil {
			return selected, roundErr
		}
		pageByVoter := make(map[ch.NodeID]recoveryProbeReport, len(pageReports))
		for _, report := range pageReports {
			pageByVoter[report.Voter] = report
		}
		for voter, frontier := range stable {
			page, ok := pageByVoter[voter]
			if !ok || page.Result.State != frontier {
				delete(stable, voter)
			}
		}
		if len(stable) < request.Quorum {
			return selected, errRecoveryProbeIncomplete
		}
		stableReports := make([]recoveryProbeReport, 0, len(stable))
		stableCommitted := make([]uint64, 0, len(stable))
		stableLEOs := make([]uint64, 0, len(stable))
		for _, voter := range request.Voters {
			if _, ok := stable[voter]; !ok {
				continue
			}
			report := pageByVoter[voter]
			stableReports = append(stableReports, report)
			stableCommitted = append(stableCommitted, report.Result.State.Committed)
			stableLEOs = append(stableLEOs, report.Result.State.LEO)
		}
		if quorumFrontier(stableCommitted, request.Quorum) != certifiedCommitted || quorumFrontier(stableLEOs, request.Quorum) != quorumLEO {
			return selected, errRecoveryProbeIncomplete
		}
		position := 0
		if pageStart == certifiedCommitted && certifiedCommitted > 0 {
			identity, ok := quorumCommittedIdentityAt(stableReports, 0, certifiedCommitted, request.Quorum)
			if !ok {
				return recoverySelection{}, ch.ErrLogConflict
			}
			selected.Index = certifiedCommitted
			selected.Identity = identity
			selected.CertifiedIdentity = identity
			selected.Supporters = recoverySupportersFor(request.Voters, stableReports, 0, identity)
			position = 1
		}
		for ; position < len(indexes); position++ {
			index := indexes[position]
			identity, ok := quorumIdentityAt(stableReports, position, index, request.Quorum)
			if !ok {
				selected.Continuation = nil
				return selected, nil
			}
			if selected.Index == 0 {
				if index != 1 || identity.PreviousIndex != 0 || identity.PreviousTerm != 0 || identity.PreviousDigest != (ch.EntryDigest{}) {
					return recoverySelection{}, ch.ErrLogConflict
				}
			} else if identity.PreviousIndex != selected.Identity.Index || identity.PreviousTerm != selected.Identity.LeaderTerm ||
				identity.PreviousDigest != selected.Identity.Digest {
				return recoverySelection{}, ch.ErrLogConflict
			}
			selected.Index = index
			selected.Identity = identity
			selected.Supporters = recoverySupportersFor(request.Voters, stableReports, position, identity)
		}
		pageEnd := indexes[len(indexes)-1]
		if pageEnd == quorumLEO {
			selected.Continuation = nil
			return selected, nil
		}
		stable = recoveryIdentitySupporters(stableReports, len(indexes)-1, selected.Identity)
		if len(stable) < request.Quorum {
			return selected, errRecoveryProbeIncomplete
		}
		pageStart = pageEnd + 1
		selected.Continuation = makeRecoveryContinuation(request, certifiedCommitted, quorumLEO, pageStart, selected, stable)
	}
}

func validRecoveryContinuationShape(request recoveryProbeRequest, configured map[ch.NodeID]struct{}) bool {
	continuation := request.Continuation
	if continuation == nil || continuation.ChannelKey != request.ChannelKey || continuation.ChannelID != request.ChannelID ||
		continuation.Leader != request.Leader || continuation.Quorum != request.Quorum ||
		len(continuation.Voters) != len(request.Voters) || len(continuation.Stable) < request.Quorum ||
		len(continuation.Stable) > len(request.Voters) || continuation.CertifiedCommitted > continuation.QuorumLEO ||
		continuation.NextIndex == 0 || continuation.NextIndex > continuation.QuorumLEO {
		return false
	}
	if continuation.CertifiedCommitted == 0 {
		if continuation.CertifiedIdentity != (ch.EntryIdentity{}) {
			return false
		}
	} else if !validEntryIdentity(continuation.CertifiedIdentity) ||
		continuation.CertifiedIdentity.Index != continuation.CertifiedCommitted {
		return false
	}
	for index := range request.Voters {
		if continuation.Voters[index] != request.Voters[index] {
			return false
		}
	}
	firstIndex := continuation.CertifiedCommitted
	if firstIndex == 0 {
		firstIndex = 1
	}
	if continuation.SelectedIndex == 0 {
		if continuation.SelectedIdentity != (ch.EntryIdentity{}) || continuation.NextIndex != firstIndex {
			return false
		}
	} else if continuation.SelectedIdentity.Index != continuation.SelectedIndex ||
		continuation.SelectedIndex == ^uint64(0) || continuation.NextIndex != continuation.SelectedIndex+1 ||
		continuation.SelectedIndex < continuation.CertifiedCommitted || continuation.SelectedIndex > continuation.QuorumLEO ||
		!validEntryIdentity(continuation.SelectedIdentity) {
		return false
	}
	seen := make(map[ch.NodeID]struct{}, len(continuation.Stable))
	for _, voter := range continuation.Stable {
		if _, ok := configured[voter.Voter]; !ok || !validReplicaState(voter.State) {
			return false
		}
		if _, duplicate := seen[voter.Voter]; duplicate {
			return false
		}
		seen[voter.Voter] = struct{}{}
	}
	return true
}

func makeRecoveryContinuation(
	request recoveryProbeRequest,
	certifiedCommitted uint64,
	quorumLEO uint64,
	nextIndex uint64,
	selected recoverySelection,
	stable map[ch.NodeID]ReplicaState,
) *recoveryContinuation {
	continuation := &recoveryContinuation{
		ChannelKey: request.ChannelKey, ChannelID: request.ChannelID,
		Leader: request.Leader, Voters: append([]ch.NodeID(nil), request.Voters...), Quorum: request.Quorum,
		CertifiedCommitted: certifiedCommitted, QuorumLEO: quorumLEO, NextIndex: nextIndex,
		CertifiedIdentity: selected.CertifiedIdentity,
		SelectedIndex:     selected.Index, SelectedIdentity: selected.Identity,
		Stable: make([]recoveryContinuationVoter, 0, len(stable)),
	}
	for _, voter := range request.Voters {
		if state, ok := stable[voter]; ok {
			continuation.Stable = append(continuation.Stable, recoveryContinuationVoter{Voter: voter, State: state})
		}
	}
	return continuation
}

func recoverySupportersFromStable(voters []ch.NodeID, stable map[ch.NodeID]ReplicaState) []recoverySupporter {
	supporters := make([]recoverySupporter, 0, len(stable))
	for _, voter := range voters {
		if state, ok := stable[voter]; ok {
			supporters = append(supporters, recoverySupporter{Voter: voter, State: state})
		}
	}
	return supporters
}

func cloneRecoveryContinuation(source *recoveryContinuation) *recoveryContinuation {
	if source == nil {
		return nil
	}
	cloned := *source
	cloned.Voters = append([]ch.NodeID(nil), source.Voters...)
	cloned.Stable = append([]recoveryContinuationVoter(nil), source.Stable...)
	return &cloned
}

func stableRecoveryVoters(configured []ch.NodeID, stable map[ch.NodeID]ReplicaState) []ch.NodeID {
	voters := make([]ch.NodeID, 0, len(stable))
	for _, voter := range configured {
		if _, ok := stable[voter]; ok {
			voters = append(voters, voter)
		}
	}
	return voters
}

func recoveryIdentitySupporters(reports []recoveryProbeReport, position int, identity ch.EntryIdentity) map[ch.NodeID]ReplicaState {
	supporters := make(map[ch.NodeID]ReplicaState, len(reports))
	for _, report := range reports {
		if position < 0 || position >= len(report.Result.Entries) {
			continue
		}
		entry := report.Result.Entries[position]
		if entry.Present && entry.Identity == identity {
			supporters[report.Voter] = report.Result.State
		}
	}
	return supporters
}

func collectRecoveryProbeRound(ctx context.Context, request recoveryProbeRequest, indexes []uint64, dispatcher recoveryProbeDispatcher) ([]recoveryProbeReport, error) {
	completions := make(chan recoveryProbeCompletion, len(request.Voters))
	localPending := false
	for _, voter := range request.Voters {
		localPending = localPending || voter == request.Leader
	}
	for _, voter := range request.Voters {
		voter := voter
		query := recoveryProbeQuery{
			ChannelKey: request.ChannelKey, ChannelID: request.ChannelID,
			Leader: request.Leader, Voter: voter, Indexes: append([]uint64(nil), indexes...),
			Promise: request.Promise,
		}
		complete := func(result ProbeResult, err error) {
			completions <- recoveryProbeCompletion{voter: voter, result: result, err: err}
		}
		if err := dispatcher.submitRecoveryProbe(ctx, query, complete); err != nil {
			completions <- recoveryProbeCompletion{voter: voter, err: err}
		}
	}

	reports := make([]recoveryProbeReport, 0, len(request.Voters))
	for pending := len(request.Voters); pending > 0; pending-- {
		var completion recoveryProbeCompletion
		// Consume every already-arrived observation, including conflicting or
		// longer tails. Once a configured quorum has answered, an outstanding
		// remote voter need not delay this read proof. Observe the local result
		// first so convergence never mistakes a fast remote quorum for missing
		// local evidence. Subsequent identity pages retain
		// only stable supporters, and repair still refuses to overwrite any
		// existing local suffix before the durable current-authority barrier.
		if len(reports) >= request.Quorum && !localPending {
			select {
			case completion = <-completions:
			default:
				return reports, nil
			}
		} else {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case completion = <-completions:
			}
		}
		if completion.voter == request.Leader {
			localPending = false
		}
		if completion.err != nil && request.Promise != (AuthorityID{}) && errors.Is(completion.err, ch.ErrStaleMeta) {
			// A voter already promised a higher authority: this installation
			// is stale and must not proceed on the remaining voters.
			return nil, ch.ErrStaleMeta
		}
		if completion.err != nil {
			// The installing leader must observe its own store successfully.
			// Remote unavailability is missing quorum evidence; a local storage
			// failure must retain its cause instead of becoming a pending proof.
			if completion.voter == request.Leader {
				return nil, completion.err
			}
			continue
		}
		if !validRecoveryProbeResult(completion.result) || !sameRecoveryProbeIndexes(indexes, completion.result.Entries) {
			return nil, ch.ErrLogConflict
		}
		reports = append(reports, recoveryProbeReport{Voter: completion.voter, Result: completion.result})
	}
	return reports, nil
}

func ascendingRecoveryIndexes(first uint64, count int) []uint64 {
	indexes := make([]uint64, count)
	for index := range indexes {
		indexes[index] = first + uint64(index)
	}
	return indexes
}

// promisedCleanFrontierSelection proves a clean committed frontier directly from
// Round-1 promised voter reports when every answering voter has LEO <= quorumLEO
// (no unproven suffix requiring convergence) and a quorum agrees on exact
// (LEO == Committed == quorumLEO, valid TailIdentity). Because every answering
// voter persisted request.Promise before reading its ExactState, no lower
// authority can mutate that frontier, eliminating the redundant {quorumLEO}
// Round-2 page probe on clean cold channels.
func promisedCleanFrontierSelection(
	voters []ch.NodeID,
	reports []recoveryProbeReport,
	quorumLEO uint64,
	quorum int,
) (recoverySelection, bool) {
	if quorumLEO == 0 || len(reports) < quorum {
		return recoverySelection{}, false
	}
	for _, report := range reports {
		if report.Result.State.LEO > quorumLEO {
			return recoverySelection{}, false
		}
	}
	counts := make(map[ch.EntryIdentity]int, len(reports))
	var matched ch.EntryIdentity
	matchedOK := false
	for _, report := range reports {
		st := report.Result.State
		if st.LEO != quorumLEO || st.Committed != quorumLEO || st.TailIdentity.Index != quorumLEO || !validEntryIdentity(st.TailIdentity) {
			continue
		}
		counts[st.TailIdentity]++
		if counts[st.TailIdentity] >= quorum {
			matched = st.TailIdentity
			matchedOK = true
			break
		}
	}
	if !matchedOK {
		return recoverySelection{}, false
	}
	byVoter := make(map[ch.NodeID]ReplicaState, len(reports))
	for _, report := range reports {
		st := report.Result.State
		if st.LEO == quorumLEO && st.Committed == quorumLEO && st.TailIdentity == matched {
			byVoter[report.Voter] = st
		}
	}
	supporters := make([]recoverySupporter, 0, len(byVoter))
	for _, voter := range voters {
		if st, ok := byVoter[voter]; ok {
			supporters = append(supporters, recoverySupporter{Voter: voter, State: st})
		}
	}
	if len(supporters) < quorum {
		return recoverySelection{}, false
	}
	return recoverySelection{
		Index:              quorumLEO,
		Identity:           matched,
		CertifiedCommitted: quorumLEO,
		CertifiedIdentity:  matched,
		Supporters:         supporters,
	}, true
}
