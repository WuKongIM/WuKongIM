package cluster

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

// ErrPersonDirectoryBusy rejects excess cold SEND waiters before append.
var ErrPersonDirectoryBusy = fmt.Errorf("%w: person-directory wait capacity exhausted", channelappend.ErrRouteNotReady)

var errPersonDirectoryBatcherStopped = errors.New("cluster: person-directory batcher stopped")

const (
	personDirectoryBatchMaxItems = 128
	personDirectoryQueueMaxItems = 4096
	// Cold channels collect briefly for Slot-grouped proposals. Ready channels
	// bypass this owner entirely; low-rate first sends never wait a 50ms window.
	// While another batch is already active, subsequent waves use a wider
	// adaptive burst window (still sealing immediately at targetItems) so
	// cold-creation storms coalesce into full Slot batches instead of firing
	// 1-item waves every millisecond.
	personDirectoryBatchTargetItems      = 32
	personDirectoryBatchMaxActive        = 8
	personDirectoryBatchCollectWait      = time.Millisecond
	personDirectoryBatchBurstCollectWait = 20 * time.Millisecond
	personDirectoryBatchTimeout          = 4 * time.Second
)

type personDirectoryBatchNode interface {
	PreparePersonDirectoryTaskWaves(context.Context, []metadb.PersonDirectoryTask, func(int, metadb.PersonDirectoryAppendFence, error))
}

type personDirectoryMutation struct {
	task metadb.PersonDirectoryTask
}

type personDirectoryBatchAdmission struct {
	ctx      context.Context
	mutation personDirectoryMutation
}

type personDirectoryBatchOutcome struct {
	fence metadb.PersonDirectoryAppendFence
	index int
	err   error
}

type personDirectoryKey struct {
	metadb.ChannelKey
	generation uint64
}

func (m personDirectoryMutation) key() personDirectoryKey {
	return personDirectoryKey{ChannelKey: metadb.ChannelKey{ChannelID: m.task.ChannelID, ChannelType: m.task.ChannelType}, generation: m.task.Generation}
}

type personDirectoryBatcher struct {
	node       personDirectoryBatchNode
	goroutines *goruntimeregistry.Registry
	ctx        context.Context
	cancel     context.CancelFunc

	mu      sync.Mutex
	current *personDirectoryBatch
	// pending keeps admission order across collecting and waiting batches.
	// Only ready entries may share an already available execution credit.
	pending []*personDirectoryBatch
	// inflight owns every admitted Channel until its sealed durable batch
	// reaches a terminal result. It prevents later callers from starting a
	// duplicate cross-Slot transaction after current advances to a new batch.
	inflight    map[personDirectoryKey]*personDirectoryEntry
	queuedItems int
	// waiters counts retained callers independently of distinct channel generations.
	waiters int
	// maxQueued bounds owned directory mutations independently from active batches.
	maxQueued int
	// capacity is closed and replaced whenever queued ownership is released.
	capacity         chan struct{}
	collectWait      time.Duration
	burstCollectWait time.Duration
	targetItems      int
	timeout          time.Duration
	active           chan struct{}
	stopped          bool
	owners           int
	stoppedDone      chan struct{}
	stopOnce         sync.Once
}

type personDirectoryBatch struct {
	entries map[personDirectoryKey]*personDirectoryEntry
	order   []*personDirectoryEntry
	trigger chan struct{}
	once    sync.Once
	sealed  bool
	// ready ends initial collection; claimed transfers all work to one owner.
	ready   bool
	claimed chan struct{}
}

type personDirectoryEntry struct {
	mutation personDirectoryMutation
	waiters  map[*personDirectoryWaiter]struct{}
	canceled bool
}

type personDirectoryWaiter struct {
	entry  *personDirectoryEntry
	result chan personDirectoryBatchOutcome
}

func newPersonDirectoryBatcher(node personDirectoryBatchNode, goroutines *goruntimeregistry.Registry) *personDirectoryBatcher {
	ctx, cancel := context.WithCancel(context.Background())
	if goroutines == nil {
		goroutines = goruntimeregistry.Default()
	}
	return &personDirectoryBatcher{
		node: node, goroutines: goroutines, ctx: ctx, cancel: cancel,
		collectWait: personDirectoryBatchCollectWait, burstCollectWait: personDirectoryBatchBurstCollectWait,
		targetItems: personDirectoryBatchTargetItems, timeout: personDirectoryBatchTimeout,
		active: make(chan struct{}, personDirectoryBatchMaxActive), capacity: make(chan struct{}),
		maxQueued: personDirectoryQueueMaxItems, inflight: make(map[personDirectoryKey]*personDirectoryEntry), stoppedDone: make(chan struct{}),
	}
}

