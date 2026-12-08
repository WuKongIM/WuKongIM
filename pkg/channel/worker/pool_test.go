package worker

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/channel/transport"
	"github.com/stretchr/testify/require"
)

func TestPoolRunsTaskAndReportsCompletion(t *testing.T) {
	sink := &captureSink{}
	pool, err := NewPool(PoolConfig{Name: "test", Workers: 1, QueueSize: 1}, Deps{}, sink)
	require.NoError(t, err)
	defer pool.Close()

	fence := ch.Fence{ChannelKey: ch.ChannelKey("1:a"), Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 1}
	err = pool.Submit(context.Background(), Task{Kind: TaskFunc, Fence: fence, RunFunc: func(context.Context) Result { return Result{Fence: fence} }})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return sink.Len() == 1 }, time.Second, time.Millisecond)
}

func TestPoolReturnsBackpressureWhenQueueFull(t *testing.T) {
	sink := &captureSink{}
	pool, err := NewPool(PoolConfig{Name: "test", Workers: 1, QueueSize: 1}, Deps{}, sink)
	require.NoError(t, err)
	defer pool.Close()

	block := make(chan struct{})
	started := make(chan struct{})
	defer close(block)
	fence := ch.Fence{ChannelKey: ch.ChannelKey("1:a"), Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 1}
	require.NoError(t, pool.Submit(context.Background(), Task{Kind: TaskFunc, Fence: fence, RunFunc: func(context.Context) Result {
		close(started)
		<-block
		return Result{Fence: fence}
	}}))
	require.Eventually(t, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	}, time.Second, time.Millisecond)
	require.NoError(t, pool.Submit(context.Background(), Task{Kind: TaskFunc, Fence: fence, RunFunc: func(context.Context) Result { return Result{Fence: fence} }}))
	err = pool.Submit(context.Background(), Task{Kind: TaskFunc, Fence: fence, RunFunc: func(context.Context) Result { return Result{Fence: fence} }})
	require.ErrorIs(t, err, ch.ErrBackpressured)
}

func TestPoolReportsInflightCurrentAndPeak(t *testing.T) {
	sink := &captureSink{}
	pool, err := NewPool(PoolConfig{Name: "test", Workers: 1, QueueSize: 1}, Deps{}, sink)
	require.NoError(t, err)
	defer pool.Close()

	obs := &captureWorkerObserver{}
	pool.SetQueueObserver(obs)

	block := make(chan struct{})
	release := sync.Once{}
	defer release.Do(func() { close(block) })
	started := make(chan struct{})
	fence := ch.Fence{ChannelKey: ch.ChannelKey("1:a"), Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 1}
	require.NoError(t, pool.Submit(context.Background(), Task{Kind: TaskFunc, Fence: fence, RunFunc: func(context.Context) Result {
		close(started)
		<-block
		return Result{Fence: fence}
	}}))

	require.Eventually(t, func() bool {
		select {
		case <-started:
		default:
			return false
		}
		return obs.Inflight("test") == 1 && obs.InflightPeak("test") == 1
	}, time.Second, time.Millisecond)

	release.Do(func() { close(block) })
	require.Eventually(t, func() bool {
		return obs.Inflight("test") == 0 && obs.InflightPeak("test") == 1
	}, time.Second, time.Millisecond)
}

func TestPoolDoesNotPublishOlderInflightAfterPhysicalZero(t *testing.T) {
	sink := &captureSink{}
	pool, err := NewPool(PoolConfig{Name: "test", Workers: 2, QueueSize: 2}, Deps{}, sink)
	require.NoError(t, err)
	defer pool.Close()

	obs := newBlockingInflightObserver()
	pool.SetQueueObserver(obs)
	firstStarted := make(chan struct{})
	secondStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	releaseSecond := make(chan struct{})
	var releaseFirstOnce, releaseSecondOnce, releaseObsOnce sync.Once
	unblockFirst := func() { releaseFirstOnce.Do(func() { close(releaseFirst) }) }
	unblockSecond := func() { releaseSecondOnce.Do(func() { close(releaseSecond) }) }
	unblockObs := func() { releaseObsOnce.Do(func() { close(obs.release) }) }
	defer func() {
		unblockObs()
		unblockFirst()
		unblockSecond()
	}()
	for index, task := range []struct {
		started chan struct{}
		release chan struct{}
	}{
		{started: firstStarted, release: releaseFirst},
		{started: secondStarted, release: releaseSecond},
	} {
		index, task := index, task
		require.NoError(t, pool.Submit(context.Background(), Task{
			Kind:  TaskFunc,
			Fence: ch.Fence{ChannelKey: ch.ChannelKey(fmt.Sprintf("1:inflight-%d", index)), OpID: ch.OpID(index + 1)},
			RunFunc: func(context.Context) Result {
				close(task.started)
				<-task.release
				return Result{}
			},
		}))
	}
	for _, started := range []chan struct{}{firstStarted, secondStarted} {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for both worker tasks to start")
		}
	}
	require.Eventually(t, func() bool { return obs.Inflight("test") == 2 }, time.Second, time.Millisecond)
	obs.Arm()
	unblockFirst()
	select {
	case <-obs.blocked:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for older inflight=1 publication")
	}
	unblockSecond()
	require.Eventually(t, func() bool { return pool.inflight.Load() == 0 }, time.Second, time.Millisecond)
	unblockObs()
	require.Eventually(t, func() bool { return sink.Len() == 2 }, time.Second, time.Millisecond)
	if got := obs.Inflight("test"); got != 0 {
		t.Fatalf("published inflight = %d, want physical zero", got)
	}
}

func TestPoolDoesNotPublishOlderQueueDepthAfterPhysicalZero(t *testing.T) {
	sink := &captureSink{}
	pool, err := NewPool(PoolConfig{Name: "test", Workers: 1, QueueSize: 2}, Deps{}, sink)
	require.NoError(t, err)
	defer pool.Close()

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	releaseFirstOnce := sync.Once{}
	defer releaseFirstOnce.Do(func() { close(releaseFirst) })
	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskFunc,
		Fence: ch.Fence{ChannelKey: "1:queue-first", OpID: 1},
		RunFunc: func(context.Context) Result {
			close(firstStarted)
			<-releaseFirst
			return Result{}
		},
	}))
	select {
	case <-firstStarted:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for first worker task")
	}

	obs := newBlockingQueueDepthObserver()
	observerReleaseOnce := sync.Once{}
	defer observerReleaseOnce.Do(func() { close(obs.release) })
	pool.SetQueueObserver(obs)
	obs.Arm()
	submitDone := make(chan error, 1)
	go func() {
		submitDone <- pool.Submit(context.Background(), Task{
			Kind:    TaskFunc,
			Fence:   ch.Fence{ChannelKey: "1:queue-second", OpID: 2},
			RunFunc: func(context.Context) Result { return Result{} },
		})
	}()
	select {
	case <-obs.blocked:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for older queue depth=1 publication")
	}

	releaseFirstOnce.Do(func() { close(releaseFirst) })
	select {
	case <-obs.zeroObserved:
	case <-time.After(25 * time.Millisecond):
		// The corrected path serializes the physical-zero callback behind the
		// blocked older publication. Releasing it below lets zero publish last.
	}
	observerReleaseOnce.Do(func() { close(obs.release) })
	select {
	case err := <-submitDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for second submit")
	}
	require.Eventually(t, func() bool { return sink.Len() == 2 }, time.Second, time.Millisecond)
	if got := obs.Depth("test"); got != 0 {
		t.Fatalf("published queue depth = %d, want physical zero", got)
	}
}

func TestPoolReportsCapacityWorkersAdmissionWaitAndTaskDuration(t *testing.T) {
	obs := &recordingPoolPressureObserver{}
	sink := &captureSink{ch: make(chan Result, 1)}
	pool, err := NewPool(PoolConfig{Name: "store_append", Workers: 1, QueueSize: 2}, Deps{}, sink)
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	defer pool.Close()
	pool.SetQueueObserver(obs)

	err = pool.Submit(context.Background(), Task{
		Kind: TaskFunc,
		RunFunc: func(context.Context) Result {
			time.Sleep(time.Millisecond)
			return Result{Kind: TaskFunc}
		},
	})
	if err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	select {
	case <-sink.ch:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for worker result")
	}

	if got := obs.workers["store_append"]; got != 1 {
		t.Fatalf("workers = %d, want 1", got)
	}
	if got := obs.capacity["store_append"]; got != 2 {
		t.Fatalf("capacity = %d, want 2", got)
	}
	if got := obs.admissions["store_append:ok"]; got != 1 {
		t.Fatalf("ok admissions = %d, want 1", got)
	}
	if got := obs.waits["store_append:func"]; got == 0 {
		t.Fatal("queue wait was not observed")
	}
	if got := obs.tasks["store_append:func:ok"]; got == 0 {
		t.Fatal("task duration was not observed")
	}
}

func TestPoolReportsAntsPoolUsage(t *testing.T) {
	obs := &recordingPoolPressureObserver{}
	sink := &captureSink{ch: make(chan Result, 1)}
	pool, err := NewPool(PoolConfig{Name: "store_append", Workers: 1, QueueSize: 2}, Deps{}, sink)
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	block := make(chan struct{})
	release := sync.Once{}
	defer func() {
		release.Do(func() { close(block) })
		_ = pool.Close()
	}()
	pool.SetQueueObserver(obs)

	started := make(chan struct{})
	if err := pool.Submit(context.Background(), Task{
		Kind: TaskFunc,
		RunFunc: func(context.Context) Result {
			close(started)
			<-block
			return Result{Kind: TaskFunc}
		},
	}); err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for worker task to start")
	}

	require.Eventually(t, func() bool {
		usage := obs.AntsUsage("store_append")
		return usage.running == 1 && usage.capacity == 1 && usage.waiting == 0
	}, time.Second, time.Millisecond)

	release.Do(func() { close(block) })
	select {
	case <-sink.ch:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for worker result")
	}
	require.Eventually(t, func() bool {
		usage := obs.AntsUsage("store_append")
		return usage.running == 0 && usage.capacity == 1 && usage.waiting == 0
	}, time.Second, time.Millisecond)
}

func TestPoolSetQueueObserverConcurrentWithExecution(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 64)}
	pool, err := NewPool(PoolConfig{Name: "race", Workers: 2, QueueSize: 64}, Deps{}, sink)
	require.NoError(t, err)
	defer pool.Close()

	stopObservers := make(chan struct{})
	observerDone := make(chan struct{})
	stopObserverLoop := sync.Once{}
	cleanupObserverLoop := func() {
		stopObserverLoop.Do(func() {
			close(stopObservers)
			select {
			case <-observerDone:
			case <-time.After(time.Second):
				t.Fatal("observer setter did not stop")
			}
		})
	}
	t.Cleanup(cleanupObserverLoop)

	go func() {
		defer close(observerDone)
		for {
			select {
			case <-stopObservers:
				return
			default:
				pool.SetQueueObserver(&recordingPoolPressureObserver{})
			}
		}
	}()

	for i := 0; i < 32; i++ {
		fence := ch.Fence{ChannelKey: ch.ChannelKey("1:race"), OpID: ch.OpID(i + 1)}
		require.NoError(t, pool.Submit(context.Background(), Task{
			Kind:  TaskFunc,
			Fence: fence,
			RunFunc: func(context.Context) Result {
				time.Sleep(100 * time.Microsecond)
				return Result{Kind: TaskFunc, Fence: fence}
			},
		}))
	}
	require.Eventually(t, func() bool { return sink.Len() == 32 }, time.Second, time.Millisecond)
	cleanupObserverLoop()
}

