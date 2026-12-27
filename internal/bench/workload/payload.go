package workload

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/WuKongIM/WuKongIM/pkg/bench/model"
)

// buildBenchPayload constructs a deterministic benchmark payload starting with
// base. Legacy deterministic mode repeats a compact token; high_entropy mode
// fills remaining bytes with a deterministic incompressible SHA-256 keystream
// derived from base so storage engines cannot distort write amplification via
// payload compression.
func buildBenchPayload(base, clientMsgPrefix string, messageIndex, sizeBytes int, mode string) []byte {
	if sizeBytes <= 0 {
		return []byte(base)
	}
	if len(base) >= sizeBytes {
		return []byte(base[:sizeBytes])
	}
	payload := make([]byte, 0, sizeBytes)
	payload = append(payload, base...)

	if strings.TrimSpace(mode) == model.PayloadModeHighEntropy {
		seed := sha256.Sum256([]byte(base))
		var counterBuf [sha256.Size + 8]byte
		copy(counterBuf[:sha256.Size], seed[:])
		var blockIdx uint64
		for len(payload) < sizeBytes {
			binary.LittleEndian.PutUint64(counterBuf[sha256.Size:], blockIdx)
			block := sha256.Sum256(counterBuf[:])
			remaining := sizeBytes - len(payload)
			if remaining >= len(block) {
				payload = append(payload, block[:]...)
			} else {
				payload = append(payload, block[:remaining]...)
			}
			blockIdx++
		}
		return payload
	}

	fill := fmt.Sprintf("|%s|%d|", clientMsgPrefix, messageIndex)
	for len(payload) < sizeBytes {
		remaining := sizeBytes - len(payload)
		if remaining >= len(fill) {
			payload = append(payload, fill...)
			continue
		}
		payload = append(payload, fill[:remaining]...)
	}
	return payload
}
