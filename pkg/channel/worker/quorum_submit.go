package worker

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

// errQuorumSubmitPanic reports an ambiguous commit whose submission panicked.
var errQuorumSubmitPanic = errors.New("channel worker: quorum submit panic; outcome unknown")

// quorumSubmitter is the optional callback-driven commit seam. A nil return
// transfers exactly one completion callback; an error transfers none.
type quorumSubmitter interface {
	SubmitCommit(context.Context, replication.Proposal, func(replication.Receipt, error)) error
}

// quorumReceiverSubmitter is the zero-closure CommitReceiver commit seam.
type quorumReceiverSubmitter interface {
	SubmitCommitReceiver(context.Context, replication.Proposal, replication.CommitReceiver) error
}

// quorumResolvePendingReceiverSubmitter asynchronously converges an ambiguous
// pending proposal retained on a Channel sequencer.
type quorumResolvePendingReceiverSubmitter interface {
	SubmitResolvePendingReceiver(context.Context, ch.ChannelKey, replication.AuthorityID, replication.CommitReceiver) (bool, error)
}

var deferredQuorumCommitPool sync.Pool

func acquireDeferredQuorumCommit() *deferredQuorumCommit {
	if raw := deferredQuorumCommitPool.Get(); raw != nil {
		return raw.(*deferredQuorumCommit)
	}
	return &deferredQuorumCommit{}
}

// deferredQuorumCommit binds the once-only completion state and embedded result
// payload for one deferred quorum commit into a single pooled allocation instead
// of separate sync.Once, closure, and QuorumCommitResult heap allocations.
type deferredQuorumCommit struct {
	pool           *Pool
	task           Task
	taskCtx        context.Context
	cancel         context.CancelFunc
	started        time.Time
	result         QuorumCommitResult
	done           atomic.Bool
	poolable       bool
	usedReceiver   bool
	abandoned      atomic.Bool
	resultReleased atomic.Bool
	refs           atomic.Int32
}

func (c *deferredQuorumCommit) releaseRef() {
	if c.refs.Add(-1) != 0 {
		return
	}
	if !c.poolable || c.abandoned.Load() {
		return
	}
	*c = deferredQuorumCommit{}
	deferredQuorumCommitPool.Put(c)
}

func (c *deferredQuorumCommit) finish(receipt replication.Receipt, err error) {
	c.finishWithRetire(receipt, err, false)
}

func (c *deferredQuorumCommit) finishWithRetire(receipt replication.Receipt, err error, retire bool) {
	if !c.done.CompareAndSwap(false, true) {
		return
	}
	defer c.pool.deferredWG.Done()
	defer c.pool.outstanding.Add(-1)
	qcTask := c.task.QuorumCommit
	c.task.QuorumCommit = nil
	if c.usedReceiver && !retire {
		ReleaseQuorumCommitTask(qcTask)
	}
	c.result.Receipt = receipt
	res := normalizeContextErr(c.taskCtx, Result{Kind: c.task.Kind, Fence: c.task.Fence, Err: err, QuorumCommit: &c.result})
	c.cancel()
	res.Duration = nonNegativeDuration(time.Since(c.started))
	c.pool.observeTask(res.Kind, res.Err, res.Duration)
	res.AppendObservation = rpctrace.BeginAppendPhase(c.taskCtx, rpctrace.StageChannelReactorComplete)
	if c.poolable && !retire {
		res.quorumCommitOwner = c
		c.pool.sink.Complete(res)
		return
	}
	c.abandoned.Store(true)
	c.pool.sink.Complete(res)
	c.releaseRef()
}

// CompleteCommit implements replication.CommitReceiver so deferred commits
// avoid allocating a per-commit method-value closure on SubmitCommit.
func (c *deferredQuorumCommit) CompleteCommit(receipt replication.Receipt, err error) {
	c.finishWithRetire(receipt, err, false)
}

func (c *deferredQuorumCommit) submit(submitter quorumSubmitter) (err error) {
	defer func() {
		if value := recover(); value != nil {
			// Ownership is ambiguous after a panic; the log may still call back.
			c.finishWithRetire(replication.Receipt{}, errQuorumSubmitPanic, true)
			err = nil
		}
	}()
	if receiverSub, ok := submitter.(quorumReceiverSubmitter); ok {
		c.usedReceiver = true
		return receiverSub.SubmitCommitReceiver(c.taskCtx, c.task.QuorumCommit.Proposal, c)
	}
	c.poolable = false
	return submitter.SubmitCommit(c.taskCtx, c.task.QuorumCommit.Proposal, c.finish)
}