func TestPoolReportsFullClosedAndCanceledAdmission(t *testing.T) {
	obs := &recordingPoolPressureObserver{}
	block := make(chan struct{})
	sink := &captureSink{ch: make(chan Result, 3)}
	pool, err := NewPool(PoolConfig{Name: "rpc", Workers: 1, QueueSize: 1}, Deps{}, sink)
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	pool.SetQueueObserver(obs)
	defer pool.Close()
	var releaseBlockOnce sync.Once
	releaseBlock := func() { releaseBlockOnce.Do(func() { close(block) }) }
	defer releaseBlock()

	started := make(chan struct{})
	mustSubmit := func(onRun func()) {
		if err := pool.Submit(context.Background(), Task{
			Kind: TaskFunc,
			RunFunc: func(context.Context) Result {
				if onRun != nil {
					onRun()
				}
				<-block
				return Result{Kind: TaskFunc}
			},
		}); err != nil {
			t.Fatalf("Submit() error = %v", err)
		}
	}
	mustSubmit(func() { close(started) })
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for worker to start")
	}
	mustSubmit(nil)
	if err := pool.Submit(context.Background(), Task{Kind: TaskFunc, RunFunc: func(context.Context) Result { return Result{} }}); !errors.Is(err, ch.ErrBackpressured) {
		t.Fatalf("Submit() error = %v, want %v", err, ch.ErrBackpressured)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = pool.Submit(ctx, Task{Kind: TaskFunc, RunFunc: func(context.Context) Result { return Result{} }})
	releaseBlock()
	_ = pool.Close()
	_ = pool.Submit(context.Background(), Task{Kind: TaskFunc, RunFunc: func(context.Context) Result { return Result{} }})

	if got := obs.admissions["rpc:full"]; got != 1 {
		t.Fatalf("full admissions = %d, want 1", got)
	}
	if got := obs.admissions["rpc:canceled"]; got != 1 {
		t.Fatalf("canceled admissions = %d, want 1", got)
	}
	if got := obs.admissions["rpc:closed"]; got != 1 {
		t.Fatalf("closed admissions = %d, want 1", got)
	}
	for _, result := range []string{"full", "canceled", "closed"} {
		if got := obs.typedAdmissions["rpc:func:"+result]; got != 1 {
			t.Fatalf("typed %s admissions = %d, want 1", result, got)
		}
	}
}

func TestPoolSubmitRejectsCanceledContextWithQueueCapacity(t *testing.T) {
	obs := &recordingPoolPressureObserver{}
	block := make(chan struct{})
	sink := &captureSink{}
	pool, err := NewPool(PoolConfig{Name: "rpc", Workers: 1, QueueSize: 64}, Deps{}, sink)
	if err != nil {
		t.Fatalf("NewPool() error = %v", err)
	}
	defer func() {
		close(block)
		_ = pool.Close()
	}()
	pool.SetQueueObserver(obs)

	started := make(chan struct{})
	if err := pool.Submit(context.Background(), Task{
		Kind: TaskFunc,
		RunFunc: func(context.Context) Result {
			close(started)
			<-block
			return Result{Kind: TaskFunc}
		},
	}); err != nil {
		t.Fatalf("Submit() error = %v", err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for worker to start")
	}

	const attempts = 64
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < attempts; i++ {
		err := pool.Submit(ctx, Task{Kind: TaskFunc, RunFunc: func(context.Context) Result { return Result{} }})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Submit() error = %v, want %v at attempt %d", err, context.Canceled, i)
		}
	}
	if got := pool.QueueDepth(); got != 0 {
		t.Fatalf("queue depth = %d, want 0", got)
	}
	if got := obs.admissions["rpc:ok"]; got != 1 {
		t.Fatalf("ok admissions = %d, want 1", got)
	}
	if got := obs.admissions["rpc:canceled"]; got != attempts {
		t.Fatalf("canceled admissions = %d, want %d", got, attempts)
	}
}

func TestPoolReportsQueueCapacity(t *testing.T) {
	pool, err := NewPool(
		PoolConfig{Name: "capacity", Workers: 1, QueueSize: 7},
		Deps{Stores: store.NewMemoryFactory()},
		&captureSink{ch: make(chan Result, 1)},
	)
	require.NoError(t, err)
	defer pool.Close()

	require.Equal(t, 7, pool.QueueCapacity())
}

func TestPoolReportsAdmissionResultLabels(t *testing.T) {
	if got := workerAdmissionResult(nil); got != "ok" {
		t.Fatalf("nil result = %q, want ok", got)
	}
	if got := workerAdmissionResult(context.Canceled); got != "canceled" {
		t.Fatalf("canceled result = %q, want canceled", got)
	}
	if got := workerAdmissionResult(context.DeadlineExceeded); got != "timeout" {
		t.Fatalf("deadline result = %q, want timeout", got)
	}
	if got := workerAdmissionResult(errors.New("custom")); got != "other" {
		t.Fatalf("unknown result = %q, want other", got)
	}
}

func TestPoolCloseCompletesQueuedTaskAndCancelsRunningContext(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	pool, err := NewPool(PoolConfig{Name: "test", Workers: 1, QueueSize: 1}, Deps{}, sink)
	require.NoError(t, err)

	started := make(chan struct{})
	runningErr := make(chan error, 1)
	closeDone := make(chan error, 1)
	runningFence := ch.Fence{ChannelKey: ch.ChannelKey("1:a"), Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 1}
	queuedFence := ch.Fence{ChannelKey: ch.ChannelKey("1:b"), Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 2}
	require.NoError(t, pool.Submit(context.Background(), Task{Kind: TaskFunc, Fence: runningFence, RunFunc: func(ctx context.Context) Result {
		close(started)
		<-ctx.Done()
		runningErr <- ctx.Err()
		return Result{Fence: runningFence, Err: ctx.Err()}
	}}))
	require.Eventually(t, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	}, time.Second, time.Millisecond)
	require.NoError(t, pool.Submit(context.Background(), Task{Kind: TaskFunc, Fence: queuedFence, RunFunc: func(context.Context) Result {
		return Result{Fence: queuedFence, Err: errors.New("queued task ran")}
	}}))

	go func() {
		closeDone <- pool.Close()
	}()

	select {
	case err := <-runningErr:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("running task did not observe context cancellation")
	}
	select {
	case err := <-closeDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("pool Close did not return after running task cancellation")
	}
	results := sink.Results()
	require.True(t, resultContainsOpID(results, queuedFence.OpID), "missing queued result in %#v", results)
	require.ErrorIs(t, resultByOpID(t, results, queuedFence.OpID).Err, ch.ErrClosed)
	require.True(t, resultContainsOpID(results, runningFence.OpID), "missing running result in %#v", results)
	require.ErrorIs(t, resultByOpID(t, results, runningFence.OpID).Err, context.Canceled)
}

func TestWorkerPoolCloseFinalizesQueuedStoreCloseExactlyOnce(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	pool, err := NewPool(PoolConfig{Name: "store_read", Workers: 1, QueueSize: 2}, Deps{}, sink)
	require.NoError(t, err)

	runningStarted := make(chan struct{})
	releaseRunning := make(chan struct{})
	var releaseOnce sync.Once
	closeDone := make(chan error, 1)
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseRunning) })
		select {
		case <-closeDone:
		default:
			_ = pool.Close()
		}
	})

	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskFunc,
		Fence: ch.Fence{ChannelKey: "running:1", OpID: 1},
		RunFunc: func(context.Context) Result {
			close(runningStarted)
			<-releaseRunning
			return Result{Kind: TaskFunc}
		},
	}))
	require.Eventually(t, func() bool {
		select {
		case <-runningStarted:
			return true
		default:
			return false
		}
	}, time.Second, time.Millisecond)

	handle := &blockingStoreCloseHandle{
		ChannelStore: &trackingStoreHandle{},
		started:      make(chan struct{}, 1),
		release:      make(chan struct{}),
	}
	var releaseCloseOnce sync.Once
	t.Cleanup(func() { releaseCloseOnce.Do(func() { close(handle.release) }) })
	closeTask := Task{
		Kind:       TaskStoreClose,
		Fence:      ch.Fence{ChannelKey: "queued-close:1", OpID: 2},
		StoreClose: &StoreCloseTask{Store: handle},
	}
	require.NoError(t, pool.Submit(context.Background(), closeTask))
	go func() { closeDone <- pool.Close() }()
	require.Eventually(t, func() bool { return pool.runtime.Closed() }, time.Second, time.Millisecond)
	select {
	case <-handle.started:
	case <-time.After(time.Second):
		t.Fatal("queued StoreClose cancellation did not enter the finalizer")
	}
	runDone := make(chan Result, 1)
	go func() { runDone <- closeTask.Run(context.Background(), Deps{}) }()

	require.Equal(t, int32(1), handle.closeCalls.Load())
	releaseCloseOnce.Do(func() { close(handle.release) })
	result := <-runDone
	require.NoError(t, result.Err)
	result = closeTask.Run(context.Background(), Deps{})
	require.NoError(t, result.Err)
	require.Equal(t, int32(1), handle.closeCalls.Load())

	releaseOnce.Do(func() { close(releaseRunning) })
	select {
	case err := <-closeDone:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("Pool.Close() did not wait for the running worker")
	}
	queuedResult := resultByOpID(t, sink.Results(), closeTask.Fence.OpID)
	require.ErrorIs(t, queuedResult.Err, ch.ErrClosed)
	require.Equal(t, int32(1), handle.closeCalls.Load())
}

