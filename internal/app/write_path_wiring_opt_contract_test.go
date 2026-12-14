package app

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	clusterinfra "github.com/WuKongIM/WuKongIM/internal/infra/cluster"
	runtimeappend "github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
)

// TestWritePathOptimizationWiringContract verifies that the production wiring
// interfaces between channelappend, delivery.Runtime, and cluster.ChannelAppender
// remain satisfied so zero-allocation fast paths stay active in internal/app.
func TestWritePathOptimizationWiringContract(t *testing.T) {
	rt := runtimedelivery.NewRuntime(runtimedelivery.RuntimeOptions{LocalNodeID: 1})
	var enq runtimeappend.OnlineDeliveryEnqueuer = rt
	rel, ok := enq.(runtimeappend.ReleasingDeliveryEnqueuer)
	if !ok || !rel.ReleasesDeliveryPlans() {
		t.Fatalf("production *delivery.Runtime must satisfy ReleasingDeliveryEnqueuer with ReleasesDeliveryPlans()==true")
	}

	var appender runtimeappend.Appender = clusterinfra.NewChannelAppender(nil)
	type appenderInto interface {
		AppendBatchInto(context.Context, channelappend.AppendBatchRequest, []channelappend.AppendBatchItemResult) (channelappend.AppendBatchResult, error)
	}
	if _, ok := appender.(appenderInto); !ok {
		t.Fatalf("production *cluster.ChannelAppender must satisfy AppendBatchInto fast path")
	}
}
