package channelmembers

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func TestNamespacedListChannelIDExactParity(t *testing.T) {
	t.Parallel()

	cases := []ChannelKey{
		{ChannelID: "", ChannelType: 0},
		{ChannelID: "u1", ChannelType: 1},
		{ChannelID: "group-42", ChannelType: 2},
		{ChannelID: "ag/special+chars=utf8-中文", ChannelType: 12},
		{ChannelID: strings.Repeat("c", 64), ChannelType: 2},
		{ChannelID: strings.Repeat("d", 128), ChannelType: 255},
		{ChannelID: strings.Repeat("e", 300), ChannelType: 8},
	}
	for _, key := range cases {
		enc := base64.RawURLEncoding.EncodeToString([]byte(key.ChannelID))
		wantAllow := fmt.Sprintf("__wk_internal_memberlist__/allow/%d/%s", key.ChannelType, enc)
		wantDeny := fmt.Sprintf("__wk_internal_memberlist__/deny/%d/%s", key.ChannelType, enc)
		if got := AllowlistChannelID(key); got != wantAllow {
			t.Fatalf("AllowlistChannelID(%+v) = %q, want %q", key, got, wantAllow)
		}
		if got := DenylistChannelID(key); got != wantDeny {
			t.Fatalf("DenylistChannelID(%+v) = %q, want %q", key, got, wantDeny)
		}
		wantTemp := fmt.Sprintf("__wk_internal_memberlist__/temp/8/%s", enc)
		if got := TempListChannelID(key.ChannelID); got != wantTemp {
			t.Fatalf("TempListChannelID(%q) = %q, want %q", key.ChannelID, got, wantTemp)
		}
	}
}

func BenchmarkDenylistChannelID(b *testing.B) {
	key := ChannelKey{ChannelID: "bench-user-0042", ChannelType: 1}
	b.ReportAllocs()
	var sink string
	for i := 0; i < b.N; i++ {
		sink = DenylistChannelID(key)
	}
	if len(sink) == 0 {
		b.Fatal("empty")
	}
}
