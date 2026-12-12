package core

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type retainingDefaultObserver struct {
	events []Event
}

func (o *retainingDefaultObserver) ObserveTransport(e Event) {
	o.events = append(o.events, e)
}

type optOutBorrowedObserver struct {
	events []Event
}

func (o *optOutBorrowedObserver) SupportsBorrowedSamples() bool { return false }
func (o *optOutBorrowedObserver) ObserveTransport(e Event) {
	o.events = append(o.events, e)
}

type synchronousBorrowedObserver struct {
	observedDurations []time.Duration
	totalCount        uint64
}

func (o *synchronousBorrowedObserver) SupportsBorrowedSamples() bool { return true }
func (o *synchronousBorrowedObserver) ObserveTransport(e Event) {
	o.totalCount += e.Count
	if e.Samples != nil {
		for i := 0; i < e.Samples.Len; i++ {
			o.observedDurations = append(o.observedDurations, e.Samples.Values[i])
		}
	}
}

func TestObserverDrainBorrowedSamplesOptContract(t *testing.T) {
	t.Run("default_observer_retains_detached_samples_across_waves", func(t *testing.T) {
		target := &retainingDefaultObserver{}
		d := &ObserverDrain{target: target}

		// Wave 1: 1-in-32 sampler triggers on sequence 0 (1st event).
		require.True(t, d.aggregate(Event{Name: "client_rpc", NodeID: 1, ServiceID: 7, Result: "ok", Duration: 11 * time.Millisecond}))
		d.drainAggregates()
		require.Len(t, target.events, 1)
		wave1Samples := target.events[0].Samples
		require.NotNil(t, wave1Samples)
		require.Equal(t, 1, wave1Samples.Len)
		require.Equal(t, 11*time.Millisecond, wave1Samples.Values[0])

		// Wave 2: trigger 32 more events so the 33rd triggers a new sample on the same key.
		for i := 0; i < observerDurationSampleEvery; i++ {
			require.True(t, d.aggregate(Event{Name: "client_rpc", NodeID: 1, ServiceID: 7, Result: "ok", Duration: 29 * time.Millisecond}))
		}
		d.drainAggregates()
		require.Len(t, target.events, 2)
		require.Equal(t, 1, wave1Samples.Len, "detached Wave 1 samples must survive Wave 2 drain")
		require.Equal(t, 11*time.Millisecond, wave1Samples.Values[0])
		require.Equal(t, 29*time.Millisecond, target.events[1].Samples.Values[0])
	})

	t.Run("opt_out_observer_keeps_detached_samples", func(t *testing.T) {
		target := &optOutBorrowedObserver{}
		d := &ObserverDrain{target: target, borrowedSamples: observerSupportsBorrowedSamples(target)}
		require.False(t, d.borrowedSamples)

		require.True(t, d.aggregate(Event{Name: "service_task", ServiceID: 3, Result: "ok", Duration: 5 * time.Millisecond}))
		d.drainAggregates()
		wave1 := target.events[0].Samples
		require.Equal(t, 5*time.Millisecond, wave1.Values[0])

		for i := 0; i < observerDurationSampleEvery; i++ {
			require.True(t, d.aggregate(Event{Name: "service_task", ServiceID: 3, Result: "ok", Duration: 17 * time.Millisecond}))
		}
		d.drainAggregates()
		require.Equal(t, 5*time.Millisecond, wave1.Values[0])
	})

	t.Run("opt_in_observer_receives_exact_samples_without_slab_alloc", func(t *testing.T) {
		target := &synchronousBorrowedObserver{}
		d := &ObserverDrain{target: target, borrowedSamples: observerSupportsBorrowedSamples(target)}
		require.True(t, d.borrowedSamples)

		// Warm up shard map and reusable drain slices.
		require.True(t, d.aggregate(Event{Name: "client_rpc", NodeID: 2, ServiceID: 9, Result: "ok", Duration: 7 * time.Millisecond}))
		d.drainAggregates()
		require.Equal(t, uint64(1), target.totalCount)
		require.Equal(t, []time.Duration{7 * time.Millisecond}, target.observedDurations)

		// Second wave delivers exact sample values synchronously.
		for i := 0; i < observerDurationSampleEvery; i++ {
			require.True(t, d.aggregate(Event{Name: "client_rpc", NodeID: 2, ServiceID: 9, Result: "ok", Duration: 19 * time.Millisecond}))
		}
		d.drainAggregates()
		require.Equal(t, uint64(1+observerDurationSampleEvery), target.totalCount)
		require.Equal(t, []time.Duration{7 * time.Millisecond, 19 * time.Millisecond}, target.observedDurations)
	})
}