// Stop seals admission, cancels active durable calls, and joins every owned
// batch goroutine before returning. A timed-out caller may call Stop again to
// continue joining the same terminal lifecycle.
func (b *personDirectoryBatcher) Stop(ctx context.Context) error {
	if b == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	if !b.stopped {
		b.stopped = true
		b.cancel()
		if b.current != nil {
			b.current.sealed = true
			b.current.once.Do(func() { close(b.current.trigger) })
		}
		b.signalCapacityLocked()
		if b.owners == 0 {
			b.stopOnce.Do(func() { close(b.stoppedDone) })
		}
	}
	done := b.stoppedDone
	b.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *personDirectoryBatcher) ensure(ctx context.Context, mutation personDirectoryMutation) error {
	_, err := b.ensureOne(ctx, mutation)
	return err
}

// ensureOne admits one person-directory mutation and awaits its outcome using a
// native Go select instead of reflect.Select, avoiding reflection slice and
// interface boxing allocations on the single-send cold path.
func (b *personDirectoryBatcher) ensureOne(ctx context.Context, mutation personDirectoryMutation) (metadb.PersonDirectoryAppendFence, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return metadb.PersonDirectoryAppendFence{}, err
	}
	if b == nil || b.node == nil || mutation.task.ChannelID == "" || mutation.task.ChannelType != 1 {
		return metadb.PersonDirectoryAppendFence{}, metadb.ErrInvalidArgument
	}
	waiter, err := b.admit(ctx, mutation)
	if err != nil {
		return metadb.PersonDirectoryAppendFence{}, err
	}
	select {
	case outcome, ok := <-waiter.result:
		if !ok {
			return metadb.PersonDirectoryAppendFence{}, metadb.ErrInvalidArgument
		}
		return outcome.fence, outcome.err
	case <-ctx.Done():
		b.detach(waiter)
		return metadb.PersonDirectoryAppendFence{}, ctx.Err()
	}
}

func (b *personDirectoryBatcher) ensureBatch(admissions []personDirectoryBatchAdmission) []error {
	results := make([]error, len(admissions))
	b.ensureBatchWaves(admissions, func(wave []personDirectoryBatchOutcome) {
		for _, outcome := range wave {
			results[outcome.index] = outcome.err
		}
	})
	return results
}

func (b *personDirectoryBatcher) ensureBatchWaves(admissions []personDirectoryBatchAdmission, emit func([]personDirectoryBatchOutcome)) {
	if len(admissions) == 1 {
		fence, err := b.ensureOne(admissions[0].ctx, admissions[0].mutation)
		if emit != nil {
			emit([]personDirectoryBatchOutcome{{index: 0, fence: fence, err: err}})
		}
		return
	}
	waiters := make([]*personDirectoryWaiter, len(admissions))
	contexts := make([]context.Context, len(admissions))
	immediate := make([]personDirectoryBatchOutcome, 0, len(admissions))
	for i, admission := range admissions {
		ctx := admission.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		contexts[i] = ctx
		if err := ctx.Err(); err != nil {
			immediate = append(immediate, personDirectoryBatchOutcome{index: i, err: err})
			continue
		}
		if b == nil || b.node == nil || admission.mutation.task.ChannelID == "" || admission.mutation.task.ChannelType != 1 {
			immediate = append(immediate, personDirectoryBatchOutcome{index: i, err: metadb.ErrInvalidArgument})
			continue
		}
		waiter, err := b.admit(ctx, admission.mutation)
		if err != nil {
			immediate = append(immediate, personDirectoryBatchOutcome{index: i, err: err})
			continue
		}
		waiters[i] = waiter
	}
	if len(immediate) > 0 && emit != nil {
		emit(immediate)
	}

	cases := make([]reflect.SelectCase, len(waiters)*2)
	for i := range cases {
		cases[i].Dir = reflect.SelectRecv
	}
	remaining := 0
	for i, waiter := range waiters {
		if waiter == nil {
			continue
		}
		remaining++
		cases[i*2] = reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(waiter.result)}
		if done := contexts[i].Done(); done != nil {
			cases[i*2+1] = reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(done)}
		}
	}
	for remaining > 0 {
		wave := make([]personDirectoryBatchOutcome, 0, remaining)
		chosen, value, ok := reflect.Select(cases)
		wave = append(wave, b.completeSelectedDirectoryAdmission(chosen, value, ok, waiters, contexts, cases))
		remaining--
		for remaining > 0 {
			withDefault := append(cases, reflect.SelectCase{Dir: reflect.SelectDefault})
			chosen, value, ok = reflect.Select(withDefault)
			if chosen == len(cases) {
				break
			}
			wave = append(wave, b.completeSelectedDirectoryAdmission(chosen, value, ok, waiters, contexts, cases))
			remaining--
		}
		sort.Slice(wave, func(i, j int) bool { return wave[i].index < wave[j].index })
		if emit != nil {
			emit(wave)
		}
	}
}

