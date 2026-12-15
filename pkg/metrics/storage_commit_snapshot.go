package metrics

import (
	"sync"
	"sync/atomic"

	"github.com/golang/protobuf/proto"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// storageCommitBatchSnapshot keeps the batch-size and stage histograms on one
// observation cut. Its private registry contains only these four families;
// the lock never spans the main registry, downstream consumers or HTTP encoding.
type storageCommitBatchSnapshot struct {
	mu          sync.Mutex
	registry    *prometheus.Registry
	descriptors map[string]*prometheus.Desc
}

func newStorageCommitBatchSnapshot(histograms map[string]*prometheus.HistogramVec) *storageCommitBatchSnapshot {
	s := &storageCommitBatchSnapshot{
		registry:    prometheus.NewRegistry(),
		descriptors: make(map[string]*prometheus.Desc, len(histograms)),
	}
	for name, histogram := range histograms {
		// Each HistogramVec describes one family without materializing a series.
		descriptor := make(chan *prometheus.Desc, 1)
		histogram.Describe(descriptor)
		s.descriptors[name] = <-descriptor
		s.registry.MustRegister(histogram)
	}
	return s
}

func (s *storageCommitBatchSnapshot) Describe(ch chan<- *prometheus.Desc) {
	for _, descriptor := range s.descriptors {
		ch <- descriptor
	}
}

func (s *storageCommitBatchSnapshot) Collect(ch chan<- prometheus.Metric) {
	s.mu.Lock()
	// Gather calls each histogram's Write while observations are excluded.
	// Sending live HistogramVec metrics under this lock would not suffice:
	// the outer registry calls Write after Collect returns and the lock is gone.
	families, err := s.registry.Gather()
	s.mu.Unlock()
	if err != nil {
		for _, descriptor := range s.descriptors {
			ch <- prometheus.NewInvalidMetric(descriptor, err)
			return
		}
	}
	for _, family := range families {
		desc := s.descriptors[family.GetName()]
		for _, metric := range family.Metric {
			ch <- newStorageCommitBatchMetric(desc, metric)
		}
	}
}

// storageCommitBatchMetric wraps a freshly gathered per-scrape DTO. The first
// Write transfers the single-use DTO directly without reflection proto.Clone;
// any repeat Write on the same instance clones defensively.
type storageCommitBatchMetric struct {
	descriptor *prometheus.Desc
	snapshot   *dto.Metric
	consumed   atomic.Bool
}

func newStorageCommitBatchMetric(descriptor *prometheus.Desc, snapshot *dto.Metric) *storageCommitBatchMetric {
	return &storageCommitBatchMetric{descriptor: descriptor, snapshot: snapshot}
}

func (m *storageCommitBatchMetric) Desc() *prometheus.Desc { return m.descriptor }

func (m *storageCommitBatchMetric) Write(out *dto.Metric) error {
	if m.consumed.CompareAndSwap(false, true) {
		*out = *m.snapshot
		return nil
	}
	*out = *proto.Clone(m.snapshot).(*dto.Metric)
	return nil
}
