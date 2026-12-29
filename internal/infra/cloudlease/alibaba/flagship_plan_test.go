package alibaba

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/usecase/cloudlease"
)

func flagshipHeterogeneousPlan(now time.Time) cloudlease.Plan {
	serviceCompute := cloudlease.ComputePlan{
		VCPUs: 16, MemoryBytes: 64 << 30, Architecture: "x86_64",
		BillingModel: "postpaid", AllowBurstable: false,
	}
	loadCompute := cloudlease.ComputePlan{
		VCPUs: 32, MemoryBytes: 64 << 30, Architecture: "x86_64",
		BillingModel: "postpaid", AllowBurstable: false,
	}
	systemPL1 := cloudlease.DiskPlan{
		Role: "system", CountPerHost: 1, SizeBytes: 40 << 30, Class: "essd", PerformanceLevel: "PL1",
	}
	expiresAt := now.Add(6 * time.Hour)
	return cloudlease.Plan{
		Schema: cloudlease.PlanSchemaV1, LeaseID: "lease-flagship-1", RequestID: "req-flagship-1",
		Provider: ProviderName, Region: RegionHangzhou, Repository: "WuKongIM/WuKongIM", Operator: "tester",
		ExpiresAt: expiresAt,
		Budget:    cloudlease.Budget{Currency: "CNY", LimitMicros: 500_000_000, CommittedMicros: 0},
		Network: cloudlease.NetworkPlan{
			Isolated: true, SingleZone: true, ConservativePublicEgressBytes: 4 << 30,
			InitialAccess: []cloudlease.AccessGrant{{
				ID: "public-ssh", TargetRole: "load", Protocol: cloudlease.ProtocolTCP,
				PortFrom: 22, PortTo: 22, SourcePrefix: netip.MustParsePrefix("0.0.0.0/0"), Until: expiresAt,
			}},
		},
		HostGroups: []cloudlease.HostGroupPlan{
			{
				Role: "service", Count: 3, Compute: serviceCompute, SystemDisk: systemPL1,
				DataDisks: []cloudlease.DiskPlan{{
					Role: "data", CountPerHost: 1, SizeBytes: 1024 << 30, Class: "essd", PerformanceLevel: "PL2",
				}},
			},
			{
				Role: "load", Count: 1, Compute: loadCompute, SystemDisk: systemPL1,
				DataDisks: []cloudlease.DiskPlan{{
					Role: "data", CountPerHost: 1, SizeBytes: 200 << 30, Class: "essd", PerformanceLevel: "PL1",
				}},
				PublicIPv4: true, InternetEgress: true, PeakBandwidthMbps: 50,
			},
		},
	}
}

func flagshipReadAPI() *fakeReadAPI {
	img := []Image{{
		ID:           "ubuntu_24_04_x64_20G_alibase_20261222.vhd",
		CreationTime: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC),
		Official:     true, CloudInit: true, Architecture: "x86_64",
	}}
	return &fakeReadAPI{
		accountHash: "sha256:account",
		zones: []Zone{
			{ID: "cn-hangzhou-b", SupportsESSD: true},
			{ID: "cn-hangzhou-i", SupportsESSD: true},
		},
		instanceTypes: []InstanceType{
			{ID: "ecs.u2a-c1m4.4xlarge", Architecture: "x86_64", VCPUs: 16, MemoryBytes: 64 << 30, FamilyLevel: "EnterpriseLevel"},
			{ID: "ecs.g8i.4xlarge", Architecture: "x86_64", VCPUs: 16, MemoryBytes: 64 << 30, FamilyLevel: "EnterpriseLevel"},
			{ID: "ecs.u2a-c1m2.8xlarge", Architecture: "x86_64", VCPUs: 32, MemoryBytes: 64 << 30, FamilyLevel: "EnterpriseLevel"},
		},
		images: map[string][]Image{
			"ecs.u2a-c1m4.4xlarge": img,
			"ecs.g8i.4xlarge":      img,
			"ecs.u2a-c1m2.8xlarge": img,
		},
		availability: map[string]Availability{
			offerKey("cn-hangzhou-b", "ecs.u2a-c1m4.4xlarge"): {Instance: true, SystemESSDPL0: true, DataESSDPL0: true},
			offerKey("cn-hangzhou-b", "ecs.g8i.4xlarge"):      {Instance: true, SystemESSDPL0: true, DataESSDPL0: true},
			offerKey("cn-hangzhou-b", "ecs.u2a-c1m2.8xlarge"): {Instance: true, SystemESSDPL0: true, DataESSDPL0: true},
			offerKey("cn-hangzhou-i", "ecs.u2a-c1m4.4xlarge"): {Instance: true, SystemESSDPL0: true, DataESSDPL0: true},
			offerKey("cn-hangzhou-i", "ecs.g8i.4xlarge"):      {Instance: true, SystemESSDPL0: true, DataESSDPL0: true},
			// Zone i lacks 32C64G load capacity.
			offerKey("cn-hangzhou-i", "ecs.u2a-c1m2.8xlarge"): {Instance: false, InstanceReason: availabilityWithoutStock, SystemESSDPL0: true, DataESSDPL0: true},
		},
		quotas: map[string]VCPUQuota{
			"cn-hangzhou-b": {Limit: 128, Used: 16}, // 112 free >= 80 required (3*16 + 32)
			"cn-hangzhou-i": {Limit: 128, Used: 16},
		},
		eipQuota: EIPQuota{Limit: 20, Used: 0},
		hostPrices: map[string]int64{
			priceKey("cn-hangzhou-b", "ecs.u2a-c1m4.4xlarge", 1024): 6_000_000,
			priceKey("cn-hangzhou-b", "ecs.g8i.4xlarge", 1024):      7_500_000,
			priceKey("cn-hangzhou-b", "ecs.u2a-c1m2.8xlarge", 200):  8_000_000,
			priceKey("cn-hangzhou-i", "ecs.u2a-c1m4.4xlarge", 1024): 5_000_000,
			priceKey("cn-hangzhou-i", "ecs.g8i.4xlarge", 1024):      5_500_000,
			priceKey("cn-hangzhou-i", "ecs.u2a-c1m2.8xlarge", 200):  7_000_000,
		},
		eipPrice: Price{Currency: "CNY", UnitCostMicros: 800_000},
	}
}

