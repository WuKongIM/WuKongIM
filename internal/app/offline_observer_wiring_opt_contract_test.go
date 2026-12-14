package app

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
)

type optContractCustomRetainingObserver struct{}

func (optContractCustomRetainingObserver) ObserveOfflineRecipients(context.Context, channelappend.OfflineRecipientsEvent) {
}

// TestOfflineObserverNonRetainingContract verifies that production offline
// observer compositions advertise ClonesOfflineRecipientUIDs() == true while
// unknown custom observers stay conservative (false) so tests retaining slices
// are never aliased.
func TestOfflineObserverNonRetainingContract(t *testing.T) {
	check := func(name string, obs runtimedelivery.OfflineRecipientsObserver, want bool) {
		t.Helper()
		nr, ok := obs.(runtimedelivery.NonRetainingOfflineRecipientsObserver)
		if !ok {
			if want {
				t.Fatalf("%s does not implement NonRetainingOfflineRecipientsObserver", name)
			}
			return
		}
		if got := nr.ClonesOfflineRecipientUIDs(); got != want {
			t.Fatalf("%s ClonesOfflineRecipientUIDs() = %v, want %v", name, got, want)
		}
	}

	check("plugin_only", onlineDeliveryOfflineObserver{next: composeOfflineRecipientObservers(pluginReceiveObserver{}, nil)}, true)
	check("webhook_only", onlineDeliveryOfflineObserver{next: composeOfflineRecipientObservers(nil, webhookOfflineObserver{})}, true)
	check("composed_plugin_and_webhook", onlineDeliveryOfflineObserver{next: composeOfflineRecipientObservers(pluginReceiveObserver{}, webhookOfflineObserver{})}, true)
	check("custom_retaining", onlineDeliveryOfflineObserver{next: optContractCustomRetainingObserver{}}, false)
}