func TestPoolCloseCompletesQueuedTaskAsClosed(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	pool, err := NewPool(PoolConfig{Name: "test", Workers: 1, QueueSize: 2}, Deps{}, sink)
	require.NoError(t, err)

	block := make(chan struct{})
	release := sync.Once{}
	closed := make(chan error, 1)
	closeStarted := make(chan struct{})
	waitClose := sync.Once{}
	var closeErr error
	waitForClose := func() error {
		release.Do(func() { close(block) })
		waitClose.Do(func() {
			select {
			case <-closeStarted:
				select {
				case closeErr = <-closed:
				case <-time.After(time.Second):
					closeErr = errors.New("pool Close did not return")
				}
			default:
				closeErr = pool.Close()
			}
		})
		return closeErr
	}
	t.Cleanup(func() { require.NoError(t, waitForClose()) })

	blockingStarted := make(chan struct{})
	blockingFence := ch.Fence{ChannelKey: ch.ChannelKey("1:a"), Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 1}
	queuedFence := ch.Fence{ChannelKey: ch.ChannelKey("1:b"), Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 2}

	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskFunc,
		Fence: blockingFence,
		RunFunc: func(context.Context) Result {
			close(blockingStarted)
			<-block
			return Result{Kind: TaskFunc, Fence: blockingFence}
		},
	}))
	require.Eventually(t, func() bool {
		select {
		case <-blockingStarted:
			return true
		default:
			return false
		}
	}, time.Second, time.Millisecond)

	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskFunc,
		Fence: queuedFence,
		RunFunc: func(context.Context) Result {
			return Result{Kind: TaskFunc, Fence: queuedFence, Err: errors.New("queued task ran")}
		},
	}))

	go func() {
		close(closeStarted)
		closed <- pool.Close()
	}()

	deadline := time.After(100 * time.Millisecond)
queuedResult:
	for {
		if resultContainsOpID(sink.Results(), queuedFence.OpID) {
			require.ErrorIs(t, resultByOpID(t, sink.Results(), queuedFence.OpID).Err, ch.ErrClosed)
			break queuedResult
		}
		select {
		case result := <-sink.ch:
			if result.Fence.OpID == queuedFence.OpID {
				require.ErrorIs(t, result.Err, ch.ErrClosed)
				break queuedResult
			}
		case <-deadline:
			t.Fatal("queued task was not completed while running task was blocked")
		}
	}

	require.NoError(t, waitForClose())
}

func TestPoolCompletesAcceptedTaskAfterExecutorSaturation(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	pool, err := NewPool(PoolConfig{Name: "test", Workers: 1, QueueSize: 4}, Deps{}, sink)
	require.NoError(t, err)
	defer pool.Close()

	block := make(chan struct{})
	started := make(chan struct{})
	release := sync.Once{}
	defer release.Do(func() { close(block) })

	firstFence := ch.Fence{ChannelKey: ch.ChannelKey("1:a"), Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 1}
	secondFence := ch.Fence{ChannelKey: ch.ChannelKey("1:b"), Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 2}
	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskFunc,
		Fence: firstFence,
		RunFunc: func(context.Context) Result {
			close(started)
			<-block
			return Result{Kind: TaskFunc, Fence: firstFence}
		},
	}))
	require.Eventually(t, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	}, time.Second, time.Millisecond)

	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskFunc,
		Fence: secondFence,
		RunFunc: func(context.Context) Result {
			return Result{Kind: TaskFunc, Fence: secondFence}
		},
	}))

	require.Never(t, func() bool {
		return sink.Len() > 0 && resultContainsOpID(sink.Results(), 2)
	}, 20*time.Millisecond, time.Millisecond)

	release.Do(func() { close(block) })
	require.Eventually(t, func() bool { return sink.Len() == 2 }, time.Second, time.Millisecond)
	require.ElementsMatch(t, []ch.OpID{1, 2}, resultOpIDs(sink.Results()))
}

func TestPoolBatchesRPCPullTasksByNode(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	tr := &batchWorkerTransport{}
	obs := &recordingPoolPressureObserver{}
	pool, err := NewPool(PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8}, Deps{Transport: tr}, sink)
	require.NoError(t, err)
	defer pool.Close()
	pool.SetQueueObserver(obs)

	first := Task{
		Kind:    TaskRPCPull,
		Fence:   ch.Fence{ChannelKey: "1:a", OpID: 1},
		RPCPull: &RPCPullTask{Node: 2, Request: transport.PullRequest{ChannelKey: "1:a", NextOffset: 1}},
	}
	second := Task{
		Kind:    TaskRPCPull,
		Fence:   ch.Fence{ChannelKey: "1:b", OpID: 2},
		RPCPull: &RPCPullTask{Node: 2, Request: transport.PullRequest{ChannelKey: "1:b", NextOffset: 3}},
	}
	require.NoError(t, pool.Submit(context.Background(), first))
	require.NoError(t, pool.Submit(context.Background(), second))

	require.Eventually(t, func() bool { return sink.Len() == 2 }, time.Second, time.Millisecond)
	require.Equal(t, 1, tr.PullBatchCalls())
	require.Equal(t, 0, tr.PullCalls())
	require.Equal(t, 1, obs.batchCalls["rpc:rpc_pull:ok"])
	require.Equal(t, 2, obs.batchItems["rpc:rpc_pull:ok"])
	require.ElementsMatch(t, []ch.OpID{1, 2}, resultOpIDs(sink.Results()))
}

func TestRPCPullBatchReducesCallsWithoutMoreWorkers(t *testing.T) {
	const (
		workers   = 1
		taskCount = 801
	)

	batchFourCalls := runQueuedRPCPullCallCountScenario(t, workers, 4, taskCount)
	batchEightCalls := runQueuedRPCPullCallCountScenario(t, workers, 8, taskCount)

	require.Equal(t, 1+(taskCount-1)/4, batchFourCalls)
	require.Equal(t, 1+(taskCount-1)/8, batchEightCalls)
	require.LessOrEqual(t, batchEightCalls, batchFourCalls*3/5)
}

func BenchmarkRPCPullBatchCloudMediumEnvelope(b *testing.B) {
	const (
		taskCount   = 4000
		serviceTime = 5 * time.Millisecond
	)
	for _, workers := range []int{50, 80, 96} {
		for _, batchMaxItems := range []int{4, 8} {
			b.Run(fmt.Sprintf("workers_%d/batch_%d", workers, batchMaxItems), func(b *testing.B) {
				b.ReportAllocs()
				totalCalls := 0
				observer := &rpcCapacityObserver{}
				b.ResetTimer()
				for iteration := 0; iteration < b.N; iteration++ {
					sink := &captureSink{}
					tr := &batchWorkerTransport{pullBatchDelay: serviceTime}
					pool, err := NewPool(PoolConfig{
						Name:             "rpc",
						Workers:          workers,
						QueueSize:        taskCount,
						RPCBatchMaxItems: batchMaxItems,
						BatchMaxWait:     time.Millisecond,
					}, Deps{Transport: tr}, sink)
					if err != nil {
						b.Fatal(err)
					}
					pool.SetQueueObserver(observer)
					for i := 0; i < taskCount; i++ {
						channelKey := ch.ChannelKey(fmt.Sprintf("1:benchmark-%d", i))
						if err := pool.Submit(context.Background(), Task{
							Kind:  TaskRPCPull,
							Fence: ch.Fence{ChannelKey: channelKey, OpID: ch.OpID(i + 1)},
							RPCPull: &RPCPullTask{
								Node:    2,
								Request: transport.PullRequest{ChannelKey: channelKey, NextOffset: 1},
							},
						}); err != nil {
							b.Fatal(err)
						}
					}
					deadline := time.Now().Add(3 * time.Second)
					for sink.Len() != taskCount && time.Now().Before(deadline) {
						time.Sleep(100 * time.Microsecond)
					}
					if sink.Len() != taskCount {
						b.Fatalf("completed %d/%d RPC Pull tasks", sink.Len(), taskCount)
					}
					totalCalls += tr.PullBatchCalls()
					if err := pool.Close(); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(taskCount*b.N)/b.Elapsed().Seconds(), "items/s")
				b.ReportMetric(float64(totalCalls)/float64(b.N), "rpc-calls/op")
				b.ReportMetric(float64(observer.WaitP99())/float64(time.Microsecond), "queue-wait-p99-us")
			})
		}
	}
}

func runQueuedRPCPullCallCountScenario(t *testing.T, workers int, batchMaxItems int, taskCount int) int {
	t.Helper()
	sink := &captureSink{}
	tr := newGatedBatchWorkerTransport()
	pool, err := NewPool(PoolConfig{
		Name:             "rpc",
		Workers:          workers,
		QueueSize:        taskCount,
		RPCBatchMaxItems: batchMaxItems,
		BatchMaxWait:     time.Millisecond,
	}, Deps{Transport: tr}, sink)
	require.NoError(t, err)
	defer pool.Close()
	var releaseOnce sync.Once
	releaseTransport := func() { releaseOnce.Do(func() { close(tr.release) }) }
	defer releaseTransport()

	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskRPCPull,
		Fence: ch.Fence{ChannelKey: "1:throughput-0", OpID: 1},
		RPCPull: &RPCPullTask{
			Node:    2,
			Request: transport.PullRequest{ChannelKey: "1:throughput-0", NextOffset: 1},
		},
	}))
	select {
	case <-tr.started:
	case <-time.After(time.Second):
		t.Fatal("first RPC task did not start")
	}

	for i := 1; i < taskCount; i++ {
		channelKey := ch.ChannelKey(fmt.Sprintf("1:throughput-%d", i))
		require.NoError(t, pool.Submit(context.Background(), Task{
			Kind:  TaskRPCPull,
			Fence: ch.Fence{ChannelKey: channelKey, OpID: ch.OpID(i + 1)},
			RPCPull: &RPCPullTask{
				Node:    2,
				Request: transport.PullRequest{ChannelKey: channelKey, NextOffset: 1},
			},
		}))
	}
	releaseTransport()
	require.Eventually(t, func() bool { return sink.Len() == taskCount }, 3*time.Second, time.Millisecond)
	require.Equal(t, batchMaxItems, tr.PullBatchMaxItems())
	return tr.PullCalls() + tr.PullBatchCalls()
}

func TestPoolRPCPullTimeoutStartsWhenWorkerExecutes(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	tr := &batchWorkerTransport{}
	pool, err := NewPool(PoolConfig{Name: "rpc", Workers: 1, QueueSize: 4}, Deps{Transport: tr}, sink)
	require.NoError(t, err)
	defer pool.Close()

	block := make(chan struct{})
	var releaseBlockOnce sync.Once
	releaseBlock := func() { releaseBlockOnce.Do(func() { close(block) }) }
	defer releaseBlock()
	started := make(chan struct{})
	blockFence := ch.Fence{ChannelKey: "1:block", OpID: 1}
	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskFunc,
		Fence: blockFence,
		RunFunc: func(context.Context) Result {
			close(started)
			<-block
			return Result{Kind: TaskFunc, Fence: blockFence}
		},
	}))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for blocking task to start")
	}

	pullFence := ch.Fence{ChannelKey: "1:a", OpID: 2}
	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskRPCPull,
		Fence: pullFence,
		RPCPull: &RPCPullTask{
			Node:    2,
			Request: transport.PullRequest{ChannelKey: "1:a", NextOffset: 1},
			Timeout: time.Millisecond,
		},
	}))
	time.Sleep(5 * time.Millisecond)
	releaseBlock()

	require.Eventually(t, func() bool { return sink.Len() == 2 }, time.Second, time.Millisecond)
	result := resultByOpID(t, sink.Results(), 2)
	require.NoError(t, result.Err)
	require.Equal(t, 1, tr.PullCalls())
}