func TestFlagshipDiskPerformanceLevelsRejectOutOfRangeOrUnsupportedTiers(t *testing.T) {
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		mutate func(*cloudlease.Plan)
	}{
		{
			name: "unsupported PL3 rejected",
			mutate: func(p *cloudlease.Plan) {
				p.HostGroups[0].DataDisks[0].PerformanceLevel = "PL3"
			},
		},
		{
			name: "blank performance level rejected",
			mutate: func(p *cloudlease.Plan) {
				p.HostGroups[0].DataDisks[0].PerformanceLevel = ""
			},
		},
		{
			name: "PL2 below 461 GiB rejected",
			mutate: func(p *cloudlease.Plan) {
				p.HostGroups[0].DataDisks[0].PerformanceLevel = "PL2"
				p.HostGroups[0].DataDisks[0].SizeBytes = 460 << 30
			},
		},
		{
			name: "PL1 below 20 GiB rejected",
			mutate: func(p *cloudlease.Plan) {
				p.HostGroups[1].DataDisks[0].PerformanceLevel = "PL1"
				p.HostGroups[1].DataDisks[0].SizeBytes = 19 << 30
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := flagshipReadAPI()
			provider := New(api, Options{Now: func() time.Time { return now }})
			controller := cloudlease.NewController(provider, func() time.Time { return now })
			plan := flagshipHeterogeneousPlan(now)
			tc.mutate(&plan)
			if _, err := controller.Quote(context.Background(), plan); !errors.Is(err, ErrUnsupportedPlan) {
				t.Fatalf("Quote() error = %v, want ErrUnsupportedPlan", err)
			}
		})
	}
}