func (b *personDirectoryBatcher) completeSelectedDirectoryAdmission(
	chosen int,
	value reflect.Value,
	ok bool,
	waiters []*personDirectoryWaiter,
	contexts []context.Context,
	cases []reflect.SelectCase,
) personDirectoryBatchOutcome {
	index := chosen / 2
	waiter := waiters[index]
	cases[index*2].Chan = reflect.Value{}
	cases[index*2+1].Chan = reflect.Value{}
	if chosen%2 == 1 {
		b.detach(waiter)
		return personDirectoryBatchOutcome{index: index, err: contexts[index].Err()}
	}
	if !ok {
		return personDirectoryBatchOutcome{index: index, err: metadb.ErrInvalidArgument}
	}
	outcome := value.Interface().(personDirectoryBatchOutcome)
	outcome.index = index
	return outcome
}

func (b *personDirectoryBatcher) admit(ctx context.Context, mutation personDirectoryMutation) (*personDirectoryWaiter, error) {
	for {
		waiter := &personDirectoryWaiter{result: make(chan personDirectoryBatchOutcome, 1)}
		b.mu.Lock()
		if b.stopped {
			b.mu.Unlock()
			return nil, errPersonDirectoryBatcherStopped
		}
		if b.waiters >= personDirectoryQueueMaxItems {
			b.mu.Unlock()
			return nil, ErrPersonDirectoryBusy
		}
		key := mutation.key()
		if entry := b.inflight[key]; entry != nil && !entry.canceled {
			waiter.entry = entry
			entry.waiters[waiter] = struct{}{}
			b.waiters++
			b.mu.Unlock()
			return waiter, nil
		}
		batch := b.current
		if b.queuedItems < b.maxQueued {
			if batch == nil || batch.sealed || len(batch.order) >= personDirectoryBatchMaxItems {
				if b.owners >= personDirectoryQueueMaxItems/personDirectoryBatchTargetItems+personDirectoryBatchMaxActive {
					b.mu.Unlock()
					return nil, ErrPersonDirectoryBusy
				}
				batch = &personDirectoryBatch{entries: make(map[personDirectoryKey]*personDirectoryEntry), trigger: make(chan struct{}), claimed: make(chan struct{})}
				b.current = batch
				b.pending = append(b.pending, batch)
				b.owners++
				goruntimeregistry.SafeGo(b.goroutines, goruntimeregistry.TaskMessageDirectoryBatch, func() {
					defer b.ownerDone()
					b.run(batch)
				})
			}
			entry := &personDirectoryEntry{mutation: mutation, waiters: map[*personDirectoryWaiter]struct{}{waiter: {}}}
			waiter.entry = entry
			batch.entries[key] = entry
			batch.order = append(batch.order, entry)
			b.inflight[key] = entry
			b.queuedItems++
			b.waiters++
			if len(batch.order) >= b.targetItems {
				// Seal while admission still owns b.mu. Merely waking run lets a
				// vector caller append the rest of its wave before the owner is
				// scheduled, silently turning the latency target into maxItems.
				batch.sealed = true
				batch.ready = true
				if b.current == batch {
					b.current = nil
				}
				batch.once.Do(func() { close(batch.trigger) })
			}
			b.mu.Unlock()
			return waiter, nil
		}
		capacity := b.capacity
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-b.ctx.Done():
			return nil, errPersonDirectoryBatcherStopped
		case <-capacity:
		}
	}
}

func (b *personDirectoryBatcher) detach(waiter *personDirectoryWaiter) {
	if waiter == nil || waiter.entry == nil {
		return
	}
	b.mu.Lock()
	entry := waiter.entry
	if _, ok := entry.waiters[waiter]; ok {
		delete(entry.waiters, waiter)
		b.waiters--
	}
	if len(entry.waiters) == 0 && !entry.canceled {
		batch := b.current
		key := entry.mutation.key()
		if batch != nil && !batch.sealed && batch.entries[key] == entry {
			entry.canceled = true
			delete(batch.entries, key)
			if b.inflight[key] == entry {
				delete(b.inflight, key)
			}
			b.queuedItems--
			b.signalCapacityLocked()
		}
	}
	b.mu.Unlock()
}

func (b *personDirectoryBatcher) collectWaitForRun() time.Duration {
	wait := b.collectWait
	if b.burstCollectWait > wait && wait == personDirectoryBatchCollectWait && len(b.active) > 0 {
		return b.burstCollectWait
	}
	return wait
}