func TestPoolRPCPullBatchTimeoutStartsWhenWorkerExecutes(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 3)}
	tr := &batchWorkerTransport{}
	pool, err := NewPool(PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8}, Deps{Transport: tr}, sink)
	require.NoError(t, err)
	defer pool.Close()

	block := make(chan struct{})
	var releaseBlockOnce sync.Once
	releaseBlock := func() { releaseBlockOnce.Do(func() { close(block) }) }
	defer releaseBlock()
	started := make(chan struct{})
	blockFence := ch.Fence{ChannelKey: "1:block", OpID: 1}
	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskFunc,
		Fence: blockFence,
		RunFunc: func(context.Context) Result {
			close(started)
			<-block
			return Result{Kind: TaskFunc, Fence: blockFence}
		},
	}))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for blocking task to start")
	}

	first := Task{
		Kind:  TaskRPCPull,
		Fence: ch.Fence{ChannelKey: "1:a", OpID: 2},
		RPCPull: &RPCPullTask{
			Node:    2,
			Request: transport.PullRequest{ChannelKey: "1:a", NextOffset: 1},
			Timeout: time.Millisecond,
		},
	}
	second := Task{
		Kind:  TaskRPCPull,
		Fence: ch.Fence{ChannelKey: "1:b", OpID: 3},
		RPCPull: &RPCPullTask{
			Node:    2,
			Request: transport.PullRequest{ChannelKey: "1:b", NextOffset: 3},
			Timeout: time.Millisecond,
		},
	}
	require.NoError(t, pool.Submit(context.Background(), first))
	require.NoError(t, pool.Submit(context.Background(), second))
	time.Sleep(5 * time.Millisecond)
	releaseBlock()

	require.Eventually(t, func() bool { return sink.Len() == 3 }, time.Second, time.Millisecond)
	firstResult := resultByOpID(t, sink.Results(), 2)
	secondResult := resultByOpID(t, sink.Results(), 3)
	require.NoError(t, firstResult.Err)
	require.NoError(t, secondResult.Err)
	require.Equal(t, 1, tr.PullBatchCalls())
	require.Equal(t, 0, tr.PullCalls())
}

func TestPoolRPCPullTimeoutAppliesDuringTransportCall(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 1)}
	tr := newBlockingPullTransport(2)
	pool, err := NewPool(PoolConfig{Name: "rpc", Workers: 1, QueueSize: 2}, Deps{Transport: tr}, sink)
	require.NoError(t, err)
	defer pool.Close()

	require.NoError(t, pool.Submit(context.Background(), Task{
		Kind:  TaskRPCPull,
		Fence: ch.Fence{ChannelKey: "1:a", OpID: 1},
		RPCPull: &RPCPullTask{
			Node:    2,
			Request: transport.PullRequest{ChannelKey: "1:a", NextOffset: 1},
			Timeout: time.Millisecond,
		},
	}))
	select {
	case <-tr.Started():
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for blocking pull to start")
	}

	require.Eventually(t, func() bool { return sink.Len() == 1 }, time.Second, time.Millisecond)
	result := resultByOpID(t, sink.Results(), 1)
	require.ErrorIs(t, result.Err, context.DeadlineExceeded)
}

func TestPoolRunsCollectedRPCSubgroupsSerially(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	tr := newBlockingPullTransport(1)
	pool := &Pool{
		cfg:  PoolConfig{Name: "rpc", Workers: 2, QueueSize: 2},
		deps: Deps{Transport: tr},
		sink: sink,
		obs:  noopQueueObserver{},
	}
	defer func() {
		tr.Release()
	}()

	first := queuedTask{enqueuedAt: time.Now(), task: Task{
		Kind:    TaskRPCPull,
		Fence:   ch.Fence{ChannelKey: "1:a", OpID: 1},
		RPCPull: &RPCPullTask{Node: 1, Request: transport.PullRequest{ChannelKey: "1:a", NextOffset: 1}},
	}}
	second := queuedTask{enqueuedAt: time.Now(), task: Task{
		Kind:    TaskRPCPull,
		Fence:   ch.Fence{ChannelKey: "1:b", OpID: 2},
		RPCPull: &RPCPullTask{Node: 2, Request: transport.PullRequest{ChannelKey: "1:b", NextOffset: 2}},
	}}

	done := make(chan error, 1)
	go func() {
		done <- pool.runQueuedBatch(context.Background(), []queuedTask{first, second})
	}()

	select {
	case <-tr.Started():
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for first RPC subgroup to start")
	}
	select {
	case result := <-sink.ch:
		t.Fatalf("second RPC subgroup ran before first completed: %+v", result)
	case <-time.After(20 * time.Millisecond):
	}

	tr.Release()
	require.NoError(t, <-done)
	require.Eventually(t, func() bool { return sink.Len() == 2 }, time.Second, time.Millisecond)
	require.Equal(t, []ch.OpID{1, 2}, resultOpIDs(sink.Results()))
}

func TestPoolRotatesRPCSubgroupPriorityUnderTargetSkew(t *testing.T) {
	pool := &Pool{
		cfg:  PoolConfig{Name: "rpc"},
		deps: Deps{Transport: &batchWorkerTransport{}},
	}
	// Ten logical Slots with three replicas and leaders distributed 3/4/3.
	// Node 1 follows the four Slots led by node 2 and the three led by node 3.
	slotLeaders := []ch.NodeID{1, 2, 3, 1, 2, 3, 1, 2, 3, 2}
	items := make([]queuedTask, 0, 7)
	for slot, leader := range slotLeaders {
		if leader == 1 {
			continue
		}
		items = append(items, queuedRPCPullTask(leader, ch.OpID(slot+1)))
	}

	first := pool.taskGroups(items)
	second := pool.taskGroups(items)

	require.Len(t, first, 2)
	require.Len(t, second, 2)
	require.Equal(t, ch.NodeID(2), first[0][0].task.RPCPull.Node)
	require.Equal(t, ch.NodeID(3), second[0][0].task.RPCPull.Node)
	require.Len(t, first[0], 4)
	require.Len(t, first[1], 3)
	require.Len(t, second[0], 3)
	require.Len(t, second[1], 4)
}

func TestPoolBatchesRPCPullHintTasksByNode(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	tr := &batchWorkerTransport{}
	obs := &recordingPoolPressureObserver{}
	pool, err := NewPool(PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8}, Deps{Transport: tr}, sink)
	require.NoError(t, err)
	defer pool.Close()
	pool.SetQueueObserver(obs)

	first := Task{
		Kind:        TaskRPCPullHint,
		Fence:       ch.Fence{ChannelKey: "1:a", OpID: 1},
		RPCPullHint: &RPCPullHintTask{Node: 2, Request: transport.PullHintRequest{ChannelKey: "1:a", LeaderLEO: 1}},
	}
	second := Task{
		Kind:        TaskRPCPullHint,
		Fence:       ch.Fence{ChannelKey: "1:b", OpID: 2},
		RPCPullHint: &RPCPullHintTask{Node: 2, Request: transport.PullHintRequest{ChannelKey: "1:b", LeaderLEO: 2}},
	}
	require.NoError(t, pool.Submit(context.Background(), first))
	require.NoError(t, pool.Submit(context.Background(), second))

	require.Eventually(t, func() bool { return sink.Len() == 2 }, time.Second, time.Millisecond)
	require.Equal(t, 1, tr.PullHintBatchCalls())
	require.Equal(t, 0, tr.PullHintCalls())
	require.Equal(t, 1, obs.batchCalls["rpc:rpc_pull_hint:ok"])
	require.Equal(t, 2, obs.batchItems["rpc:rpc_pull_hint:ok"])
	require.ElementsMatch(t, []ch.OpID{1, 2}, resultOpIDs(sink.Results()))
}

func TestPoolUsesFirstRPCTaskBatchLimit(t *testing.T) {
	pool := &Pool{
		cfg:  PoolConfig{Name: "rpc", RPCBatchMaxItems: 12},
		deps: Deps{Transport: &batchWorkerTransport{}},
	}

	pullLed := pool.batchPolicy(queuedTask{task: Task{
		Kind:    TaskRPCPull,
		RPCPull: &RPCPullTask{Node: 2},
	}})
	pullHintLed := pool.batchPolicy(queuedTask{task: Task{
		Kind:        TaskRPCPullHint,
		RPCPullHint: &RPCPullHintTask{Node: 2},
	}})

	require.Equal(t, 12, pullLed.MaxItems)
	require.Equal(t, 12, pullHintLed.MaxItems)
	require.Equal(t, rpcBatchMaxWait, pullLed.MaxWait)
	require.Equal(t, rpcBatchMaxWait, pullHintLed.MaxWait)
}

func TestPoolUsesQPSValidatedDefaultRPCBatchLimit(t *testing.T) {
	pool := &Pool{cfg: PoolConfig{Name: "rpc"}}

	require.Equal(t, 8, pool.rpcBatchMaxItems())
}

func TestPoolBatchesStoreApplyTasksWhenFactorySupportsBatch(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	stores := &batchApplyStoreFactory{}
	obs := &recordingPoolPressureObserver{}
	pool, err := NewPool(PoolConfig{Name: "store-apply", Workers: 1, QueueSize: 8}, Deps{Stores: stores}, sink)
	require.NoError(t, err)
	defer pool.Close()
	pool.SetQueueObserver(obs)

	first := Task{
		Kind:       TaskStoreApply,
		Fence:      ch.Fence{ChannelKey: "1:a", OpID: 1},
		StoreApply: &StoreApplyTask{ChannelID: ch.ChannelID{ID: "a", Type: 1}, Records: []ch.Record{{ID: 1, Index: 1, Payload: []byte("a")}}, LeaderHW: 1},
	}
	second := Task{
		Kind:       TaskStoreApply,
		Fence:      ch.Fence{ChannelKey: "1:b", OpID: 2},
		StoreApply: &StoreApplyTask{ChannelID: ch.ChannelID{ID: "b", Type: 1}, Records: []ch.Record{{ID: 2, Index: 3, Payload: []byte("b")}}, LeaderHW: 3},
	}
	require.NoError(t, pool.Submit(context.Background(), first))
	require.NoError(t, pool.Submit(context.Background(), second))

	require.Eventually(t, func() bool { return sink.Len() == 2 }, time.Second, time.Millisecond)
	require.Equal(t, 1, stores.BatchCalls())
	require.Equal(t, 0, stores.SingleApplyCalls())
	require.Equal(t, 1, obs.batchCalls["store-apply:store_apply:ok"])
	require.Equal(t, 2, obs.batchItems["store-apply:store_apply:ok"])
	require.ElementsMatch(t, []ch.OpID{1, 2}, resultOpIDs(sink.Results()))
	require.ElementsMatch(t, []uint64{1, 3}, resultStoreApplyLEOs(sink.Results()))
	require.ElementsMatch(t, []uint64{1, 3}, resultStoreApplyCheckpointHWs(sink.Results()))
}

