package sendtrace

import "context"

// localTimerCancelNotifyContext mirrors the transport/reactor optional local
// timer notification contract so value-only sendtrace wrappers preserve it
// without skipping past any intermediate cancellation or deadline context.
type localTimerCancelNotifyContext interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

// localTimerTokenNotifyContext mirrors the multi-waiter local timer
// notification contract implemented by shared plan deadline contexts.
type localTimerTokenNotifyContext interface {
	InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool)
	DetachLocalTimerNotifyToken(token uint64)
}

// cancelNotifyContext mirrors the optional cancel notification contract.
type cancelNotifyContext interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

// notifyForwardingContext embeds a parent context.Context for value-only
// wrappers and delegates optional zero-allocation wake hooks strictly to its
// immediate parent (stopping naturally at any intermediate cancel/timer ctx).
type notifyForwardingContext struct {
	context.Context
}

func (c notifyForwardingContext) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	if p, ok := c.Context.(localTimerCancelNotifyContext); ok {
		return p.InstallLocalTimerNotify(notify)
	}
	return nil, false, false
}

func (c notifyForwardingContext) DetachLocalTimerNotify() {
	if p, ok := c.Context.(localTimerCancelNotifyContext); ok {
		p.DetachLocalTimerNotify()
	}
}

func (c notifyForwardingContext) InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool) {
	if p, ok := c.Context.(localTimerTokenNotifyContext); ok {
		return p.InstallLocalTimerNotifyToken(notify)
	}
	return nil, 0, false, false
}

func (c notifyForwardingContext) DetachLocalTimerNotifyToken(token uint64) {
	if p, ok := c.Context.(localTimerTokenNotifyContext); ok {
		p.DetachLocalTimerNotifyToken(token)
	}
}

func (c notifyForwardingContext) InstallCancelNotify(notify func()) (bool, bool) {
	if p, ok := c.Context.(cancelNotifyContext); ok {
		return p.InstallCancelNotify(notify)
	}
	return false, false
}

func (c notifyForwardingContext) DetachCancelNotify() {
	if p, ok := c.Context.(cancelNotifyContext); ok {
		p.DetachCancelNotify()
	}
}
