package rowcodec

import "testing"

func TestScannerStringMatch(t *testing.T) {
	var w Writer
	_ = w.String(1, "group_000123")
	_ = w.String(2, "")
	_ = w.Uint64(3, 42)
	payload := w.Bytes()

	s := BorrowedScanner(payload)
	if !s.Next() || s.ColumnID() != 1 {
		t.Fatalf("expected col 1")
	}
	got, err := s.StringMatch("group_000123")
	if err != nil || got != "group_000123" {
		t.Fatalf("StringMatch(same) = (%q, %v)", got, err)
	}
	gotDiff, err := s.StringMatch("other")
	if err != nil || gotDiff != "group_000123" {
		t.Fatalf("StringMatch(diff) = (%q, %v)", gotDiff, err)
	}

	if !s.Next() || s.ColumnID() != 2 {
		t.Fatalf("expected col 2")
	}
	gotEmpty, err := s.StringMatch("nonempty")
	if err != nil || gotEmpty != "" {
		t.Fatalf("StringMatch(empty) = (%q, %v)", gotEmpty, err)
	}

	if !s.Next() || s.ColumnID() != 3 {
		t.Fatalf("expected col 3")
	}
	if _, err := s.StringMatch("x"); err == nil {
		t.Fatal("expected type mismatch error on uint64 column")
	}
}
