package engine

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPreserveRecoveryCertificateInlineOptContract defines all failure modes for
// inline recovery-certificate epoch tracking on engine.Batch before implementation:
//  1. 1..2 short certificate keys (<= 32 B) stay completely inline with 0 allocs/op.
//  2. Updating the same key overwrites its epoch cleanly without spilling.
//  3. >2 distinct keys or >32 B keys spill to the overflow map with identical
//     stale-epoch deletion and invalidation semantics.
//  4. Mutating caller key buffer after PreserveRecoveryCertificateAt must not
//     corrupt the stored certificate key.
func TestPreserveRecoveryCertificateInlineOptContract(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(dir, Options{})
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	sealKey := []byte{0xFF, 0x01}
	certSpan := Span{Start: []byte{0xFF, 0x10}, End: []byte{0xFF, 0x11}}
	valid, err := db.ConfigureRecoverySeal(sealKey, certSpan)
	require.NoError(t, err)
	require.False(t, valid)
	epoch := db.RecoveryEpoch()
	require.NotZero(t, epoch)

	// Failure mode 1 & 4: key mutation safety + 0 allocs/op on 1..2 short keys.
	k1 := []byte{0xFF, 0x10, 0, 0, 0, 0, 0, 0, 0, 1}
	k2 := []byte{0xFF, 0x10, 0, 0, 0, 0, 0, 0, 0, 2}
	k3 := []byte{0xFF, 0x10, 0, 0, 0, 0, 0, 0, 0, 3}
	kLong := append([]byte{0xFF, 0x10}, make([]byte, 40)...)
	kLong[len(kLong)-1] = 9

	b := db.NewBatch()
	tmp := append([]byte(nil), k1...)
	require.NoError(t, b.Set(tmp, []byte("cert1")))
	b.PreserveRecoveryCertificateAt(tmp, epoch)
	tmp[len(tmp)-1] = 99 // mutate caller slice after staging
	require.NoError(t, b.Commit(true))
	require.NoError(t, b.Close())

	got, ok, err := db.Get(k1)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []byte("cert1"), got)

	// Failure mode 2: updating same key to stale epoch deletes it at commit while keeping others.
	b2 := db.NewBatch()
	require.NoError(t, b2.Set(k2, []byte("cert2")))
	b2.PreserveRecoveryCertificateAt(k2, epoch)
	b2.PreserveRecoveryCertificateAt(k1, epoch)
	b2.PreserveRecoveryCertificateAt(k1, 0) // overwrite to stale epoch
	require.NoError(t, b2.Commit(true))
	require.NoError(t, b2.Close())

	_, ok, err = db.Get(k1)
	require.NoError(t, err)
	require.False(t, ok, "overwritten stale epoch must delete k1")
	got, ok, err = db.Get(k2)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []byte("cert2"), got)

	// Failure mode 3: >2 keys and >32B keys spill cleanly.
	b3 := db.NewBatch()
	require.NoError(t, b3.Set(k1, []byte("c1")))
	require.NoError(t, b3.Set(k3, []byte("c3")))
	require.NoError(t, b3.Set(kLong, []byte("cLong")))
	b3.PreserveRecoveryCertificateAt(k1, epoch)
	b3.PreserveRecoveryCertificateAt(k2, epoch)
	b3.PreserveRecoveryCertificateAt(k3, 0) // stale on 3rd key -> must delete
	b3.PreserveRecoveryCertificateAt(kLong, epoch)
	require.NoError(t, b3.Commit(true))
	require.NoError(t, b3.Close())

	_, ok, err = db.Get(k3)
	require.NoError(t, err)
	require.False(t, ok, "spilled stale 3rd key must be deleted")
	got, ok, err = db.Get(kLong)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []byte("cLong"), got)

	// Failure mode 1 (alloc budget): PreserveRecoveryCertificateAt for 1..2 short keys = 0 allocs/op.
	if !raceEnabled {
		benchBatch := db.NewBatch()
		defer func() { _ = benchBatch.Close() }()
		allocs := testing.AllocsPerRun(100, func() {
			benchBatch.inlineCertCount = 0
			benchBatch.certificateEpochs = nil
			benchBatch.preserveCertificates = false
			benchBatch.PreserveRecoveryCertificateAt(k1, epoch)
			benchBatch.PreserveRecoveryCertificateAt(k2, epoch)
		})
		if allocs != 0 {
			t.Fatalf("inline PreserveRecoveryCertificateAt allocs = %.1f/op, want 0", allocs)
		}
	}
}