func TestFlagshipHeterogeneousComputeAndPL2QuoteAndLifecycleAcquire(t *testing.T) {
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	api := flagshipReadAPI()
	lifecycleAPI := newLifecycleAPIStub()
	provider := NewLifecycle(api, lifecycleAPI, Options{Now: func() time.Time { return now }})
	controller := cloudlease.NewController(provider, func() time.Time { return now })
	plan := flagshipHeterogeneousPlan(now)

	quote, err := controller.Quote(context.Background(), plan)
	if err != nil {
		t.Fatalf("Quote() error = %v", err)
	}
	// cn-hangzhou-i is cheaper for service, but lacks 32C64G load stock, so Quote MUST pick cn-hangzhou-b.
	if quote.Zone != "cn-hangzhou-b" {
		t.Fatalf("Quote().Zone = %q, want cn-hangzhou-b (only zone with both 16C64G and 32C64G stock)", quote.Zone)
	}
	if got := quote.Selection["service_instance_type"]; got != "ecs.u2a-c1m4.4xlarge" {
		t.Fatalf("service_instance_type = %q, want ecs.u2a-c1m4.4xlarge", got)
	}
	if got := quote.Selection["load_instance_type"]; got != "ecs.u2a-c1m2.8xlarge" {
		t.Fatalf("load_instance_type = %q, want ecs.u2a-c1m2.8xlarge", got)
	}
	if got := quote.Selection["service_data_disk"]; got != "cloud_essd:PL2:1024GiB" {
		t.Fatalf("service_data_disk = %q, want cloud_essd:PL2:1024GiB", got)
	}
	if got := quote.Selection["load_data_disk"]; got != "cloud_essd:PL1:200GiB" {
		t.Fatalf("load_data_disk = %q, want cloud_essd:PL1:200GiB", got)
	}
	if got := quote.Selection["system_disk"]; got != "cloud_essd:PL1:40GiB" {
		t.Fatalf("system_disk = %q, want cloud_essd:PL1:40GiB", got)
	}

	// Verify exact disk levels were passed to PriceRequest.
	sawPL2Price := false
	sawPL1DataPrice := false
	for _, pr := range api.priceRequests {
		if pr.Kind == PriceKindHost && pr.DataDiskLevel == "PL2" && pr.SystemDiskLevel == "PL1" && pr.DataDiskGiB == 1024 {
			sawPL2Price = true
		}
		if pr.Kind == PriceKindHost && pr.DataDiskLevel == "PL1" && pr.SystemDiskLevel == "PL1" && pr.DataDiskGiB == 200 {
			sawPL1DataPrice = true
		}
	}
	if !sawPL2Price || !sawPL1DataPrice {
		t.Fatalf("expected exact PL2 and PL1 PriceRequests, got %#v", api.priceRequests)
	}

	// Acquire must provision exact per-role instance types and disk performance levels.
	receipt, err := controller.AcquireWithBootstrap(context.Background(), plan, quote, lifecycleBootstrap(t))
	if err != nil {
		t.Fatalf("AcquireWithBootstrap() error = %v", err)
	}
	if receipt.State != cloudlease.StateActive || len(lifecycleAPI.hostRequests) != 4 {
		t.Fatalf("Acquire receipt state=%s hosts=%d, want active and 4 hosts", receipt.State, len(lifecycleAPI.hostRequests))
	}
	for i := 0; i < 3; i++ {
		hr := lifecycleAPI.hostRequests[i]
		if hr.Role != "service" || hr.InstanceType != "ecs.u2a-c1m4.4xlarge" ||
			hr.SystemDiskLevel != "PL1" || hr.DataDiskLevel != "PL2" || hr.DataDiskGiB != 1024 {
			t.Fatalf("service hostRequest[%d] = %#v", i, hr)
		}
	}
	loadReq := lifecycleAPI.hostRequests[3]
	if loadReq.Role != "load" || loadReq.InstanceType != "ecs.u2a-c1m2.8xlarge" ||
		loadReq.SystemDiskLevel != "PL1" || loadReq.DataDiskLevel != "PL1" || loadReq.DataDiskGiB != 200 {
		t.Fatalf("load hostRequest = %#v", loadReq)
	}
}

func TestFlagshipHeterogeneousVCPUQuotaSumsAcrossDistinctGroups(t *testing.T) {
	now := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	api := flagshipReadAPI()
	// Required vCPUs = 3*16 + 1*32 = 80. Provide only 79 free vCPUs (would wrongly pass if computed as 4*16=64).
	api.quotas["cn-hangzhou-b"] = VCPUQuota{Limit: 95, Used: 16}
	api.quotas["cn-hangzhou-i"] = VCPUQuota{Limit: 95, Used: 16}

	provider := New(api, Options{Now: func() time.Time { return now }})
	controller := cloudlease.NewController(provider, func() time.Time { return now })
	_, err := controller.Quote(context.Background(), flagshipHeterogeneousPlan(now))
	if !errors.Is(err, cloudlease.ErrQuotaUnavailable) {
		t.Fatalf("Quote() error = %v, want ErrQuotaUnavailable when 79 < 80 vCPUs available", err)
	}
}

func TestValidCreatedDiskRequiresExactRequestedPerformanceLevel(t *testing.T) {
	disk := createdDiskJSON{
		DiskID:           "d-1",
		InstanceID:       "i-1",
		Category:         providerDiskESSD,
		PerformanceLevel: "PL0",
		Size:             1024,
	}
	if validCreatedDiskWithLevel(disk, "i-1", 1024, "PL2") {
		t.Fatal("validCreatedDiskWithLevel accepted PL0 disk when PL2 was requested")
	}
	disk.PerformanceLevel = "PL2"
	if !validCreatedDiskWithLevel(disk, "i-1", 1024, "PL2") {
		t.Fatal("validCreatedDiskWithLevel rejected exact matching PL2 disk")
	}
}