func TestPoolBatchesStoreCheckpointTasksWhenFactorySupportsBatch(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	stores := &batchApplyStoreFactory{}
	obs := &recordingPoolPressureObserver{}
	pool, err := NewPool(PoolConfig{Name: "store-checkpoint", Workers: 1, QueueSize: 8}, Deps{Stores: stores}, sink)
	require.NoError(t, err)
	defer pool.Close()
	pool.SetQueueObserver(obs)

	for i, id := range []string{"a", "b"} {
		require.NoError(t, pool.Submit(context.Background(), Task{
			Kind:            TaskStoreCheckpoint,
			Fence:           ch.Fence{ChannelKey: ch.ChannelKey("1:" + id), OpID: ch.OpID(i + 1)},
			StoreCheckpoint: &StoreCheckpointTask{ChannelID: ch.ChannelID{ID: id, Type: 1}, Checkpoint: ch.Checkpoint{HW: uint64(i + 1)}},
		}))
	}

	require.Eventually(t, func() bool { return sink.Len() == 2 }, time.Second, time.Millisecond)
	require.Equal(t, 1, stores.CheckpointBatchCalls())
	require.Equal(t, 0, stores.SingleCheckpointCalls())
	require.Equal(t, 1, obs.batchCalls["store-checkpoint:store_checkpoint:ok"])
	require.Equal(t, 2, obs.batchItems["store-checkpoint:store_checkpoint:ok"])
	require.ElementsMatch(t, []ch.OpID{1, 2}, resultOpIDs(sink.Results()))
}

func TestPoolBatchesStoreAppendTasksWhenFactorySupportsBatch(t *testing.T) {
	sink := &captureSink{ch: make(chan Result, 2)}
	stores := &batchAppendStoreFactory{}
	obs := &recordingPoolPressureObserver{}
	pool, err := NewPool(PoolConfig{Name: "store-append", Workers: 1, QueueSize: 8}, Deps{Stores: stores}, sink)
	require.NoError(t, err)
	defer pool.Close()
	pool.SetQueueObserver(obs)

	first := Task{
		Kind:        TaskStoreAppend,
		Fence:       ch.Fence{ChannelKey: "1:a", OpID: 1},
		StoreAppend: &StoreAppendTask{ChannelID: ch.ChannelID{ID: "a", Type: 1}, Records: []ch.Record{{ID: 1, Payload: []byte("a")}}},
	}
	second := Task{
		Kind:        TaskStoreAppend,
		Fence:       ch.Fence{ChannelKey: "1:b", OpID: 2},
		StoreAppend: &StoreAppendTask{ChannelID: ch.ChannelID{ID: "b", Type: 1}, Records: []ch.Record{{ID: 2, Payload: []byte("b")}}},
	}
	require.NoError(t, pool.Submit(context.Background(), first))
	require.NoError(t, pool.Submit(context.Background(), second))

	require.Eventually(t, func() bool { return sink.Len() == 2 }, time.Second, time.Millisecond)
	require.Equal(t, 1, stores.BatchCalls())
	require.Equal(t, 0, stores.SingleAppendCalls())
	require.Equal(t, 1, obs.batchCalls["store-append:store_append:ok"])
	require.Equal(t, 2, obs.batchItems["store-append:store_append:ok"])
	require.ElementsMatch(t, []ch.OpID{1, 2}, resultOpIDs(sink.Results()))
	require.ElementsMatch(t, []uint64{1, 1}, resultStoreAppendBaseOffsets(sink.Results()))
	require.ElementsMatch(t, []uint64{1, 1}, resultStoreAppendLastOffsets(sink.Results()))
}

func TestPoolClassifiesRecoveredStoreAppendPanicAsOutcomeUnknown(t *testing.T) {
	stores := &panicAfterCommitStoreFactory{}
	pool := &Pool{deps: Deps{Stores: stores}}
	task := Task{
		Kind:        TaskStoreAppend,
		Fence:       ch.Fence{ChannelKey: "1:panic", OpID: 1},
		StoreAppend: &StoreAppendTask{ChannelID: ch.ChannelID{ID: "panic", Type: 1}, Records: []ch.Record{{ID: 1, Payload: []byte("a")}}},
	}

	results, recovered := pool.runQueuedGroupSafely(context.Background(), []queuedTask{{task: task}})

	require.True(t, recovered)
	require.Len(t, results, 1)
	require.ErrorContains(t, results[0].Err, "channel worker panic")
	require.True(t, stores.committed)
	require.NotNil(t, results[0].StoreAppend)
	require.Equal(t, store.AppendOutcomeUnknown, results[0].StoreAppend.Outcome)
}

func TestPoolUsesConfiguredStoreAppendBatchMaxWait(t *testing.T) {
	pool := &Pool{
		cfg:  PoolConfig{Name: "store-append", BatchMaxWait: time.Hour},
		deps: Deps{Stores: &batchAppendStoreFactory{}},
	}

	opts := pool.batchPolicy(queuedStoreAppendTask("a", 1))

	require.Equal(t, storeAppendBatchMaxItems, opts.MaxItems)
	require.Equal(t, time.Hour, opts.MaxWait)
}

func TestPoolsRouteTasksByKindAndReportDepth(t *testing.T) {
	sink := &captureSink{}
	pools, err := NewPools(PoolsConfig{
		StoreAppend: PoolConfig{Name: "store-append", Workers: 1, QueueSize: 1},
		StoreRead:   PoolConfig{Name: "store-read", Workers: 1, QueueSize: 1},
		StoreApply:  PoolConfig{Name: "store-apply", Workers: 1, QueueSize: 1},
		RPC:         PoolConfig{Name: "rpc", Workers: 1, QueueSize: 1},
	}, Deps{}, sink)
	require.NoError(t, err)
	defer pools.Close()

	require.Equal(t, "store-append", pools.StoreAppend.Name())
	require.Equal(t, "store-read", pools.StoreRead.Name())
	require.Equal(t, "store-apply", pools.StoreApply.Name())
	require.Equal(t, "rpc", pools.RPC.Name())

	block := make(chan struct{})
	started := make(chan struct{})
	defer close(block)
	fence := ch.Fence{ChannelKey: ch.ChannelKey("1:a"), Generation: 1, Epoch: 1, LeaderEpoch: 1, OpID: 1}
	require.NoError(t, pools.StoreRead.Submit(context.Background(), Task{Kind: TaskFunc, Fence: fence, RunFunc: func(context.Context) Result {
		close(started)
		<-block
		return Result{Fence: fence}
	}}))
	require.Eventually(t, func() bool {
		select {
		case <-started:
			return true
		default:
			return false
		}
	}, time.Second, time.Millisecond)

	require.NoError(t, pools.Submit(context.Background(), Task{Kind: TaskStoreReadLog, Fence: fence}))
	require.Equal(t, 1, pools.QueueDepth(TaskStoreReadLog))
	require.Equal(t, 0, pools.QueueDepth(TaskStoreAppend))
	require.ErrorIs(t, pools.Submit(context.Background(), Task{Kind: TaskFunc, Fence: fence}), ch.ErrInvalidConfig)
}

func TestPoolsCheckpointDoesNotBlockFollowerApply(t *testing.T) {
	factory := newBlockingCheckpointStoreFactory()
	sink := &captureSink{ch: make(chan Result, 2)}
	pools, err := NewPools(PoolsConfig{
		StoreAppend:     PoolConfig{Name: "store-append", Workers: 1, QueueSize: 8},
		StoreRead:       PoolConfig{Name: "store-read", Workers: 1, QueueSize: 8},
		StoreApply:      PoolConfig{Name: "store-apply", Workers: 1, QueueSize: 8},
		StoreCheckpoint: PoolConfig{Name: "store-checkpoint", Workers: 1, QueueSize: 8},
		RPC:             PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8},
	}, Deps{Stores: factory}, sink)
	require.NoError(t, err)
	defer func() {
		factory.Release()
		require.NoError(t, pools.Close())
	}()

	checkpointFence := ch.Fence{ChannelKey: "1:checkpoint", OpID: 1}
	require.NoError(t, pools.Submit(context.Background(), Task{
		Kind:            TaskStoreCheckpoint,
		Fence:           checkpointFence,
		StoreCheckpoint: &StoreCheckpointTask{ChannelID: ch.ChannelID{ID: "checkpoint", Type: 1}, Checkpoint: ch.Checkpoint{HW: 1}},
	}))
	select {
	case <-factory.Started():
	case <-time.After(time.Second):
		t.Fatal("checkpoint task did not start")
	}

	applyFence := ch.Fence{ChannelKey: "1:apply", OpID: 2}
	require.NoError(t, pools.Submit(context.Background(), Task{
		Kind:       TaskStoreApply,
		Fence:      applyFence,
		StoreApply: &StoreApplyTask{ChannelID: ch.ChannelID{ID: "apply", Type: 1}, Records: []ch.Record{{Index: 1}}},
	}))
	select {
	case result := <-sink.ch:
		require.Equal(t, TaskStoreApply, result.Kind)
		require.NoError(t, result.Err)
	case <-time.After(time.Second):
		t.Fatal("follower apply was blocked behind checkpoint work")
	}
}

func TestPoolsLeaveMetaResolveOptionalWhenResolverMissing(t *testing.T) {
	pools, err := NewPools(metaResolveTestPoolsConfig(false), Deps{}, &captureSink{})
	require.NoError(t, err)
	defer func() { require.NoError(t, pools.Close()) }()
	require.Nil(t, pools.MetaResolve)

	pools.SetQueueObserver(&recordingPoolPressureObserver{})
	require.Zero(t, pools.QueueDepth(TaskMetaResolve))
	require.ErrorIs(t, pools.Submit(context.Background(), Task{
		Kind:        TaskMetaResolve,
		MetaResolve: &MetaResolveTask{ChannelID: ch.ChannelID{ID: "missing", Type: 1}},
	}), ch.ErrInvalidConfig)
}

