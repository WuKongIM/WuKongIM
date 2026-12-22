package engine

import (
	"errors"
	"runtime"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
)

func TestPebbleOptionsEnableBloomFiltersAtEveryLevel(t *testing.T) {
	opts := mustPebbleOptions(t, Options{})
	if len(opts.Levels) < 2 {
		t.Fatalf("Pebble levels = %d, want multiple levels", len(opts.Levels))
	}
	for level, options := range opts.Levels {
		if options.FilterPolicy == nil {
			t.Fatalf("level %d FilterPolicy = nil, want Bloom filter for negative point lookups", level)
		}
	}
}

func TestPebbleOptionsAvoidFrequentFullSSTableSyncsOnDarwin(t *testing.T) {
	opts := mustPebbleOptions(t, Options{})
	opts.EnsureDefaults()
	want := 512 << 10
	if runtime.GOOS == "darwin" {
		want = 16 << 20
	}
	if opts.BytesPerSync != want {
		t.Fatalf("BytesPerSync = %d, want %d on %s", opts.BytesPerSync, want, runtime.GOOS)
	}
}

func TestPebbleOptionsStartFourthCompactionBeforeL0WriteStop(t *testing.T) {
	opts := mustPebbleOptions(t, Options{})
	opts.EnsureDefaults()
	lower, upper := opts.CompactionConcurrencyRange()
	if lower != 1 || upper != 4 {
		t.Fatalf("CompactionConcurrencyRange = [%d,%d], want [1,4]", lower, upper)
	}
	lastL0Threshold := (upper - lower) * opts.Experimental.L0CompactionConcurrency
	if lastL0Threshold >= opts.L0StopWritesThreshold {
		t.Fatalf(
			"fourth L0 compaction threshold = %d, want below write-stop boundary %d",
			lastL0Threshold,
			opts.L0StopWritesThreshold,
		)
	}
	if lastL0Threshold != 18 {
		t.Fatalf("fourth L0 compaction threshold = %d, want 18", lastL0Threshold)
	}
}

func TestPebbleOptionsAllowDebtTriggeredFourthCompaction(t *testing.T) {
	opts := mustPebbleOptions(t, Options{})
	opts.EnsureDefaults()
	wantDebtStep := uint64(4) * opts.MemTableSize
	if opts.Experimental.CompactionDebtConcurrency != wantDebtStep {
		t.Fatalf(
			"CompactionDebtConcurrency = %d, want four memtables (%d)",
			opts.Experimental.CompactionDebtConcurrency,
			wantDebtStep,
		)
	}
}

func TestPebbleOptionsHonorExplicitCompactionDebtStep(t *testing.T) {
	const want = 128 << 20
	opts := mustPebbleOptions(t, Options{CompactionDebtConcurrencyBytes: want})
	opts.EnsureDefaults()
	if got := opts.Experimental.CompactionDebtConcurrency; got != want {
		t.Fatalf("CompactionDebtConcurrency = %d, want explicit %d", got, want)
	}
}

func TestPebbleOptionsHonorExplicitLSMSizingAndCapTargetFileSizes(t *testing.T) {
	opts := mustPebbleOptions(t, Options{
		MemTableSize:       64 << 20,
		LBaseMaxBytes:      256 << 20,
		TargetFileSizeBase: 16 << 20,
		FlushSplitBytes:    32 << 20,
	})
	opts.EnsureDefaults()
	if opts.LBaseMaxBytes != 256<<20 {
		t.Fatalf("LBaseMaxBytes = %d, want %d", opts.LBaseMaxBytes, 256<<20)
	}
	if opts.FlushSplitBytes != 32<<20 {
		t.Fatalf("FlushSplitBytes = %d, want %d", opts.FlushSplitBytes, 32<<20)
	}
	wantSizes := []int64{16 << 20, 32 << 20, 64 << 20, 128 << 20, 128 << 20, 128 << 20, 128 << 20}
	for i, want := range wantSizes {
		if opts.TargetFileSizes[i] != want {
			t.Fatalf("TargetFileSizes[%d] = %d, want %d", i, opts.TargetFileSizes[i], want)
		}
	}
}

func TestPebbleOptionsPreserveDefaultLSMSizingWhenUnset(t *testing.T) {
	opts := mustPebbleOptions(t, Options{})
	opts.EnsureDefaults()
	if opts.LBaseMaxBytes != 64<<20 {
		t.Fatalf("default LBaseMaxBytes = %d, want %d", opts.LBaseMaxBytes, 64<<20)
	}
	if opts.TargetFileSizes[0] != 2<<20 {
		t.Fatalf("default TargetFileSizes[0] = %d, want %d", opts.TargetFileSizes[0], 2<<20)
	}
}

func TestPebbleOptionsHonorExplicitBlockAndIndexBlockSizes(t *testing.T) {
	opts := mustPebbleOptions(t, Options{
		BlockSize:      32 << 10,
		IndexBlockSize: 256 << 10,
	})
	opts.EnsureDefaults()
	for level, lo := range opts.Levels {
		if lo.BlockSize != 32<<10 {
			t.Fatalf("level %d BlockSize = %d, want %d", level, lo.BlockSize, 32<<10)
		}
		if lo.IndexBlockSize != 256<<10 {
			t.Fatalf("level %d IndexBlockSize = %d, want %d", level, lo.IndexBlockSize, 256<<10)
		}
		if lo.FilterPolicy == nil {
			t.Fatalf("level %d FilterPolicy = nil, want Bloom filter preserved", level)
		}
	}
}

func TestPebbleOptionsPreserveDefaultBlockSizesWhenUnset(t *testing.T) {
	opts := mustPebbleOptions(t, Options{})
	opts.EnsureDefaults()
	for level, lo := range opts.Levels {
		if lo.BlockSize != 4096 {
			t.Fatalf("level %d default BlockSize = %d, want 4096", level, lo.BlockSize)
		}
		if lo.IndexBlockSize != 4096 {
			t.Fatalf("level %d default IndexBlockSize = %d, want 4096", level, lo.IndexBlockSize)
		}
	}
}

func TestPebbleOptionsRejectOversizedBlockSizes(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts Options
	}{
		{"block_size", Options{BlockSize: 1 << 31}},
		{"index_block_size", Options{IndexBlockSize: 1 << 31}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := pebbleOptions(tc.opts, nil); !errors.Is(err, dberrors.ErrInvalidArgument) {
				t.Fatalf("pebbleOptions(%s) err = %v, want ErrInvalidArgument", tc.name, err)
			}
		})
	}
}
