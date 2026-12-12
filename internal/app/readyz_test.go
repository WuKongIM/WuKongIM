package app

import (
	"context"
	"errors"
	"testing"
	"time"

	clusterpkg "github.com/WuKongIM/WuKongIM/pkg/cluster"
)

type readyzTestCluster struct{}

func (readyzTestCluster) Start(context.Context) error { return nil }
func (readyzTestCluster) Stop(context.Context) error  { return nil }

func (readyzTestCluster) Snapshot() clusterpkg.Snapshot {
	return clusterpkg.Snapshot{
		RoutesReady:   true,
		SlotsReady:    true,
		ChannelsReady: true,
		HashSlotCount: 256,
		SlotCount:     256,
	}
}

func (readyzTestCluster) RouteHashSlot(hashSlot uint16) (clusterpkg.Route, error) {
	return clusterpkg.Route{HashSlot: hashSlot, Leader: 1}, nil
}

func (readyzTestCluster) ProbeWriteReady(context.Context) error { return nil }

type readyzBlockingGateway struct {
	startEntered chan struct{}
	releaseStart chan struct{}
	stopEntered  chan struct{}
	releaseStop  chan struct{}
	startErr     error
}

func (g *readyzBlockingGateway) Start() error {
	if g.startEntered != nil {
		close(g.startEntered)
	}
	if g.releaseStart != nil {
		<-g.releaseStart
	}
	return g.startErr
}

func (g *readyzBlockingGateway) Stop() error {
	if g.stopEntered != nil {
		close(g.stopEntered)
	}
	if g.releaseStop != nil {
		<-g.releaseStop
	}
	return nil
}

func callReadyzBounded(t *testing.T, app *App) (bool, map[string]any) {
	t.Helper()
	type result struct {
		ready bool
		body  any
	}
	done := make(chan result, 1)
	go func() {
		ready, body := app.readyzReport(context.Background())
		done <- result{ready: ready, body: body}
	}()
	select {
	case res := <-done:
		body, ok := res.body.(map[string]any)
		if !ok {
			t.Fatalf("readyz body type = %T, want map[string]any", res.body)
		}
		return res.ready, body
	case <-time.After(time.Second):
		t.Fatal("readyzReport blocked instead of returning immediately")
		return false, nil
	}
}

func TestReadyzRequiresGatewayStartedBeforeReturningReady(t *testing.T) {
	gw := &readyzBlockingGateway{
		startEntered: make(chan struct{}),
		releaseStart: make(chan struct{}),
		stopEntered:  make(chan struct{}),
		releaseStop:  make(chan struct{}),
	}
	app, err := newTestApp(t, Config{}, WithCluster(readyzTestCluster{}), WithGateway(gw))
	if err != nil {
		t.Fatalf("newTestApp() error = %v", err)
	}

	// Failure mode 1: before Start, write-ready cluster alone must not make /readyz pass.
	ready, body := callReadyzBounded(t, app)
	if ready {
		t.Fatalf("readyz before Start = true body=%#v, want false", body)
	}
	if got := body["reason"]; got != "gateway not ready" {
		t.Fatalf("readyz before Start reason = %v, want gateway not ready", got)
	}

	// Failure mode 2: while Start holds lifecycleMu inside gateway.Start(),
	// /readyz must neither block nor report ready.
	startDone := make(chan error, 1)
	go func() {
		startDone <- app.Start(context.Background())
	}()
	select {
	case <-gw.startEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("gateway.Start() was not entered")
	}

	ready, body = callReadyzBounded(t, app)
	if ready {
		t.Fatalf("readyz during gateway.Start() = true body=%#v, want false", body)
	}
	if got := body["reason"]; got != "gateway not ready" {
		t.Fatalf("readyz during gateway.Start() reason = %v, want gateway not ready", got)
	}

	close(gw.releaseStart)
	select {
	case err := <-startDone:
		if err != nil {
			t.Fatalf("Start() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Start() did not complete after releasing gateway")
	}

	// Success case: once gateway.Start() finishes, /readyz reports ready.
	ready, body = callReadyzBounded(t, app)
	if !ready {
		t.Fatalf("readyz after Start = false body=%#v, want true", body)
	}

	// Failure mode 3: while Stop holds lifecycleMu draining/stopping gateway,
	// /readyz must immediately return not ready without blocking.
	stopDone := make(chan error, 1)
	go func() {
		stopDone <- app.Stop(context.Background())
	}()
	select {
	case <-gw.stopEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("gateway.Stop() was not entered")
	}

	ready, body = callReadyzBounded(t, app)
	if ready {
		t.Fatalf("readyz during Stop = true body=%#v, want false", body)
	}
	if got := body["reason"]; got != "gateway not ready" {
		t.Fatalf("readyz during Stop reason = %v, want gateway not ready", got)
	}

	close(gw.releaseStop)
	select {
	case err := <-stopDone:
		if err != nil {
			t.Fatalf("Stop() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stop() did not complete after releasing gateway")
	}

	// Failure mode 4: after Stop finishes, /readyz stays not ready.
	ready, body = callReadyzBounded(t, app)
	if ready {
		t.Fatalf("readyz after Stop = true body=%#v, want false", body)
	}
}

func TestReadyzRemainsNotReadyWhenGatewayStartFails(t *testing.T) {
	wantErr := errors.New("listener bind failed")
	gw := &readyzBlockingGateway{startErr: wantErr}
	app, err := newTestApp(t, Config{}, WithCluster(readyzTestCluster{}), WithGateway(gw))
	if err != nil {
		t.Fatalf("newTestApp() error = %v", err)
	}

	if err := app.Start(context.Background()); !errors.Is(err, wantErr) {
		t.Fatalf("Start() error = %v, want %v", err, wantErr)
	}
	ready, body := callReadyzBounded(t, app)
	if ready {
		t.Fatalf("readyz after failed gateway.Start() = true body=%#v, want false", body)
	}
	if got := body["reason"]; got != "gateway not ready" {
		t.Fatalf("readyz reason = %v, want gateway not ready", got)
	}
}

func TestReadyzAllowsGatewaylessAppWhenClusterWriteReady(t *testing.T) {
	app, err := newTestApp(t, Config{}, WithCluster(readyzTestCluster{}), WithGateway(nil))
	if err != nil {
		t.Fatalf("newTestApp() error = %v", err)
	}
	ready, body := callReadyzBounded(t, app)
	if !ready {
		t.Fatalf("readyz without gateway = false body=%#v, want true", body)
	}
}
