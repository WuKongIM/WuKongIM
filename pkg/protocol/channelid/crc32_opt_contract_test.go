package channelid

import (
	"hash/crc32"
	"strings"
	"testing"
)

func TestCRC32StringExactParityWithStdlib(t *testing.T) {
	t.Parallel()

	inputs := []string{
		"",
		"a",
		"u1",
		"user-000123",
		strings.Repeat("x", 63),
		strings.Repeat("x", 64),
		strings.Repeat("x", 65),
		strings.Repeat("ab", 128),
		"用户-αβγ-🚀-12345",
		"\x00\x01\xff\xfehello",
	}
	for _, s := range inputs {
		got := crc32String(s)
		want := crc32.ChecksumIEEE([]byte(s))
		if got != want {
			t.Fatalf("crc32String(%q) = %#x, want %#x", s, got, want)
		}
	}
}

func BenchmarkNormalizePersonChannelHot(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		got, err := NormalizePersonChannel("bench-user-0001", "bench-user-0002")
		if err != nil || got == "" {
			b.Fatal(err)
		}
	}
}

func BenchmarkCRC32String(b *testing.B) {
	b.ReportAllocs()
	var sink uint32
	for i := 0; i < b.N; i++ {
		sink ^= crc32String("bench-user-0001")
	}
	if sink == 123456789 && b.N == -1 {
		b.Fatal("unreachable")
	}
}