func TestPoolsMetaResolveDoesNotBlockRPCPull(t *testing.T) {
	id := ch.ChannelID{ID: "isolated-meta-resolve", Type: 1}
	meta := ch.Meta{
		Key: ch.ChannelKeyForID(id), ID: id, Epoch: 1, LeaderEpoch: 1, Leader: 2,
		Replicas: []ch.NodeID{1, 2}, ISR: []ch.NodeID{1, 2}, MinISR: 2, Status: ch.StatusActive,
	}
	resolver := newBlockingMetaResolver(meta)
	network := transport.NewLocalNetwork()
	network.Register(2, &workerTransportServer{})
	sink := &captureSink{ch: make(chan Result, 2)}
	pools, err := NewPools(
		metaResolveTestPoolsConfig(true),
		Deps{MetaResolver: resolver, Transport: network.Client()},
		sink,
	)
	require.NoError(t, err)
	defer func() {
		resolver.Release()
		require.NoError(t, pools.Close())
	}()
	require.NotNil(t, pools.MetaResolve)
	require.Equal(t, "meta-resolve", pools.MetaResolve.Name())
	require.NotSame(t, pools.MetaResolve, pools.RPC)

	metaFence := ch.Fence{ChannelKey: meta.Key, OpID: 31}
	require.NoError(t, pools.Submit(context.Background(), Task{
		Kind:        TaskMetaResolve,
		Fence:       metaFence,
		MetaResolve: &MetaResolveTask{ChannelID: id},
	}))
	select {
	case <-resolver.Started():
	case <-time.After(time.Second):
		t.Fatal("metadata resolver did not start")
	}

	pullFence := ch.Fence{ChannelKey: "1:pull", OpID: 32}
	require.NoError(t, pools.Submit(context.Background(), Task{
		Kind:    TaskRPCPull,
		Fence:   pullFence,
		RPCPull: &RPCPullTask{Node: 2, Request: transport.PullRequest{ChannelKey: pullFence.ChannelKey, NextOffset: 1}},
	}))
	select {
	case result := <-sink.ch:
		require.Equal(t, pullFence, result.Fence)
		require.NoError(t, result.Err)
		require.NotNil(t, result.RPCPull)
	case <-time.After(time.Second):
		t.Fatal("RPC pull was blocked by metadata resolution")
	}

	resolver.Release()
	select {
	case result := <-sink.ch:
		require.Equal(t, metaFence, result.Fence)
		require.NoError(t, result.Err)
		require.NotNil(t, result.MetaResolve)
		require.Equal(t, meta, result.MetaResolve.Meta)
	case <-time.After(time.Second):
		t.Fatal("metadata resolution did not complete after release")
	}
}

func TestPoolsColdActivationDoesNotBlockHotMetaResolveOrRPCPull(t *testing.T) {
	id := ch.ChannelID{ID: "isolated-cold-activation", Type: 1}
	meta := ch.Meta{
		Key: ch.ChannelKeyForID(id), ID: id, Epoch: 1, LeaderEpoch: 1, Leader: 2,
		Replicas: []ch.NodeID{1, 2}, ISR: []ch.NodeID{1, 2}, MinISR: 2, Status: ch.StatusActive,
	}
	resolver := newBlockingMetaResolver(meta)
	resolver.Release()
	network := transport.NewLocalNetwork()
	network.Register(2, &workerTransportServer{})
	sink := &captureSink{ch: make(chan Result, 2)}
	cfg := metaResolveTestPoolsConfig(true)
	cfg.ColdActivation = PoolConfig{Name: "cold-activation", Workers: 1, QueueSize: 8}
	pools, err := NewPools(cfg, Deps{MetaResolver: resolver, Transport: network.Client()}, sink)
	require.NoError(t, err)
	defer func() { require.NoError(t, pools.Close()) }()
	require.NotNil(t, pools.ColdActivation)
	require.NotSame(t, pools.ColdActivation, pools.MetaResolve)
	require.NotSame(t, pools.ColdActivation, pools.RPC)

	block := make(chan struct{})
	started := make(chan struct{})
	defer close(block)
	require.NoError(t, pools.ColdActivation.Submit(context.Background(), Task{
		Kind: TaskFunc,
		RunFunc: func(context.Context) Result {
			close(started)
			<-block
			return Result{}
		},
	}))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("cold activation worker did not start")
	}

	metaFence := ch.Fence{ChannelKey: meta.Key, OpID: 41}
	require.NoError(t, pools.Submit(context.Background(), Task{
		Kind:        TaskMetaResolve,
		Fence:       metaFence,
		MetaResolve: &MetaResolveTask{ChannelID: id},
	}))
	pullFence := ch.Fence{ChannelKey: "1:hot-pull", OpID: 42}
	require.NoError(t, pools.Submit(context.Background(), Task{
		Kind:    TaskRPCPull,
		Fence:   pullFence,
		RPCPull: &RPCPullTask{Node: 2, Request: transport.PullRequest{ChannelKey: pullFence.ChannelKey, NextOffset: 1}},
	}))

	results := make(map[ch.OpID]Result, 2)
	for len(results) < 2 {
		select {
		case result := <-sink.ch:
			results[result.Fence.OpID] = result
		case <-time.After(time.Second):
			t.Fatal("hot metadata resolution or RPC pull was blocked by cold activation")
		}
	}
	require.NoError(t, results[metaFence.OpID].Err)
	require.Equal(t, meta, results[metaFence.OpID].MetaResolve.Meta)
	require.NoError(t, results[pullFence.OpID].Err)
	require.NotNil(t, results[pullFence.OpID].RPCPull)
}

func metaResolveTestPoolsConfig(includeMetaResolve bool) PoolsConfig {
	cfg := PoolsConfig{
		StoreAppend: PoolConfig{Name: "store-append", Workers: 1, QueueSize: 8},
		StoreRead:   PoolConfig{Name: "store-read", Workers: 1, QueueSize: 8},
		StoreApply:  PoolConfig{Name: "store-apply", Workers: 1, QueueSize: 8},
		RPC:         PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8},
	}
	if includeMetaResolve {
		cfg.MetaResolve = PoolConfig{Name: "meta-resolve", Workers: 1, QueueSize: 8}
	}
	return cfg
}

type blockingMetaResolver struct {
	meta        ch.Meta
	started     chan struct{}
	release     chan struct{}
	startedOnce sync.Once
	releaseOnce sync.Once
}

type blockingCheckpointStoreFactory struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func newBlockingCheckpointStoreFactory() *blockingCheckpointStoreFactory {
	return &blockingCheckpointStoreFactory{started: make(chan struct{}), release: make(chan struct{})}
}

func (f *blockingCheckpointStoreFactory) ChannelStore(ch.ChannelKey, ch.ChannelID) (store.ChannelStore, error) {
	return &blockingCheckpointStore{factory: f}, nil
}

func (f *blockingCheckpointStoreFactory) Started() <-chan struct{} { return f.started }

func (f *blockingCheckpointStoreFactory) Release() { f.once.Do(func() { close(f.release) }) }

type blockingCheckpointStore struct {
	factory *blockingCheckpointStoreFactory
}

func (s *blockingCheckpointStore) Load(context.Context) (store.InitialState, error) {
	return store.InitialState{}, nil
}

func (s *blockingCheckpointStore) AppendLeader(context.Context, store.AppendLeaderRequest) (store.AppendLeaderResult, error) {
	return store.AppendLeaderResult{Outcome: store.AppendOutcomeDurable}, nil
}

func (s *blockingCheckpointStore) ApplyFollower(_ context.Context, req store.ApplyFollowerRequest) (store.ApplyFollowerResult, error) {
	return store.ApplyFollowerResult{LEO: req.Records[len(req.Records)-1].Index}, nil
}

func (s *blockingCheckpointStore) ReadCommitted(context.Context, store.ReadCommittedRequest) (store.ReadCommittedResult, error) {
	return store.ReadCommittedResult{}, nil
}

func (s *blockingCheckpointStore) ReadLog(context.Context, store.ReadLogRequest) (store.ReadLogResult, error) {
	return store.ReadLogResult{}, nil
}

func (s *blockingCheckpointStore) LoadRetentionState(context.Context) (store.RetentionState, error) {
	return store.RetentionState{}, nil
}

func (s *blockingCheckpointStore) AdoptRetentionBoundary(context.Context, uint64, string) (uint64, error) {
	return 0, nil
}

func (s *blockingCheckpointStore) TrimMessagesThrough(context.Context, uint64, store.RetentionTrimOptions) (store.RetentionTrimResult, error) {
	return store.RetentionTrimResult{}, nil
}

func (s *blockingCheckpointStore) StoreCheckpoint(ctx context.Context, _ ch.Checkpoint) error {
	select {
	case <-s.factory.started:
	default:
		close(s.factory.started)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.factory.release:
		return nil
	}
}

func (s *blockingCheckpointStore) Close() error { return nil }

func newBlockingMetaResolver(meta ch.Meta) *blockingMetaResolver {
	return &blockingMetaResolver{meta: meta, started: make(chan struct{}), release: make(chan struct{})}
}

func (r *blockingMetaResolver) ResolveChannelMeta(ctx context.Context, _ ch.ChannelID) (ch.Meta, error) {
	r.startedOnce.Do(func() { close(r.started) })
	select {
	case <-r.release:
		return r.meta, nil
	case <-ctx.Done():
		return ch.Meta{}, ctx.Err()
	}
}

func (r *blockingMetaResolver) Started() <-chan struct{} {
	return r.started
}

func (r *blockingMetaResolver) Release() {
	r.releaseOnce.Do(func() { close(r.release) })
}

func queuedStoreAppendTask(channel string, opID ch.OpID) queuedTask {
	return queuedTask{enqueuedAt: time.Now(), task: Task{
		Kind:        TaskStoreAppend,
		Fence:       ch.Fence{ChannelKey: ch.ChannelKey("1:" + channel), OpID: opID},
		StoreAppend: &StoreAppendTask{ChannelID: ch.ChannelID{ID: channel, Type: 1}, Records: []ch.Record{{ID: uint64(opID), Payload: []byte(channel)}}},
	}}
}

func queuedRPCPullTask(node ch.NodeID, opID ch.OpID) queuedTask {
	channelKey := ch.ChannelKey(fmt.Sprintf("1:rpc-%d", opID))
	return queuedTask{enqueuedAt: time.Now(), task: Task{
		Kind:    TaskRPCPull,
		Fence:   ch.Fence{ChannelKey: channelKey, OpID: opID},
		RPCPull: &RPCPullTask{Node: node, Request: transport.PullRequest{ChannelKey: channelKey}},
	}}
}

type captureSink struct {
	mu      sync.Mutex
	results []Result
	ch      chan Result
}

type blockingStoreCloseHandle struct {
	store.ChannelStore
	started    chan struct{}
	release    chan struct{}
	closeCalls atomic.Int32
}

func (h *blockingStoreCloseHandle) Close() error {
	h.closeCalls.Add(1)
	select {
	case h.started <- struct{}{}:
	default:
	}
	<-h.release
	return h.ChannelStore.Close()
}

func (s *captureSink) Complete(result Result) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.results = append(s.results, result)
	if s.ch != nil {
		s.ch <- result
	}
}

func (s *captureSink) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.results)
}

func (s *captureSink) Results() []Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Result, len(s.results))
	copy(out, s.results)
	return out
}

func resultOpIDs(results []Result) []ch.OpID {
	out := make([]ch.OpID, 0, len(results))
	for _, result := range results {
		out = append(out, result.Fence.OpID)
	}
	return out
}

func resultByOpID(t *testing.T, results []Result, opID ch.OpID) Result {
	t.Helper()
	for _, result := range results {
		if result.Fence.OpID == opID {
			return result
		}
	}
	t.Fatalf("missing result for op id %d in %#v", opID, results)
	return Result{}
}

