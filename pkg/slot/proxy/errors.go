package proxy

import (
	"errors"
	"strings"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

var (
	// ErrReadStaleRoute rejects read results assembled across authority changes.
	// It is distinct from database/CAS conflicts and is safe for read retries.
	ErrReadStaleRoute = errors.New("slot/proxy: stale read route")
	// ErrNoLeader indicates that no Slot leader is currently available.
	ErrNoLeader = &routeError{
		message: "slot/proxy: no leader",
		aliases: []string{
			"cluster: no slot leader",
			"cluster/routing: no slot leader",
		},
	}
	// ErrNotLeader indicates that the target node is not the Slot leader.
	ErrNotLeader = &routeError{
		message: "slot/proxy: not leader",
		aliases: []string{
			"cluster: not leader",
			"cluster/propose: not leader",
		},
	}
	// ErrSlotNotFound indicates that the requested physical Slot does not exist.
	ErrSlotNotFound = &routeError{
		message: "slot/proxy: slot not found",
		aliases: []string{
			"cluster: slot not found",
		},
	}
)

var (
	errNoLeader     = ErrNoLeader
	errNotLeader    = ErrNotLeader
	errSlotNotFound = ErrSlotNotFound
)

type routeError struct {
	message string
	aliases []string
}

func (e *routeError) Error() string {
	if e == nil {
		return ""
	}
	return e.message
}

func (e *routeError) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	msg := target.Error()
	if msg == e.message {
		return true
	}
	for _, alias := range e.aliases {
		if msg == alias {
			return true
		}
	}
	return false
}

func isNoLeader(err error) bool {
	return routeErrorMatches(err, ErrNoLeader)
}

func isNotLeader(err error) bool {
	return routeErrorMatches(err, ErrNotLeader)
}

func isSlotNotFound(err error) bool {
	return routeErrorMatches(err, ErrSlotNotFound)
}

// isReadStaleRoute preserves ErrReadStaleRoute across generic cluster RPC errors.
func isReadStaleRoute(err error) bool {
	if errors.Is(err, ErrReadStaleRoute) {
		return true
	}
	var remote transport.RemoteError
	return errors.As(err, &remote) &&
		remote.Code == transport.RemoteErrorCodeGeneric &&
		remote.Message == ErrReadStaleRoute.Error()
}

// isRPCServiceNotFound reports that the remote peer does not register the called RPC service ID.
func isRPCServiceNotFound(err error) bool {
	if errors.Is(err, clusternet.ErrServiceNotFound) {
		return true
	}
	var remote transport.RemoteError
	return errors.As(err, &remote) && remote.Code == transport.RemoteErrorCodeServiceNotFound
}

func routeErrorMatches(err error, sentinel *routeError) bool {
	if err == nil || sentinel == nil {
		return false
	}
	if errors.Is(err, sentinel) || sentinel.Is(err) {
		return true
	}
	msg := err.Error()
	if msg == sentinel.message {
		return true
	}
	for _, alias := range sentinel.aliases {
		if msg == alias || containsRouteAlias(msg, alias) {
			return true
		}
	}
	return false
}

func containsRouteAlias(msg, alias string) bool {
	idx := strings.Index(msg, alias)
	if idx < 0 {
		return false
	}
	if idx == 0 {
		return true
	}
	switch msg[idx-1] {
	case ' ', ':', '\t', '\n':
		return true
	default:
		return false
	}
}
