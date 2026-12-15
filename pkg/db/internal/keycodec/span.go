package keycodec

// Span identifies an ordered half-open key range [Start, End).
type Span struct {
	// Start is the inclusive lower bound.
	Start []byte
	// End is the exclusive upper bound.
	End []byte
}

// NewPrefixSpan returns the half-open range containing all keys with prefix.
func NewPrefixSpan(prefix []byte) Span {
	return Span{Start: append([]byte(nil), prefix...), End: PrefixEnd(prefix)}
}

// PrefixEnd returns the smallest key that sorts after all keys with prefix.
func PrefixEnd(prefix []byte) []byte {
	return AppendPrefixEnd(nil, prefix)
}

// AppendPrefixEnd appends the smallest key that sorts after all keys with
// prefix into dst, avoiding heap allocations when dst has sufficient capacity.
func AppendPrefixEnd(dst, prefix []byte) []byte {
	start := len(dst)
	dst = append(dst, prefix...)
	for i := len(dst) - 1; i >= start; i-- {
		if dst[i] == 0xff {
			continue
		}
		dst[i]++
		return dst[:i+1]
	}
	return append(dst[:start], 0xff)
}