func resultContainsOpID(results []Result, opID ch.OpID) bool {
	for _, result := range results {
		if result.Fence.OpID == opID {
			return true
		}
	}
	return false
}

func resultStoreApplyLEOs(results []Result) []uint64 {
	out := make([]uint64, 0, len(results))
	for _, result := range results {
		if result.StoreApply == nil {
			continue
		}
		out = append(out, result.StoreApply.LEO)
	}
	return out
}

func resultStoreApplyCheckpointHWs(results []Result) []uint64 {
	out := make([]uint64, 0, len(results))
	for _, result := range results {
		if result.StoreApply != nil {
			out = append(out, result.StoreApply.CheckpointHW)
		}
	}
	return out
}

func resultStoreAppendBaseOffsets(results []Result) []uint64 {
	out := make([]uint64, 0, len(results))
	for _, result := range results {
		if result.StoreAppend == nil {
			continue
		}
		out = append(out, result.StoreAppend.BaseOffset)
	}
	return out
}

func resultStoreAppendLastOffsets(results []Result) []uint64 {
	out := make([]uint64, 0, len(results))
	for _, result := range results {
		if result.StoreAppend == nil {
			continue
		}
		out = append(out, result.StoreAppend.LastOffset)
	}
	return out
}

type batchWorkerTransport struct {
	mu                 sync.Mutex
	pullCalls          int
	pullBatchCalls     int
	pullBatchMaxItems  int
	pullBatchDelay     time.Duration
	pullHintCalls      int
	pullHintBatchCalls int
}

type gatedBatchWorkerTransport struct {
	batchWorkerTransport
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func newGatedBatchWorkerTransport() *gatedBatchWorkerTransport {
	return &gatedBatchWorkerTransport{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (t *gatedBatchWorkerTransport) waitFirst() {
	t.once.Do(func() {
		close(t.started)
		<-t.release
	})
}

func (t *gatedBatchWorkerTransport) Pull(ctx context.Context, node ch.NodeID, req transport.PullRequest) (transport.PullResponse, error) {
	t.waitFirst()
	return t.batchWorkerTransport.Pull(ctx, node, req)
}

func (t *gatedBatchWorkerTransport) PullBatch(ctx context.Context, node ch.NodeID, req transport.PullBatchRequest) (transport.PullBatchResponse, error) {
	t.waitFirst()
	return t.batchWorkerTransport.PullBatch(ctx, node, req)
}

func (t *batchWorkerTransport) Pull(_ context.Context, _ ch.NodeID, req transport.PullRequest) (transport.PullResponse, error) {
	t.mu.Lock()
	t.pullCalls++
	t.mu.Unlock()
	return transport.PullResponse{ChannelKey: req.ChannelKey, LeaderHW: req.NextOffset, LeaderLEO: req.NextOffset}, nil
}

func (t *batchWorkerTransport) PullBatch(_ context.Context, _ ch.NodeID, req transport.PullBatchRequest) (transport.PullBatchResponse, error) {
	t.mu.Lock()
	t.pullBatchCalls++
	if len(req.Items) > t.pullBatchMaxItems {
		t.pullBatchMaxItems = len(req.Items)
	}
	delay := t.pullBatchDelay
	t.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	resp := transport.PullBatchResponse{Items: make([]transport.PullBatchItemResult, len(req.Items))}
	for i, item := range req.Items {
		resp.Items[i].Response = transport.PullResponse{ChannelKey: item.ChannelKey, LeaderHW: item.NextOffset, LeaderLEO: item.NextOffset}
	}
	return resp, nil
}

func (t *batchWorkerTransport) Ack(context.Context, ch.NodeID, transport.AckRequest) error {
	return nil
}

func (t *batchWorkerTransport) PullHint(context.Context, ch.NodeID, transport.PullHintRequest) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pullHintCalls++
	return nil
}

func (t *batchWorkerTransport) PullHintBatch(_ context.Context, _ ch.NodeID, req transport.PullHintBatchRequest) (transport.PullHintBatchResponse, error) {
	t.mu.Lock()
	t.pullHintBatchCalls++
	t.mu.Unlock()
	return transport.PullHintBatchResponse{Items: make([]transport.PullHintBatchItemResult, len(req.Items))}, nil
}

func (t *batchWorkerTransport) Notify(context.Context, ch.NodeID, transport.NotifyRequest) error {
	return nil
}

func (t *batchWorkerTransport) PullCalls() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pullCalls
}

func (t *batchWorkerTransport) PullBatchCalls() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pullBatchCalls
}

func (t *batchWorkerTransport) PullBatchMaxItems() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pullBatchMaxItems
}

func (t *batchWorkerTransport) PullHintCalls() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pullHintCalls
}

func (t *batchWorkerTransport) PullHintBatchCalls() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pullHintBatchCalls
}

type blockingPullTransport struct {
	batchWorkerTransport
	blockedNode ch.NodeID
	started     chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
}

func newBlockingPullTransport(blockedNode ch.NodeID) *blockingPullTransport {
	return &blockingPullTransport{
		blockedNode: blockedNode,
		started:     make(chan struct{}),
		release:     make(chan struct{}),
	}
}

func (t *blockingPullTransport) Pull(ctx context.Context, node ch.NodeID, req transport.PullRequest) (transport.PullResponse, error) {
	if node == t.blockedNode {
		t.startOnce.Do(func() { close(t.started) })
		select {
		case <-t.release:
		case <-ctx.Done():
			return transport.PullResponse{}, ctx.Err()
		}
	}
	return t.batchWorkerTransport.Pull(ctx, node, req)
}

func (t *blockingPullTransport) Started() <-chan struct{} {
	return t.started
}

func (t *blockingPullTransport) Release() {
	t.releaseOnce.Do(func() { close(t.release) })
}

type batchApplyStoreFactory struct {
	mu                    sync.Mutex
	batchCalls            int
	singleApplyCalls      int
	checkpointBatchCalls  int
	singleCheckpointCalls int
}

func (f *batchApplyStoreFactory) ChannelStore(ch.ChannelKey, ch.ChannelID) (store.ChannelStore, error) {
	return &batchApplySingleStore{factory: f}, nil
}

func (f *batchApplyStoreFactory) ApplyFollowerBatch(_ context.Context, items []store.ApplyFollowerBatchItem) []store.ApplyFollowerBatchResult {
	f.mu.Lock()
	f.batchCalls++
	f.mu.Unlock()
	results := make([]store.ApplyFollowerBatchResult, len(items))
	for i, item := range items {
		if len(item.Request.Records) > 0 {
			results[i].LEO = item.Request.Records[len(item.Request.Records)-1].Index
			results[i].CheckpointHW = min(item.Request.LeaderHW, results[i].LEO)
		}
	}
	return results
}

func (f *batchApplyStoreFactory) BatchCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.batchCalls
}

func (f *batchApplyStoreFactory) SingleApplyCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.singleApplyCalls
}

func (f *batchApplyStoreFactory) StoreCheckpointBatch(_ context.Context, items []store.StoreCheckpointBatchItem) []store.StoreCheckpointBatchResult {
	f.mu.Lock()
	f.checkpointBatchCalls++
	f.mu.Unlock()
	return make([]store.StoreCheckpointBatchResult, len(items))
}

func (f *batchApplyStoreFactory) CheckpointBatchCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.checkpointBatchCalls
}

func (f *batchApplyStoreFactory) SingleCheckpointCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.singleCheckpointCalls
}

type batchApplySingleStore struct {
	factory *batchApplyStoreFactory
}

func (s *batchApplySingleStore) Load(context.Context) (store.InitialState, error) {
	return store.InitialState{}, nil
}

func (s *batchApplySingleStore) AppendLeader(context.Context, store.AppendLeaderRequest) (store.AppendLeaderResult, error) {
	return store.AppendLeaderResult{Outcome: store.AppendOutcomeDurable}, nil
}

func (s *batchApplySingleStore) ApplyFollower(_ context.Context, req store.ApplyFollowerRequest) (store.ApplyFollowerResult, error) {
	s.factory.mu.Lock()
	s.factory.singleApplyCalls++
	s.factory.mu.Unlock()
	if len(req.Records) == 0 {
		return store.ApplyFollowerResult{}, nil
	}
	return store.ApplyFollowerResult{LEO: req.Records[len(req.Records)-1].Index}, nil
}

func (s *batchApplySingleStore) ReadCommitted(context.Context, store.ReadCommittedRequest) (store.ReadCommittedResult, error) {
	return store.ReadCommittedResult{}, nil
}

func (s *batchApplySingleStore) ReadLog(context.Context, store.ReadLogRequest) (store.ReadLogResult, error) {
	return store.ReadLogResult{}, nil
}

func (s *batchApplySingleStore) LoadRetentionState(context.Context) (store.RetentionState, error) {
	return store.RetentionState{}, nil
}

func (s *batchApplySingleStore) AdoptRetentionBoundary(context.Context, uint64, string) (uint64, error) {
	return 0, nil
}

func (s *batchApplySingleStore) TrimMessagesThrough(context.Context, uint64, store.RetentionTrimOptions) (store.RetentionTrimResult, error) {
	return store.RetentionTrimResult{}, nil
}

func (s *batchApplySingleStore) StoreCheckpoint(context.Context, ch.Checkpoint) error {
	s.factory.mu.Lock()
	s.factory.singleCheckpointCalls++
	s.factory.mu.Unlock()
	return nil
}

func (s *batchApplySingleStore) Close() error { return nil }

type batchAppendStoreFactory struct {
	mu                sync.Mutex
	batchCalls        int
	singleAppendCalls int
}

func (f *batchAppendStoreFactory) ChannelStore(ch.ChannelKey, ch.ChannelID) (store.ChannelStore, error) {
	return &batchAppendSingleStore{factory: f}, nil
}

func (f *batchAppendStoreFactory) AppendLeaderBatch(_ context.Context, items []store.AppendLeaderBatchItem) []store.AppendLeaderBatchResult {
	f.mu.Lock()
	f.batchCalls++
	f.mu.Unlock()
	results := make([]store.AppendLeaderBatchResult, len(items))
	for i, item := range items {
		results[i].Outcome = store.AppendOutcomeDurable
		if len(item.Request.Records) == 0 {
			continue
		}
		results[i].BaseOffset = 1
		results[i].LastOffset = uint64(len(item.Request.Records))
	}
	return results
}

func (f *batchAppendStoreFactory) BatchCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.batchCalls
}

func (f *batchAppendStoreFactory) SingleAppendCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.singleAppendCalls
}

type batchAppendSingleStore struct {
	factory *batchAppendStoreFactory
}

type panicAfterCommitStoreFactory struct {
	committed bool
}

func (f *panicAfterCommitStoreFactory) ChannelStore(ch.ChannelKey, ch.ChannelID) (store.ChannelStore, error) {
	return &panicAfterCommitStore{factory: f}, nil
}

