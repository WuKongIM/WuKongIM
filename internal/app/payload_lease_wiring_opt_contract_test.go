package app

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	deliveryinfra "github.com/WuKongIM/WuKongIM/internal/infra/delivery"
	runtimechannelappend "github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	"github.com/WuKongIM/WuKongIM/internal/runtime/pluginhook"
	runtimewebhook "github.com/WuKongIM/WuKongIM/internal/runtime/webhook"
	sessioncase "github.com/WuKongIM/WuKongIM/internal/usecase/mqttsession"
	pluginusecase "github.com/WuKongIM/WuKongIM/internal/usecase/plugin"
	"github.com/WuKongIM/WuKongIM/pkg/plugin/pluginhost"
)

type stubLeaseAppender struct {
	supports atomic.Bool
	hold     chan struct{}
}

func (s *stubLeaseAppender) SupportsPayloadLease() bool { return s.supports.Load() }

func (s *stubLeaseAppender) AppendBatch(_ context.Context, req channelappend.AppendBatchRequest) (channelappend.AppendBatchResult, error) {
	items := make([]channelappend.AppendBatchItemResult, len(req.Messages))
	for i, m := range req.Messages {
		if s.supports.Load() && m.PayloadLease != nil && m.PayloadLease.RetainPayload() {
			lease := m.PayloadLease
			if s.hold != nil {
				go func() {
					<-s.hold
					lease.ReleasePayload()
				}()
			} else {
				lease.ReleasePayload()
			}
		}
		items[i] = channelappend.AppendBatchItemResult{
			MessageID:  m.MessageID,
			MessageSeq: uint64(i + 1),
		}
	}
	return channelappend.AppendBatchResult{Items: items}, nil
}

type appTrackingPayloadLease struct {
	refs  atomic.Int32
	freed chan struct{}
}

func newAppTrackingPayloadLease() *appTrackingPayloadLease {
	l := &appTrackingPayloadLease{freed: make(chan struct{})}
	l.refs.Store(1)
	return l
}

