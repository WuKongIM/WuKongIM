package planner

import (
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/bench/model"
)

func TestBuildValidatesPayloadMode(t *testing.T) {
	workers := []model.Worker{{ID: "w1", Addr: "http://127.0.0.1:19090", Weight: 1, InsecureControl: true}}
	makeScenario := func(mode string) model.Scenario {
		return model.Scenario{
			Version: "wkbench/v1",
			Run:     model.RunConfig{ID: "mode-test"},
			Online:  model.OnlineConfig{TotalUsers: 4},
			Channels: model.ChannelsConfig{
				Profiles: []model.ChannelProfile{{Name: "p1", ChannelType: model.ChannelTypePerson, Count: 2}},
			},
			Messages: model.MessagesConfig{
				Payload: model.PayloadConfig{SizeBytes: 1024, Mode: mode},
				Traffic: []model.TrafficConfig{{Name: "t1", ChannelRef: "p1", RatePerChannel: model.Rate{PerSecond: 1}}},
			},
		}
	}

	for _, valid := range []string{"", model.PayloadModeFixed, model.PayloadModeDeterministic, model.PayloadModeHighEntropy} {
		if _, err := Build(makeScenario(valid), workers); err != nil {
			t.Fatalf("Build(mode=%q) unexpected error: %v", valid, err)
		}
	}

	for _, invalid := range []string{"random", "high-entropy", "zeros"} {
		_, err := Build(makeScenario(invalid), workers)
		if err == nil || !strings.Contains(err.Error(), "messages.payload.mode") {
			t.Fatalf("Build(mode=%q) error = %v, want messages.payload.mode validation error", invalid, err)
		}
	}
}