func (b *personDirectoryBatcher) run(batch *personDirectoryBatch) {
	timer := time.NewTimer(b.collectWaitForRun())
	select {
	case <-batch.trigger:
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	case <-timer.C:
	case <-b.ctx.Done():
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}

	// Partial collection may continue while execution is busy. A ready full
	// batch retains its latency target; only an owner that had to wait may
	// coalesce an already-queued prefix within the existing physical bound.
	b.mu.Lock()
	batch.ready = true
	b.mu.Unlock()
	for {
		select {
		case <-batch.claimed:
			return
		default:
		}
		acquired, waited := false, false
		select {
		case b.active <- struct{}{}:
			acquired = true
		default:
			waited = true
			select {
			case b.active <- struct{}{}:
				acquired = true
			case <-batch.claimed:
				return
			case <-b.ctx.Done():
			}
		}
		b.mu.Lock()
		entries := b.takeReadyLocked(waited)
		b.mu.Unlock()
		b.execute(entries, acquired)
		if acquired {
			<-b.active
		}
		// Another owner may have claimed this caller's batch. If this owner
		// instead serviced an older prefix, it keeps responsibility for its
		// original waiting batch until a real owner takes it or Stop drains it.
	}
}

// takeReadyLocked transfers a bounded ready prefix without waiting for more
// work. Unready collectors retain their original timer and current ownership.
func (b *personDirectoryBatcher) takeReadyLocked(coalesce bool) []*personDirectoryEntry {
	var entries []*personDirectoryEntry
	owned := 0
	selected := false
	remaining := b.pending[:0]
	for _, batch := range b.pending {
		if !batch.ready || (selected && (!coalesce || owned+len(batch.order) > personDirectoryBatchMaxItems)) {
			remaining = append(remaining, batch)
			// A ready head that cannot fit must not be bypassed by smaller work.
			if batch.ready {
				coalesce = false
			}
			continue
		}
		selected = true
		owned += len(batch.order)
		batch.sealed = true
		if b.current == batch {
			b.current = nil
		}
		for _, entry := range batch.order {
			if !entry.canceled {
				entries = append(entries, entry)
			}
		}
		close(batch.claimed)
	}
	clear(b.pending[len(remaining):])
	b.pending = remaining
	return entries
}

// execute owns every selected mutation through the actual durable call and
// publishes each terminal result once, even when original waiting owners exit.
func (b *personDirectoryBatcher) execute(entries []*personDirectoryEntry, acquired bool) {
	if len(entries) == 0 {
		return
	}

	completed := make([]bool, len(entries))
	complete := func(index int, fence metadb.PersonDirectoryAppendFence, err error) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if index < 0 || index >= len(entries) || completed[index] {
			return
		}
		completed[index] = true
		entry := entries[index]
		released := false
		if !entry.canceled {
			b.queuedItems--
			released = true
		}
		key := entry.mutation.key()
		if b.inflight[key] == entry {
			delete(b.inflight, key)
		}
		for waiter := range entry.waiters {
			waiter.result <- personDirectoryBatchOutcome{fence: fence, err: err}
		}
		b.waiters -= len(entry.waiters)
		entry.waiters = nil
		if released {
			b.signalCapacityLocked()
		}
	}
	if acquired && b.ctx.Err() == nil {
		ctx, cancel := context.WithTimeout(b.ctx, b.timeout)
		b.submit(ctx, entries, complete)
		cancel()
	} else {
		for i := range entries {
			complete(i, metadb.PersonDirectoryAppendFence{}, b.ctx.Err())
		}
	}
	for i := range entries {
		if !completed[i] {
			complete(i, metadb.PersonDirectoryAppendFence{}, metadb.ErrInvalidArgument)
		}
	}
}

func (b *personDirectoryBatcher) ownerDone() {
	b.mu.Lock()
	b.owners--
	if b.stopped && b.owners == 0 {
		b.stopOnce.Do(func() { close(b.stoppedDone) })
	}
	b.mu.Unlock()
}

func (b *personDirectoryBatcher) signalCapacityLocked() {
	close(b.capacity)
	b.capacity = make(chan struct{})
}

func (b *personDirectoryBatcher) submit(ctx context.Context, entries []*personDirectoryEntry, complete func(int, metadb.PersonDirectoryAppendFence, error)) {
	tasks := make([]metadb.PersonDirectoryTask, 0, len(entries))
	for _, entry := range entries {
		tasks = append(tasks, entry.mutation.task)
	}
	b.node.PreparePersonDirectoryTaskWaves(ctx, tasks, func(index int, fence metadb.PersonDirectoryAppendFence, err error) {
		if err != nil {
			err = fmt.Errorf("%w: %w", channelappend.ErrRouteNotReady, err)
		}
		complete(index, fence, err)
	})
}