func (p *Pool) roundCancelContext(parent context.Context) context.Context {
	if parent == nil || parent.Done() == nil {
		return parent
	}
	p.cancelHubMu.Lock()
	if p.cancelHubParent == parent && p.cancelHubCtx != nil {
		hub := p.cancelHubCtx
		p.cancelHubMu.Unlock()
		return hub
	}
	if p.cancelHubParent == nil {
		hub, stop := replication.NewCancelHubContext(parent)
		p.cancelHubParent = parent
		p.cancelHubCtx = hub
		p.stopCancelHub = stop
		p.cancelHubMu.Unlock()
		return hub
	}
	p.cancelHubMu.Unlock()
	return parent
}

// runDeferredQuorumCommit starts one quorum commit and returns the worker
// immediately. The task keeps its budget, context, and a join slot until the
// log publishes the single terminal result.
func (p *Pool) runDeferredQuorumCommit(ctx context.Context, queued queuedTask, submitter quorumSubmitter) {
	task := queued.task
	p.observeWait(task.Kind, time.Since(queued.enqueuedAt))
	taskCtx, cancel := taskContext(p.roundCancelContext(ctx), task.Context)
	// The admitted task keeps its pool-owned cancellation and its observation.
	taskCtx = rpctrace.Copy(taskCtx, task.Context)
	p.deferredWG.Add(1)
	_, canRecycle := p.sink.(ReleasingCompletionSink)
	commit := acquireDeferredQuorumCommit()
	commit.pool = p
	commit.task = task
	commit.taskCtx = taskCtx
	commit.cancel = cancel
	commit.started = time.Now()
	commit.poolable = canRecycle
	commit.refs.Store(2)
	if err := commit.submit(submitter); err != nil {
		commit.finishWithRetire(replication.Receipt{}, err, true)
	}
	commit.releaseRef()
}

type deferredQuorumResolvePending struct {
	pool    *Pool
	task    Task
	taskCtx context.Context
	cancel  context.CancelFunc
	started time.Time
	result  QuorumResolvePendingResult
	done    atomic.Bool
}

func (c *deferredQuorumResolvePending) finish(receipt replication.Receipt, resolved bool, err error) {
	if !c.done.CompareAndSwap(false, true) {
		return
	}
	defer c.pool.deferredWG.Done()
	defer c.pool.outstanding.Add(-1)
	c.result.Resolved = resolved
	c.result.Receipt = receipt
	res := normalizeContextErr(c.taskCtx, Result{Kind: c.task.Kind, Fence: c.task.Fence, Err: err, QuorumResolvePending: &c.result})
	c.cancel()
	res.Duration = nonNegativeDuration(time.Since(c.started))
	c.pool.observeTask(res.Kind, res.Err, res.Duration)
	c.pool.sink.Complete(res)
}

// CompleteCommit implements replication.CommitReceiver for pending resolution.
func (c *deferredQuorumResolvePending) CompleteCommit(receipt replication.Receipt, err error) {
	c.finish(receipt, err == nil, err)
}

func (c *deferredQuorumResolvePending) submit(submitter quorumResolvePendingReceiverSubmitter) (started bool, err error) {
	defer func() {
		if value := recover(); value != nil {
			c.finish(replication.Receipt{}, false, errQuorumSubmitPanic)
			started = true
			err = nil
		}
	}()
	return submitter.SubmitResolvePendingReceiver(c.taskCtx, c.task.Fence.ChannelKey, c.task.QuorumResolvePending.Authority, c)
}

func (p *Pool) runDeferredQuorumResolvePending(ctx context.Context, queued queuedTask, submitter quorumResolvePendingReceiverSubmitter) {
	task := queued.task
	p.observeWait(task.Kind, time.Since(queued.enqueuedAt))
	taskCtx, cancel := taskContext(p.roundCancelContext(ctx), task.Context)
	p.deferredWG.Add(1)
	resolve := &deferredQuorumResolvePending{
		pool:    p,
		task:    task,
		taskCtx: taskCtx,
		cancel:  cancel,
		started: time.Now(),
	}
	if task.Fence.ChannelKey == "" || task.QuorumResolvePending.Authority == (replication.AuthorityID{}) {
		resolve.finish(replication.Receipt{}, false, ch.ErrInvalidConfig)
		return
	}
	started, err := resolve.submit(submitter)
	if err != nil {
		resolve.finish(replication.Receipt{}, false, err)
		return
	}
	if !started {
		resolve.finish(replication.Receipt{}, false, nil)
	}
}
