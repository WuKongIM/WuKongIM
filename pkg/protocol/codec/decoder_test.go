package codec

import (
	"math"
	"strings"
	"testing"
)

func TestDecoder_Int16(t *testing.T) {
	// v, err := Int16(bytes.NewBuffer([]byte{0x92, 0xba}))
	// if err != nil {
	// 	panic(err)
	// }
	// fmt.Println(uint16(v))
}

func TestDecoder_Bytes_InvalidLength(t *testing.T) {
	d := NewDecoder([]byte{0x01, 0x02, 0x03})
	if _, err := d.Uint8(); err != nil {
		t.Fatalf("unexpected error advancing offset: %v", err)
	}

	if _, err := d.Bytes(-1); err == nil || !strings.Contains(err.Error(), "size is less than 0, size: -1") {
		t.Fatalf("expected negative size error, got %v", err)
	}

	if _, err := d.Bytes(math.MaxInt); err == nil || !strings.Contains(err.Error(), "Decoder couldn't read expect bytes") || strings.Contains(err.Error(), "-") {
		t.Fatalf("expected non-overflowing bounds error, got %v", err)
	}

	b, err := d.Bytes(2)
	if err != nil {
		t.Fatalf("unexpected error reading remaining bytes: %v", err)
	}
	if len(b) != 2 || b[0] != 0x02 || b[1] != 0x03 {
		t.Fatalf("unexpected bytes: %v", b)
	}
}