func (l *appTrackingPayloadLease) RetainPayload() bool {
	for {
		cur := l.refs.Load()
		if cur <= 0 {
			return false
		}
		if l.refs.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (l *appTrackingPayloadLease) ReleasePayload() {
	if l.refs.Add(-1) == 0 {
		close(l.freed)
	}
}

type staticAppPresenceResolver struct{}

func (staticAppPresenceResolver) EndpointsByTargets(_ context.Context, targets []onlinedelivery.RecipientTargetBatch) []runtimedelivery.TargetPresenceResult {
	return make([]runtimedelivery.TargetPresenceResult, len(targets))
}

type staticAppSubscriberSource struct{}

func (staticAppSubscriberSource) NextSubscriberPage(_ context.Context, _ channelappend.SubscriberPageRequest) (channelappend.SubscriberPage, error) {
	return channelappend.SubscriberPage{
		Recipients: []channelappend.Recipient{{UID: "u-recv"}},
		Done:       true,
	}, nil
}

type staticAppRecipientAuthorityResolver struct{}

func (staticAppRecipientAuthorityResolver) ResolveRecipientAuthority(_ context.Context, _ string) (runtimechannelappend.RecipientAuthorityTarget, error) {
	return runtimechannelappend.RecipientAuthorityTarget{
		HashSlot:       1,
		SlotID:         1,
		LeaderNodeID:   1,
		RouteRevision:  1,
		AuthorityEpoch: 1,
	}, nil
}

func (staticAppRecipientAuthorityResolver) ResolveRecipientAuthorities(_ context.Context, uids []string) ([]runtimechannelappend.RecipientAuthorityResult, error) {
	out := make([]runtimechannelappend.RecipientAuthorityResult, len(uids))
	for i := range uids {
		out[i] = runtimechannelappend.RecipientAuthorityResult{
			Target: runtimechannelappend.RecipientAuthorityTarget{
				HashSlot:       1,
				SlotID:         1,
				LeaderNodeID:   1,
				RouteRevision:  1,
				AuthorityEpoch: 1,
			},
		}
	}
	return out, nil
}

type staticAppMessageIDs struct{ seq atomic.Uint64 }

func (g *staticAppMessageIDs) Next() uint64 { return g.seq.Add(1) }

type staticAppInboxDir struct{}

func (staticAppInboxDir) Admit(_ context.Context, _ sessioncase.SourceChannel) error { return nil }

// TestAppPayloadLeaseWiringOptContract guards the production wiring contracts
// required for local-leader SEND and ChannelAppend RPC PayloadLease recycling:
//  1. Composed PersistAfterEnqueuer (mqttPostCommitWake + pluginPersistAfter + webhookNotify)
//     implements NonRetainingPersistAfterPayload and returns true.
//  2. Delivery Runtime wired with LocalSessionWriter + accessnode.Client +
//     onlineDeliveryOfflineObserver(pluginReceive + webhookOffline) implements
//     NonRetainingDeliveryPayloadEnqueuer and returns true.
//  3. mqttsession.InboxAppender propagates SupportsPayloadLease() from its Next appender.
//  4. End-to-end channelappend.Group releases a tracked PayloadLease ONLY once
//     BOTH quorum trailing work AND delivery.Runtime plan execution complete.
func TestAppPayloadLeaseWiringOptContract(t *testing.T) {
	socket := pluginhost.NewSocketServerWithLogger(filepath.Join(t.TempDir(), "plugin.sock"), nil)
	invoker := pluginhost.NewInvoker(socket)
	rt := pluginhost.NewRuntime(pluginhost.RuntimeOptions{Enable: true, Socket: socket, Invoker: invoker})
	plugins, err := pluginusecase.NewApp(pluginusecase.Options{
		Runtime:  pluginRuntimeAdapter{runtime: rt},
		Invoker:  invoker,
		FailOpen: true,
	})
	if err != nil {
		t.Fatalf("pluginusecase.NewApp: %v", err)
	}
	hook := pluginhook.NewWorker(pluginhook.Options{
		Usecase:        plugins,
		ReceiveUsecase: plugins,
		QueueSize:      16,
		Workers:        1,
		Timeout:        time.Second,
	})
	if err := hook.Start(context.Background()); err != nil {
		t.Fatalf("hook.Start: %v", err)
	}
	defer func() { _ = hook.Stop(context.Background()) }()

	// 1. Composed PersistAfterEnqueuer (MQTT wake + plugin + webhook).
	whRT, err := runtimewebhook.New(runtimewebhook.RuntimeOptions{
		Sender:         runtimewebhook.NewHTTPSender(runtimewebhook.HTTPSenderOptions{Addr: "http://127.0.0.1:1"}),
		QueueSize:      16,
		Workers:        1,
		RequestTimeout: time.Second,
	})
	if err != nil {
		t.Fatalf("runtimewebhook.New: %v", err)
	}
	composedPersist := composePersistAfterEnqueuers(
		mqttPostCommitWake{notify: func(string) {}},
		composePersistAfterEnqueuers(
			pluginPersistAfterEnqueuer{worker: hook, ownsClone: true},
			webhookNotifyEnqueuer{runtime: whRT},
		),
	)
	nrPersist, ok := any(composedPersist).(runtimechannelappend.NonRetainingPersistAfterPayload)
	if !ok || !nrPersist.DoesNotRetainPersistAfterPayload() {
		t.Fatalf("composed PersistAfterEnqueuer must implement NonRetainingPersistAfterPayload() == true")
	}

	// 2. Delivery Runtime with real LocalSessionWriter, accessnode.Client, and composed offline observer.
	offlineBatch := composeOfflineRecipientObservers(
		pluginReceiveObserver{worker: hook},
		webhookOfflineObserver{runtime: whRT, uidBatchSize: 16},
	)
	deliveryRT := runtimedelivery.NewRuntime(runtimedelivery.RuntimeOptions{
		LocalNodeID:               1,
		Presence:                  staticAppPresenceResolver{},
		RemoteOwnerPusher:         accessnode.NewClient(nil),
		SessionWriter:             deliveryinfra.NewLocalSessionWriter(deliveryinfra.LocalSessionWriterOptions{Online: online.NewRegistry(online.RegistryOptions{})}),
		OfflineRecipientsObserver: onlineDeliveryOfflineObserver{next: offlineBatch},
		QueueSize:                 32,
		Workers:                   1,
	})
	if err := deliveryRT.Start(context.Background()); err != nil {
		t.Fatalf("deliveryRT.Start: %v", err)
	}
	defer func() { _ = deliveryRT.Stop(context.Background()) }()

	nrDelivery, ok := any(deliveryRT).(runtimechannelappend.NonRetainingDeliveryPayloadEnqueuer)
	if !ok || !nrDelivery.ReleasesDeliveryPayloads() {
		t.Fatalf("delivery.Runtime must implement NonRetainingDeliveryPayloadEnqueuer() == true")
	}

	// 3. mqttsession.InboxAppender delegates SupportsPayloadLease() dynamically across lazy Node.Start().
	// Construct channelappend.Group while SupportsPayloadLease() is still false (matching App.New()
	// before cluster.Node.Start() builds n.channels), then flip to true before submitting.
	baseAppender := &stubLeaseAppender{hold: make(chan struct{})}
	inboxAppender, err := sessioncase.NewInboxAppender(sessioncase.InboxAppenderOptions{
		Admission: &sessioncase.InboxAdmission{},
		Directory: staticAppInboxDir{},
		Next:      baseAppender,
	})
	if err != nil {
		t.Fatalf("NewInboxAppender: %v", err)
	}
	pla, ok := any(inboxAppender).(runtimechannelappend.PayloadLeaseAppender)
	if !ok || pla.SupportsPayloadLease() {
		t.Fatalf("*mqttsession.InboxAppender must report SupportsPayloadLease() == false before start")
	}

	// Webhook-disabled production composition (MQTT wake + plugin only; offline plugin only).
	noWebhookPersist := composePersistAfterEnqueuers(
		mqttPostCommitWake{notify: func(string) {}},
		pluginPersistAfterEnqueuer{worker: hook, ownsClone: true},
	)
	if nr, ok := any(noWebhookPersist).(runtimechannelappend.NonRetainingPersistAfterPayload); !ok || !nr.DoesNotRetainPersistAfterPayload() {
		t.Fatalf("webhook-disabled PersistAfterEnqueuer must report DoesNotRetainPersistAfterPayload() == true")
	}
	noWebhookOffline := onlineDeliveryOfflineObserver{
		next: composeOfflineRecipientObservers(pluginReceiveObserver{worker: hook}, nil),
	}
	if !noWebhookOffline.ClonesOfflinePayload() {
		t.Fatalf("webhook-disabled onlineDeliveryOfflineObserver must report ClonesOfflinePayload() == true")
	}

	// 4. End-to-end channelappend.Group activates lease dynamically after lazy start and waits for
	// BOTH quorum trailing hold AND delivery plan completion.
	group := runtimechannelappend.New(runtimechannelappend.Options{
		LocalNodeID:                1,
		Appender:                   inboxAppender,
		MessageID:                  &staticAppMessageIDs{},
		Subscribers:                staticAppSubscriberSource{},
		RecipientAuthorityResolver: staticAppRecipientAuthorityResolver{},
		PersistAfterEnqueuer:       composedPersist,
		OnlineDeliveryEnqueuer:     deliveryRT,
	})
	if err := group.Start(context.Background()); err != nil {
		t.Fatalf("group.Start: %v", err)
	}
	defer func() { _ = group.Stop(context.Background()) }()

	// Simulate cluster.Node.Start() constructing default QuorumLog channels after Group creation.
	baseAppender.supports.Store(true)
	if !pla.SupportsPayloadLease() {
		t.Fatalf("*mqttsession.InboxAppender must report SupportsPayloadLease() == true after start")
	}

	lease := newAppTrackingPayloadLease()
	target := channelappend.AuthorityTarget{
		ChannelID:    channelappend.ChannelID{ID: "g-wire", Type: 2},
		ChannelKey:   "2:g-wire",
		LeaderNodeID: 1,
		Epoch:        1,
		LeaderEpoch:  1,
	}
	res := (channelAppendAuthorityLocal{group: group}).SubmitOneForAuthority(context.Background(), target, channelappend.SendBatchItem{
		Context:  context.Background(),
		Deadline: time.Now().Add(2 * time.Second),
		Command: channelappend.SendCommand{
			FromUID:      "u-send",
			ChannelID:    "g-wire",
			ChannelKey:   "2:g-wire",
			ChannelType:  2,
			ClientMsgNo:  "cmn-wire-lease-1",
			Payload:      []byte("hello-wire-lease"),
			PayloadOwned: true,
			PayloadLease: lease,
		},
	})
	if res.Err != nil || !res.PayloadNotRetained {
		t.Fatalf("SubmitOneForAuthority = %+v, want nil err and PayloadNotRetained=true", res)
	}
	// Caller releases initial ref #1 now that authority proved lease handoff.
	lease.ReleasePayload()

	// Slab must remain pinned while trailing quorum hold is still open.
	select {
	case <-lease.freed:
		t.Fatal("lease freed while quorum trailing hold still active")
	case <-time.After(30 * time.Millisecond):
	}

	// Release trailing quorum hold -> lease must drop to 0 once postCommit + delivery finish.
	close(baseAppender.hold)
	select {
	case <-lease.freed:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for PayloadLease to reach 0 after quorum + delivery finished")
	}
}
