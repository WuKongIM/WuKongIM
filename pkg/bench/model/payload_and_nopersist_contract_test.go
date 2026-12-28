package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTrafficNoPersistAndPayloadModeContracts(t *testing.T) {
	if PayloadModeFixed != "fixed" {
		t.Fatalf("PayloadModeFixed = %q, want fixed", PayloadModeFixed)
	}
	if PayloadModeDeterministic != "deterministic" {
		t.Fatalf("PayloadModeDeterministic = %q, want deterministic", PayloadModeDeterministic)
	}
	if PayloadModeHighEntropy != "high_entropy" {
		t.Fatalf("PayloadModeHighEntropy = %q, want high_entropy", PayloadModeHighEntropy)
	}

	base := Scenario{
		Version: "wkbench/v1",
		Run:     RunConfig{ID: "run-1", RandomSeed: 42},
		Messages: MessagesConfig{
			Payload: PayloadConfig{SizeBytes: 1024, Mode: PayloadModeDeterministic},
			Traffic: []TrafficConfig{{Name: "t1", ChannelRef: "p1"}},
		},
	}

	encodedDefault, err := json.Marshal(base.Messages.Traffic[0])
	if err != nil {
		t.Fatalf("json.Marshal(default traffic) error = %v", err)
	}
	if strings.Contains(string(encodedDefault), "no_persist") {
		t.Fatalf("default TrafficConfig JSON must omit no_persist for backward-compatible scenario digests, got %s", encodedDefault)
	}

	baseDigest, err := DigestScenario(base)
	if err != nil {
		t.Fatalf("DigestScenario(base) error = %v", err)
	}

	transient := base
	transient.Messages.Traffic = []TrafficConfig{{Name: "t1", ChannelRef: "p1", NoPersist: true}}
	transientDigest, err := DigestScenario(transient)
	if err != nil {
		t.Fatalf("DigestScenario(transient) error = %v", err)
	}
	if transientDigest == baseDigest {
		t.Fatal("DigestScenario did not change when TrafficConfig.NoPersist became true")
	}
}
