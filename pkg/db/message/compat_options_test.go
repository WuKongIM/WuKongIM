package message

import (
	"testing"
	"time"
)

func TestCommitCoordinatorUsesMeasuredBatchingDefault(t *testing.T) {
	got := effectiveCommitCoordinatorConfig(CommitCoordinatorConfig{}).FlushWindow
	want := 500 * time.Microsecond
	if got != want {
		t.Fatalf("default commit coordinator flush window = %s, want %s", got, want)
	}
}

func TestMessageEngineOptionsUseLargerMemTable(t *testing.T) {
	const wantMemTable = 64 << 20
	const wantCompactionDebtStep = 128 << 20
	const wantLBaseMaxBytes = 256 << 20
	const wantTargetFileSizeBase = 16 << 20
	const wantFlushSplitBytes = 32 << 20
	opts := messageEngineOptions(nil)
	if got := opts.MemTableSize; got != wantMemTable {
		t.Fatalf("message MemTableSize = %d, want %d", got, wantMemTable)
	}
	if got := opts.CompactionDebtConcurrencyBytes; got != wantCompactionDebtStep {
		t.Fatalf("message CompactionDebtConcurrencyBytes = %d, want %d", got, wantCompactionDebtStep)
	}
	if got := opts.LBaseMaxBytes; got != wantLBaseMaxBytes {
		t.Fatalf("message LBaseMaxBytes = %d, want %d", got, wantLBaseMaxBytes)
	}
	if got := opts.TargetFileSizeBase; got != wantTargetFileSizeBase {
		t.Fatalf("message TargetFileSizeBase = %d, want %d", got, wantTargetFileSizeBase)
	}
	if got := opts.FlushSplitBytes; got != wantFlushSplitBytes {
		t.Fatalf("message FlushSplitBytes = %d, want %d", got, wantFlushSplitBytes)
	}
}
