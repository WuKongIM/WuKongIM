package sendtrace

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func TestChannelKeyFromIDParityContract(t *testing.T) {
	cases := []struct {
		id  string
		typ uint8
	}{
		{"", 1},
		{"ch", 0},
		{"", 0},
		{"u1@u2", 1},
		{"group-42", 2},
		{"agent-group-99", 12},
		{"t1/12/parent/root", 13},
		{"中文频道/with+special=chars", 255},
		{strings.Repeat("a", 96), 1},
		{strings.Repeat("b", 97), 2},
		{strings.Repeat("c", 300), 12},
	}
	for _, tc := range cases {
		var want string
		if tc.id != "" && tc.typ != 0 {
			want = fmt.Sprintf("channel/%d/%s", tc.typ, base64.RawURLEncoding.EncodeToString([]byte(tc.id)))
		}
		if got := ChannelKeyFromID(tc.id, tc.typ); got != want {
			t.Fatalf("ChannelKeyFromID(%q, %d) = %q, want %q", tc.id, tc.typ, got, want)
		}
	}
}

func BenchmarkChannelKeyFromID(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if k := ChannelKeyFromID("mixed-user-0001@mixed-user-0002", 1); len(k) == 0 {
			b.Fatal("empty key")
		}
	}
}
