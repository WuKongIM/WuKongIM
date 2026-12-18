package message

import (
	"bytes"
	"fmt"
	"reflect"
	"testing"
)

func TestCommitCoordinatorConfigDoesNotExposeNoSync(t *testing.T) {
	if _, ok := reflect.TypeOf(CommitCoordinatorConfig{}).FieldByName("NoSync"); ok {
		t.Fatal("CommitCoordinatorConfig exposes NoSync, want durable sync fixed on")
	}
}

func TestAppendValidationSeenAllocatesIdempotencyMapOnlyWhenNeeded(t *testing.T) {
	seen := newAppendValidationSeen(2)
	if seen.idempotencyKeys != nil {
		t.Fatal("new append validation state allocated idempotency map before seeing an idempotency key")
	}
	if duplicate := seen.rememberMessageID(1); duplicate {
		t.Fatal("first message ID marked duplicate")
	}
	if seen.idempotencyKeys != nil {
		t.Fatal("message ID validation allocated idempotency map")
	}
	if duplicate := seen.rememberIdempotencyKey(IdempotencyKey{FromUID: "u1", ClientMsgNo: "c1"}); duplicate {
		t.Fatal("first idempotency key marked duplicate")
	}
	if seen.idempotencyKeys != nil {
		t.Fatal("first idempotency key allocated idempotency map")
	}
	if duplicate := seen.rememberIdempotencyKey(IdempotencyKey{FromUID: "u1", ClientMsgNo: "c1"}); !duplicate {
		t.Fatal("duplicate first idempotency key was not detected")
	}
	if seen.idempotencyKeys != nil {
		t.Fatal("duplicate first idempotency key allocated idempotency map")
	}
	for i := 2; i <= len(seen.inlineIdempKeys); i++ {
		key := IdempotencyKey{FromUID: "u1", ClientMsgNo: fmt.Sprintf("c%d", i)}
		if duplicate := seen.rememberIdempotencyKey(key); duplicate {
			t.Fatalf("inline idempotency key %d marked duplicate", i)
		}
		if seen.idempotencyKeys != nil {
			t.Fatalf("inline idempotency key %d allocated idempotency map prematurely", i)
		}
		if duplicate := seen.rememberIdempotencyKey(key); !duplicate {
			t.Fatalf("duplicate inline idempotency key %d was not detected", i)
		}
	}
	spill := IdempotencyKey{FromUID: "u2", ClientMsgNo: "spill"}
	if duplicate := seen.rememberIdempotencyKey(spill); duplicate {
		t.Fatal("spill idempotency key marked duplicate")
	}
	if seen.idempotencyKeys == nil {
		t.Fatal("spilling past inline idempotency capacity did not allocate idempotency map")
	}
	if duplicate := seen.rememberIdempotencyKey(spill); !duplicate {
		t.Fatal("duplicate spill idempotency key was not detected after map spill")
	}
	if duplicate := seen.rememberIdempotencyKey(IdempotencyKey{FromUID: "u1", ClientMsgNo: "c1"}); !duplicate {
		t.Fatal("inline key lost after spilling to idempotency map")
	}
}

func TestIdempotencyIndexValueDirectCodecMatchesEncoder(t *testing.T) {
	row := normalizeMessageRow(messageRow{
		MessageSeq:        3,
		MessageID:         73,
		ClientMsgNo:       "same",
		FromUID:           "u1",
		ChannelID:         "ch",
		ChannelType:       1,
		Payload:           []byte("payload"),
		ServerTimestampMS: 99,
	})
	value := make([]byte, idempotencyIndexValueLen)
	if err := writeIdempotencyIndexValue(value, row); err != nil {
		t.Fatalf("writeIdempotencyIndexValue(): %v", err)
	}

	want, err := encodeIdempotencyIndexValue(row)
	if err != nil {
		t.Fatalf("encodeIdempotencyIndexValue(): %v", err)
	}
	if !bytes.Equal(value, want) {
		t.Fatalf("direct idempotency index value = %x, want %x", value, want)
	}
}

func TestMessageIDIndexValueDirectCodecMatchesEncoder(t *testing.T) {
	value := make([]byte, messageIDIndexValueLen)
	writeMessageIDIndexValue(value, 42)

	want := encodeMessageIDIndexValue(42)
	if !bytes.Equal(value, want) {
		t.Fatalf("direct message ID index value = %x, want %x", value, want)
	}
}
