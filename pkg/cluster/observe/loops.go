package observe

import (
	"context"
	"sync"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

// defaultLoopInitialRetryDelay is the starting backoff when a periodic report fails
// (for example, during Controller leader election). Backoff doubles up to interval.
const defaultLoopInitialRetryDelay = 100 * time.Millisecond

// Loop runs a function periodically until stopped.
type Loop struct {
	interval time.Duration
	fn       func(context.Context) error
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

// NewLoop creates a Loop.
func NewLoop(interval time.Duration, fn func(context.Context) error) *Loop {
	if interval <= 0 {
		interval = time.Second
	}
	return &Loop{interval: interval, fn: fn}
}

// Start starts the loop.
func (l *Loop) Start(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	l.cancel = cancel
	l.wg.Add(1)
	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskClusterObserveLoop, func() {
		defer l.wg.Done()
		delay := l.interval
		var retryDelay time.Duration
		timer := time.NewTimer(delay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				var err error
				if l.fn != nil {
					err = l.fn(ctx)
				}
				if err != nil {
					retryDelay = nextRetryDelay(retryDelay, l.interval)
					delay = retryDelay
				} else {
					retryDelay = 0
					delay = l.interval
				}
				timer.Reset(delay)
			}
		}
	})
}

func nextRetryDelay(current, maxInterval time.Duration) time.Duration {
	if maxInterval <= 0 {
		maxInterval = time.Second
	}
	if current <= 0 {
		return min(defaultLoopInitialRetryDelay, maxInterval)
	}
	if current >= maxInterval/2 {
		return maxInterval
	}
	return current * 2
}

// Stop stops the loop and waits for it to exit.
func (l *Loop) Stop() {
	if l == nil {
		return
	}
	if l.cancel != nil {
		l.cancel()
	}
	l.wg.Wait()
}
