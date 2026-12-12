package clusternet

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"github.com/stretchr/testify/require"
)

type borrowedCapableObserver struct {
	allow bool
}

func (o borrowedCapableObserver) ObserveTransport(transport.Event) {}
func (o borrowedCapableObserver) SupportsBorrowedSamples() bool    { return o.allow }

type plainTransportObserver struct{}

func (plainTransportObserver) ObserveTransport(transport.Event) {}

func TestTransportClientObserverForwardsBorrowedSamplesOptIn(t *testing.T) {
	require.True(t, transportClientObserver{next: borrowedCapableObserver{allow: true}}.SupportsBorrowedSamples())
	require.False(t, transportClientObserver{next: borrowedCapableObserver{allow: false}}.SupportsBorrowedSamples())
	require.False(t, transportClientObserver{next: plainTransportObserver{}}.SupportsBorrowedSamples())
	require.False(t, transportClientObserver{next: nil}.SupportsBorrowedSamples())
}