type panicAfterCommitStore struct {
	factory *panicAfterCommitStoreFactory
}

func (s *panicAfterCommitStore) Load(context.Context) (store.InitialState, error) {
	return store.InitialState{}, nil
}

func (s *panicAfterCommitStore) AppendLeader(context.Context, store.AppendLeaderRequest) (store.AppendLeaderResult, error) {
	s.factory.committed = true
	panic("lost response after commit")
}

func (s *panicAfterCommitStore) ApplyFollower(context.Context, store.ApplyFollowerRequest) (store.ApplyFollowerResult, error) {
	return store.ApplyFollowerResult{}, nil
}

func (s *panicAfterCommitStore) ReadCommitted(context.Context, store.ReadCommittedRequest) (store.ReadCommittedResult, error) {
	return store.ReadCommittedResult{}, nil
}

func (s *panicAfterCommitStore) ReadLog(context.Context, store.ReadLogRequest) (store.ReadLogResult, error) {
	return store.ReadLogResult{}, nil
}

func (s *panicAfterCommitStore) LoadRetentionState(context.Context) (store.RetentionState, error) {
	return store.RetentionState{}, nil
}

func (s *panicAfterCommitStore) AdoptRetentionBoundary(context.Context, uint64, string) (uint64, error) {
	return 0, nil
}

func (s *panicAfterCommitStore) TrimMessagesThrough(context.Context, uint64, store.RetentionTrimOptions) (store.RetentionTrimResult, error) {
	return store.RetentionTrimResult{}, nil
}

func (s *panicAfterCommitStore) StoreCheckpoint(context.Context, ch.Checkpoint) error {
	return nil
}

func (s *panicAfterCommitStore) Close() error {
	return nil
}

func (s *batchAppendSingleStore) Load(context.Context) (store.InitialState, error) {
	return store.InitialState{}, nil
}

func (s *batchAppendSingleStore) AppendLeader(_ context.Context, req store.AppendLeaderRequest) (store.AppendLeaderResult, error) {
	s.factory.mu.Lock()
	s.factory.singleAppendCalls++
	s.factory.mu.Unlock()
	if len(req.Records) == 0 {
		return store.AppendLeaderResult{Outcome: store.AppendOutcomeDurable}, nil
	}
	return store.AppendLeaderResult{BaseOffset: 1, LastOffset: uint64(len(req.Records)), Outcome: store.AppendOutcomeDurable}, nil
}

func (s *batchAppendSingleStore) ApplyFollower(context.Context, store.ApplyFollowerRequest) (store.ApplyFollowerResult, error) {
	return store.ApplyFollowerResult{}, nil
}

func (s *batchAppendSingleStore) ReadCommitted(context.Context, store.ReadCommittedRequest) (store.ReadCommittedResult, error) {
	return store.ReadCommittedResult{}, nil
}

func (s *batchAppendSingleStore) ReadLog(context.Context, store.ReadLogRequest) (store.ReadLogResult, error) {
	return store.ReadLogResult{}, nil
}

func (s *batchAppendSingleStore) LoadRetentionState(context.Context) (store.RetentionState, error) {
	return store.RetentionState{}, nil
}

func (s *batchAppendSingleStore) AdoptRetentionBoundary(context.Context, uint64, string) (uint64, error) {
	return 0, nil
}

func (s *batchAppendSingleStore) TrimMessagesThrough(context.Context, uint64, store.RetentionTrimOptions) (store.RetentionTrimResult, error) {
	return store.RetentionTrimResult{}, nil
}

func (s *batchAppendSingleStore) StoreCheckpoint(context.Context, ch.Checkpoint) error {
	return nil
}

func (s *batchAppendSingleStore) Close() error { return nil }

type captureWorkerObserver struct {
	mu       sync.Mutex
	inflight map[string]int
	peak     map[string]int
}

type blockingInflightObserver struct {
	mu       sync.Mutex
	inflight map[string]int
	armed    atomic.Bool
	blocked  chan struct{}
	release  chan struct{}
}

type blockingQueueDepthObserver struct {
	mu           sync.Mutex
	depth        map[string]int
	armed        atomic.Bool
	watchZero    atomic.Bool
	blocked      chan struct{}
	release      chan struct{}
	zeroObserved chan struct{}
	zeroOnce     sync.Once
}

func newBlockingQueueDepthObserver() *blockingQueueDepthObserver {
	return &blockingQueueDepthObserver{
		depth:        make(map[string]int),
		blocked:      make(chan struct{}),
		release:      make(chan struct{}),
		zeroObserved: make(chan struct{}),
	}
}

func (o *blockingQueueDepthObserver) SetWorkerQueueDepth(pool string, depth int) {
	if depth == 1 && o.armed.CompareAndSwap(true, false) {
		o.watchZero.Store(true)
		close(o.blocked)
		<-o.release
	}
	if depth == 0 && o.watchZero.Load() {
		o.zeroOnce.Do(func() { close(o.zeroObserved) })
	}
	o.mu.Lock()
	o.depth[pool] = depth
	o.mu.Unlock()
}

func (o *blockingQueueDepthObserver) Arm() {
	o.armed.Store(true)
}

func (o *blockingQueueDepthObserver) Depth(pool string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.depth[pool]
}

func newBlockingInflightObserver() *blockingInflightObserver {
	return &blockingInflightObserver{
		inflight: make(map[string]int),
		blocked:  make(chan struct{}),
		release:  make(chan struct{}),
	}
}

func (o *blockingInflightObserver) SetWorkerQueueDepth(string, int) {}

func (o *blockingInflightObserver) SetWorkerInflight(pool string, inflight int) {
	if inflight == 1 && o.armed.CompareAndSwap(true, false) {
		close(o.blocked)
		<-o.release
	}
	o.mu.Lock()
	o.inflight[pool] = inflight
	o.mu.Unlock()
}

func (o *blockingInflightObserver) SetWorkerInflightPeak(string, int) {}

func (o *blockingInflightObserver) Arm() {
	o.armed.Store(true)
}

func (o *blockingInflightObserver) Inflight(pool string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.inflight[pool]
}

func (o *captureWorkerObserver) SetWorkerQueueDepth(string, int) {}

func (o *captureWorkerObserver) SetWorkerInflight(pool string, inflight int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.inflight == nil {
		o.inflight = map[string]int{}
	}
	o.inflight[pool] = inflight
}

func (o *captureWorkerObserver) SetWorkerInflightPeak(pool string, peak int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.peak == nil {
		o.peak = map[string]int{}
	}
	o.peak[pool] = peak
}

func (o *captureWorkerObserver) Inflight(pool string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.inflight[pool]
}

func (o *captureWorkerObserver) InflightPeak(pool string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.peak[pool]
}

type recordingPoolPressureObserver struct {
	mu              sync.Mutex
	workers         map[string]int
	capacity        map[string]int
	admissions      map[string]int
	typedAdmissions map[string]int
	waits           map[string]time.Duration
	tasks           map[string]time.Duration
	batchCalls      map[string]int
	batchItems      map[string]int
	antsUsage       map[string]recordedAntsUsage
}

type recordedAntsUsage struct {
	running  int
	capacity int
	waiting  int
}

type rpcCapacityObserver struct {
	mu    sync.Mutex
	waits []time.Duration
}

func (o *rpcCapacityObserver) SetWorkerQueueDepth(string, int) {}

func (o *rpcCapacityObserver) ObserveWorkerWait(_ string, kind TaskKind, wait time.Duration) {
	if kind != TaskRPCPull {
		return
	}
	o.mu.Lock()
	o.waits = append(o.waits, wait)
	o.mu.Unlock()
}

func (o *rpcCapacityObserver) WaitP99() time.Duration {
	o.mu.Lock()
	waits := append([]time.Duration(nil), o.waits...)
	o.mu.Unlock()
	if len(waits) == 0 {
		return 0
	}
	sort.Slice(waits, func(i, j int) bool { return waits[i] < waits[j] })
	index := (len(waits)*99 + 99) / 100
	if index > 0 {
		index--
	}
	return waits[index]
}

func (o *recordingPoolPressureObserver) ensure() {
	if o.workers == nil {
		o.workers = make(map[string]int)
		o.capacity = make(map[string]int)
		o.admissions = make(map[string]int)
		o.typedAdmissions = make(map[string]int)
		o.waits = make(map[string]time.Duration)
		o.tasks = make(map[string]time.Duration)
		o.batchCalls = make(map[string]int)
		o.batchItems = make(map[string]int)
		o.antsUsage = make(map[string]recordedAntsUsage)
	}
}

func (o *recordingPoolPressureObserver) SetWorkerQueueDepth(string, int) {}

func (o *recordingPoolPressureObserver) SetWorkerQueueCapacity(pool string, capacity int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensure()
	o.capacity[pool] = capacity
}

func (o *recordingPoolPressureObserver) SetWorkerWorkers(pool string, workers int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensure()
	o.workers[pool] = workers
}

func (o *recordingPoolPressureObserver) SetWorkerAntsPoolUsage(pool string, running int, capacity int, waiting int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensure()
	o.antsUsage[pool] = recordedAntsUsage{running: running, capacity: capacity, waiting: waiting}
}

func (o *recordingPoolPressureObserver) AntsUsage(pool string) recordedAntsUsage {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.antsUsage[pool]
}

func (o *recordingPoolPressureObserver) ObserveWorkerAdmission(pool string, result string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensure()
	o.admissions[pool+":"+result]++
}

func (o *recordingPoolPressureObserver) ObserveWorkerAdmissionKind(pool string, kind TaskKind, result string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensure()
	o.typedAdmissions[pool+":"+taskKindTestLabel(kind)+":"+result]++
}

func (o *recordingPoolPressureObserver) ObserveWorkerWait(pool string, kind TaskKind, d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensure()
	o.waits[pool+":"+taskKindTestLabel(kind)] += d
}

func (o *recordingPoolPressureObserver) ObserveWorkerTask(pool string, kind TaskKind, err error, d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensure()
	result := "ok"
	if err != nil {
		result = "err"
	}
	o.tasks[pool+":"+taskKindTestLabel(kind)+":"+result] += d
}

func (o *recordingPoolPressureObserver) ObserveWorkerBatch(pool string, kind TaskKind, items int, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ensure()
	result := "ok"
	if err != nil {
		result = "err"
	}
	key := pool + ":" + taskKindTestLabel(kind) + ":" + result
	o.batchCalls[key]++
	o.batchItems[key] += items
}

func taskKindTestLabel(kind TaskKind) string {
	switch kind {
	case TaskFunc:
		return "func"
	case TaskStoreAppend:
		return "store_append"
	case TaskRPCPull:
		return "rpc_pull"
	case TaskRPCPullHint:
		return "rpc_pull_hint"
	case TaskStoreApply:
		return "store_apply"
	case TaskStoreCheckpoint:
		return "store_checkpoint"
	default:
		return "other"
	}
}
