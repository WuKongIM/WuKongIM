package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	accessapi "github.com/WuKongIM/WuKongIM/internal/access/api"
	managementusecase "github.com/WuKongIM/WuKongIM/internal/usecase/management"
)

func TestManagerServerServesEmbeddedWebAppWithoutMaskingAPIRoutes(t *testing.T) {
	srv := authenticatedManagerHandler(t, Options{})

	web := httptest.NewRecorder()
	srv.ServeHTTP(web, httptest.NewRequest(http.MethodGet, "/cluster/nodes", nil))
	if web.Code != http.StatusOK {
		t.Fatalf("web status = %d, want %d; body=%s", web.Code, http.StatusOK, web.Body.String())
	}
	if !bytes.Contains(web.Body.Bytes(), []byte(`<div id="root"></div>`)) {
		t.Fatalf("web body does not contain the manager app root: %s", web.Body.String())
	}

	api := httptest.NewRecorder()
	srv.ServeHTTP(api, httptest.NewRequest(http.MethodGet, "/manager/runtime/workqueues", nil))
	if api.Code != http.StatusServiceUnavailable {
		t.Fatalf("API status = %d, want %d; body=%s", api.Code, http.StatusServiceUnavailable, api.Body.String())
	}
	if !jsonEqual(api.Body.String(), `{"error":"service_unavailable","message":"top snapshot provider is not configured"}`) {
		t.Fatalf("API body = %s, want manager JSON error", api.Body.String())
	}
}

func TestManagerLoginIssuesJWTForAuthorizedUser(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.node",
				Actions:  []string{"r"},
			}},
		}}),
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/manager/login", bytes.NewBufferString(`{"username":"admin","password":"secret"}`))
	req.Header.Set("Content-Type", "application/json")

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var body loginResponseBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if body.Username != "admin" || body.TokenType != "Bearer" || body.AccessToken == "" {
		t.Fatalf("login body = %+v, want username, bearer token", body)
	}
	if body.ExpiresIn != int64(time.Hour/time.Second) {
		t.Fatalf("expires_in = %d, want %d", body.ExpiresIn, int64(time.Hour/time.Second))
	}
	if time.Until(body.ExpiresAt) <= 0 {
		t.Fatalf("expires_at = %s, want future timestamp", body.ExpiresAt)
	}
	if len(body.Permissions) != 1 || body.Permissions[0].Resource != "cluster.node" || len(body.Permissions[0].Actions) != 1 || body.Permissions[0].Actions[0] != "r" {
		t.Fatalf("permissions = %#v, want copied grants", body.Permissions)
	}

	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("Unmarshal raw() error = %v", err)
	}
	if _, ok := raw["token"]; ok {
		t.Fatalf("legacy token field present in response: %s", rec.Body.String())
	}
}

func TestManagerLoginRejectsInvalidCredentials(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin",
			Password: "secret",
		}}),
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/manager/login", bytes.NewBufferString(`{"username":"admin","password":"bad"}`))
	req.Header.Set("Content-Type", "application/json")

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	if !jsonEqual(rec.Body.String(), `{"error":"invalid_credentials","message":"invalid credentials"}`) {
		t.Fatalf("body = %q, want invalid credentials error", rec.Body.String())
	}
}

func TestManagerLoginRouteDisabledWhenAuthOff(t *testing.T) {
	srv := New(Options{})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/manager/login", bytes.NewBufferString(`{"username":"admin","password":"secret"}`))
	req.Header.Set("Content-Type", "application/json")

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
}

func TestManagerNodesReturnsReadOnlyInventory(t *testing.T) {
	generatedAt := time.Date(2026, 6, 16, 10, 0, 0, 0, time.UTC)
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.node",
				Actions:  []string{"r"},
			}},
		}}),
		Management: managerNodesStub{
			nodes: managementusecase.NodeList{
				GeneratedAt:        generatedAt,
				ControllerLeaderID: 1,
				Items: []managementusecase.Node{{
					NodeID:          1,
					Version:         "v3.0.0-beta.7",
					Name:            "node-1",
					Addr:            "127.0.0.1:7011",
					Status:          "alive",
					LastHeartbeatAt: generatedAt,
					IsLocal:         true,
					CapacityWeight:  1,
					Membership: managementusecase.NodeMembership{
						Role:        "data",
						JoinState:   "active",
						Schedulable: true,
					},
					Health: managementusecase.NodeHealth{
						Status:                  "alive",
						LastHeartbeatAt:         generatedAt,
						Fresh:                   true,
						Freshness:               "fresh",
						RuntimeReady:            true,
						ReportAgeMS:             4000,
						ReportTTLMS:             30000,
						ObservedControlRevision: 12,
						ObservedSlotRevision:    21,
						ErrorCode:               "runtime_starting",
					},
					Controller: managementusecase.NodeController{
						Role:       "leader",
						Voter:      true,
						LeaderID:   1,
						RaftHealth: "unknown",
					},
					Slots: managementusecase.NodeSlotSummary{
						ReplicaCount: 2,
						LeaderCount:  1,
					},
					ChannelRuntime: managementusecase.NodeChannelRuntimeSummary{
						ActiveTotal:    5,
						ActiveLeader:   2,
						ActiveFollower: 3,
					},
					Runtime: managementusecase.NodeRuntimeSummary{
						NodeID:  1,
						Unknown: true,
					},
					Actions: managementusecase.NodeActions{
						CanOnboard:                true,
						CanMoveSlotsIn:            true,
						CanMoveSlotsOut:           true,
						CanPromoteControllerVoter: true,
					},
				}},
			},
		},
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "admin"))

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !jsonEqual(rec.Body.String(), `{
		"generated_at": "2026-06-16T10:00:00Z",
		"controller_leader_id": 1,
		"total": 1,
		"items": [{
			"node_id": 1,
			"version": "v3.0.0-beta.7",
			"name": "node-1",
			"addr": "127.0.0.1:7011",
			"status": "alive",
			"last_heartbeat_at": "2026-06-16T10:00:00Z",
			"is_local": true,
			"capacity_weight": 1,
			"membership": {
				"role": "data",
				"join_state": "active",
				"schedulable": true
			},
			"health": {
				"status": "alive",
				"last_heartbeat_at": "2026-06-16T10:00:00Z",
				"fresh": true,
				"freshness": "fresh",
				"runtime_ready": true,
				"report_age_ms": 4000,
				"report_ttl_ms": 30000,
				"observed_control_revision": 12,
				"observed_slot_revision": 21,
				"error_code": "runtime_starting"
			},
			"controller": {
				"role": "leader",
				"voter": true,
				"leader_id": 1,
				"raft_health": "unknown",
				"first_index": 0,
				"applied_index": 0,
				"snapshot_index": 0
			},
			"slot_stats": {
				"count": 2,
				"leader_count": 1
			},
			"slots": {
				"replica_count": 2,
				"leader_count": 1,
				"follower_count": 0,
				"quorum_lost_count": 0,
				"unreported_count": 0
			},
			"channel_runtime": {
				"active_total": 5,
				"active_leader": 2,
				"active_follower": 3,
				"unknown": false
			},
			"runtime": {
				"node_id": 1,
				"active_online": 0,
				"closing_online": 0,
				"total_online": 0,
				"gateway_sessions": 0,
				"pending_activations": 0,
				"sessions_by_listener": {},
				"accepting_new_sessions": false,
				"draining": false,
				"unknown": true
			},
			"actions": {
					"can_drain": false,
					"can_resume": false,
					"can_scale_in": false,
					"can_onboard": true,
					"can_move_slots_in": true,
					"can_move_slots_out": true,
					"can_promote_controller_voter": true
				}
			}]
	}`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestManagerNodeReturnsExactInventoryItem(t *testing.T) {
	generatedAt := time.Date(2026, 6, 16, 10, 0, 0, 0, time.UTC)
	srv := authenticatedManagerHandler(t, Options{
		Management: managerNodesStub{nodes: managementusecase.NodeList{
			GeneratedAt: generatedAt,
			Items: []managementusecase.Node{{
				NodeID: 2,
				Name:   "node-2",
				Slots: managementusecase.NodeSlotSummary{
					HostedIDs:     []uint32{1, 7},
					LeaderIDs:     []uint32{7},
					ReplicaCount:  2,
					LeaderCount:   1,
					FollowerCount: 1,
				},
			}},
		}},
	})

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manager/nodes/2", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if !jsonEqual(rec.Body.String(), `{
		"node_id": 2,
		"version": "",
		"name": "node-2",
		"addr": "",
		"status": "",
		"last_heartbeat_at": "0001-01-01T00:00:00Z",
		"is_local": false,
		"capacity_weight": 0,
		"membership": {"role":"","join_state":"","schedulable":false},
		"health": {"status":"","last_heartbeat_at":"0001-01-01T00:00:00Z","fresh":false,"freshness":"","runtime_ready":false,"report_age_ms":0,"report_ttl_ms":0,"observed_control_revision":0,"observed_slot_revision":0},
		"controller": {"role":"","voter":false,"leader_id":0,"raft_health":"","first_index":0,"applied_index":0,"snapshot_index":0},
		"slot_stats": {"count":2,"leader_count":1},
		"slots": {"hosted_ids":[1,7],"leader_ids":[7],"replica_count":2,"leader_count":1,"follower_count":1,"quorum_lost_count":0,"unreported_count":0},
		"channel_runtime": {"active_total":0,"active_leader":0,"active_follower":0,"unknown":false},
		"runtime": {"node_id":0,"active_online":0,"closing_online":0,"total_online":0,"gateway_sessions":0,"pending_activations":0,"sessions_by_listener":{},"accepting_new_sessions":false,"draining":false,"unknown":false},
		"actions": {"can_drain":false,"can_resume":false,"can_scale_in":false,"can_onboard":false,"can_move_slots_in":false,"can_move_slots_out":false,"can_promote_controller_voter":false}
	}`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestManagerNodeRejectsInvalidOrMissingNode(t *testing.T) {
	srv := authenticatedManagerHandler(t, Options{Management: managerNodesStub{nodes: managementusecase.NodeList{
		Items: []managementusecase.Node{{NodeID: 2}},
	}}})

	for _, tc := range []struct {
		path string
		want int
	}{
		{path: "/manager/nodes/not-a-number", want: http.StatusBadRequest},
		{path: "/manager/nodes/3", want: http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.want {
			t.Fatalf("%s status = %d, want %d; body=%s", tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestManagerNodesRequiresNodeReadPermission(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "viewer",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.slot",
				Actions:  []string{"r"},
			}},
		}}),
		Management: managerNodesStub{},
	})

	missing := httptest.NewRecorder()
	srv.Engine().ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/manager/nodes", nil))
	if missing.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want %d", missing.Code, http.StatusUnauthorized)
	}

	denied := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "viewer"))
	srv.Engine().ServeHTTP(denied, req)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("denied status = %d, want %d", denied.Code, http.StatusForbidden)
	}
}

func TestManagerRuntimeWorkqueuesReturnsLocalTopPressure(t *testing.T) {
	generatedAt := time.Date(2026, 6, 16, 10, 0, 0, 0, time.UTC)
	provider := &managerTopStub{snapshot: accessapi.TopSnapshot{
		GeneratedAt:   generatedAt,
		WindowSeconds: 10,
		Scope:         "local_node",
		Node: accessapi.TopNodeSnapshot{
			ID:    1,
			Name:  "node-1",
			Ready: true,
		},
		Pressure: &accessapi.TopPressure{
			OverallLevel: "degraded",
			Top: []accessapi.TopPressureItem{{
				Component:            "gateway",
				Pool:                 "async_send",
				Queue:                "send",
				Priority:             "none",
				Level:                "degraded",
				Score:                0.82,
				Depth:                82,
				Capacity:             100,
				WaitP99MS:            12.4,
				TaskP99MS:            20.5,
				AdmissionErrorPerSec: 0.3,
				Hint:                 "queue depth is approaching capacity",
			}},
		},
		Sources: accessapi.TopSources{
			Collector: accessapi.TopSourceStatus{Available: true, SampleCount: 10},
			Metrics:   accessapi.TopMetricsSource{Enabled: false, Required: false},
		},
	}}
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.node",
				Actions:  []string{"r"},
			}},
		}}),
		Top: provider,
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/runtime/workqueues", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "admin"))

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if provider.query.View != accessapi.TopViewRuntime {
		t.Fatalf("provider query view = %q, want %q", provider.query.View, accessapi.TopViewRuntime)
	}
	if provider.query.Window != 10*time.Second {
		t.Fatalf("provider query window = %s, want 10s", provider.query.Window)
	}
	if provider.query.Limit != 100 {
		t.Fatalf("provider query limit = %d, want 100", provider.query.Limit)
	}
	if !jsonEqual(rec.Body.String(), `{
		"generated_at": "2026-06-16T10:00:00Z",
		"window_seconds": 10,
		"scope": {"view":"local_node","node_id":1,"node_name":"node-1","ready":true},
		"summary": {
			"overall_level":"degraded",
			"total":1,
			"ok":0,
			"busy":0,
			"degraded":1,
			"critical":0,
			"hottest":{"component":"gateway","pool":"async_send","queue":"send","priority":"none","level":"degraded","score":0.82}
		},
		"items":[{
			"component":"gateway","pool":"async_send","queue":"send","priority":"none","level":"degraded","score":0.82,
			"depth":82,"capacity":100,"inflight":0,"workers":0,
			"wait_p99_ms":12.4,"task_p99_ms":20.5,"admission_error_per_sec":0.3,
			"hint":"queue depth is approaching capacity"
		}],
		"sources":{"collector":{"available":true,"sample_count":10},"metrics":{"enabled":false,"required":false},"notes":[]}
	}`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestManagerRuntimeWorkqueuesPreservesProviderLabels(t *testing.T) {
	response := mapRuntimeWorkqueuesSnapshot(accessapi.TopSnapshot{
		Pressure: &accessapi.TopPressure{
			OverallLevel: "busy",
			Top: []accessapi.TopPressureItem{
				{
					Component: "transport",
					Pool:      "slot propose",
					Queue:     "inflight",
					Priority:  "none",
					Level:     "busy",
					Score:     0.7,
				},
				{
					Component: "slot",
					Pool:      "scheduler",
					Queue:     "scheduler",
					Priority:  "none",
					Level:     "ok",
				},
			},
		},
	}, 10*time.Second)

	if got, want := response.Items[0].Pool, "slot propose"; got != want {
		t.Fatalf("pool = %q, want %q", got, want)
	}
	if got, want := response.Items[0].Queue, "inflight"; got != want {
		t.Fatalf("queue = %q, want %q", got, want)
	}
	if response.Summary.Hottest == nil || response.Summary.Hottest.Pool != "slot propose" || response.Summary.Hottest.Queue != "inflight" {
		t.Fatalf("hottest = %#v, want provider pool and queue labels", response.Summary.Hottest)
	}
}

func TestManagerRuntimeWorkqueuesMapsUnavailableSources(t *testing.T) {
	srv := authenticatedManagerHandler(t, Options{})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/runtime/workqueues", nil)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	if !jsonEqual(rec.Body.String(), `{"error":"service_unavailable","message":"top snapshot provider is not configured"}`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestManagerRuntimeWorkqueuesMapsWarmingUp(t *testing.T) {
	srv := authenticatedManagerHandler(t, Options{Top: &managerTopStub{err: accessapi.ErrTopWarmingUp}})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/runtime/workqueues", nil)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	if !jsonEqual(rec.Body.String(), `{"error":"service_unavailable","message":"top collector warming up"}`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestManagerRuntimeWorkqueuesRejectsInvalidWindow(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "invalid duration", url: "/manager/runtime/workqueues?window=soon"},
		{name: "below minimum", url: "/manager/runtime/workqueues?window=1s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := authenticatedManagerHandler(t, Options{Top: &managerTopStub{}})

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.url, nil)

			srv.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
			}
			if !jsonEqual(rec.Body.String(), `{"error":"invalid_request","message":"window invalid"}`) {
				t.Fatalf("body = %s", rec.Body.String())
			}
		})
	}
}

func TestManagerRuntimeWorkqueuesRejectsInvalidLimit(t *testing.T) {
	tests := []struct {
		name string
		url  string
	}{
		{name: "invalid integer", url: "/manager/runtime/workqueues?limit=many"},
		{name: "zero", url: "/manager/runtime/workqueues?limit=0"},
		{name: "negative", url: "/manager/runtime/workqueues?limit=-1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := authenticatedManagerHandler(t, Options{Top: &managerTopStub{}})

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.url, nil)

			srv.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
			}
			if !jsonEqual(rec.Body.String(), `{"error":"invalid_request","message":"limit invalid"}`) {
				t.Fatalf("body = %s", rec.Body.String())
			}
		})
	}
}

func TestManagerRuntimeWorkqueuesPassesCustomWindow(t *testing.T) {
	provider := &managerTopStub{}
	srv := authenticatedManagerHandler(t, Options{Top: provider})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/runtime/workqueues?window=30s", nil)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if provider.query.View != accessapi.TopViewRuntime {
		t.Fatalf("provider query view = %q, want %q", provider.query.View, accessapi.TopViewRuntime)
	}
	if provider.query.Window != 30*time.Second {
		t.Fatalf("provider query window = %s, want 30s", provider.query.Window)
	}
	if provider.query.Limit != 100 {
		t.Fatalf("provider query limit = %d, want 100", provider.query.Limit)
	}
}

func TestManagerRuntimeWorkqueuesParsesNodeID(t *testing.T) {
	provider := &managerTopStub{snapshot: accessapi.TopSnapshot{
		GeneratedAt:   time.Date(2026, 6, 16, 10, 0, 0, 0, time.UTC),
		WindowSeconds: 10,
		Scope:         "local_node",
		Node:          accessapi.TopNodeSnapshot{ID: 2, Name: "node-2", Ready: true},
		Sources: accessapi.TopSources{
			Collector: accessapi.TopSourceStatus{Available: true, SampleCount: 10},
			Metrics:   accessapi.TopMetricsSource{Enabled: false, Required: false},
		},
	}}
	srv := authenticatedManagerHandler(t, Options{Top: provider})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/runtime/workqueues?window=30s&node_id=2", nil)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if provider.query.NodeID != 2 {
		t.Fatalf("provider query NodeID = %d, want 2", provider.query.NodeID)
	}
}

func TestManagerRuntimeWorkqueuesRejectsInvalidNodeID(t *testing.T) {
	srv := authenticatedManagerHandler(t, Options{Top: &managerTopStub{}})

	for _, path := range []string{
		"/manager/runtime/workqueues?node_id=bad",
		"/manager/runtime/workqueues?node_id=0",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)

		srv.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want %d; body=%s", path, rec.Code, http.StatusBadRequest, rec.Body.String())
		}
		if !jsonEqual(rec.Body.String(), `{"error":"invalid_request","message":"invalid node_id"}`) {
			t.Fatalf("%s body = %s, want invalid node_id", path, rec.Body.String())
		}
	}
}

func TestManagerRuntimeWorkqueuesClampsLargeLimit(t *testing.T) {
	provider := &managerTopStub{}
	srv := authenticatedManagerHandler(t, Options{Top: provider})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/runtime/workqueues?limit=250", nil)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if provider.query.View != accessapi.TopViewRuntime {
		t.Fatalf("provider query view = %q, want %q", provider.query.View, accessapi.TopViewRuntime)
	}
	if provider.query.Window != 10*time.Second {
		t.Fatalf("provider query window = %s, want 10s", provider.query.Window)
	}
	if provider.query.Limit != 200 {
		t.Fatalf("provider query limit = %d, want 200", provider.query.Limit)
	}
}

func TestManagerRuntimeWorkqueuesRequiresNodeReadPermission(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "viewer",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.slot",
				Actions:  []string{"r"},
			}},
		}}),
		Top: &managerTopStub{},
	})

	denied := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/runtime/workqueues", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "viewer"))
	srv.Engine().ServeHTTP(denied, req)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("denied status = %d, want %d", denied.Code, http.StatusForbidden)
	}
}

func TestManagerRealtimeMonitorReturnsUnifiedPayload(t *testing.T) {
	generatedAt := time.Date(2026, 6, 18, 10, 0, 0, 0, time.UTC)
	provider := &managerMonitorStub{response: RealtimeMonitorResponse{
		Status:        RealtimeMonitorStatusReady,
		GeneratedAt:   generatedAt,
		WindowSeconds: 900,
		StepSeconds:   20,
		Scope: RealtimeMonitorScope{
			View:   RealtimeMonitorScopeUnified,
			NodeID: 1,
		},
		Sources: RealtimeMonitorSources{
			Prometheus: RealtimeMonitorPrometheusSource{
				Enabled: true,
				BaseURL: "http://127.0.0.1:9090",
				QueryMS: 18,
			},
			ControlSnapshot: RealtimeMonitorSource{
				Enabled: true,
				QueryMS: 1,
			},
		},
		Categories: []RealtimeMonitorCategory{{
			Key:   RealtimeMonitorCategoryCommon,
			Count: 2,
		}, {
			Key:   RealtimeMonitorCategoryGateway,
			Count: 1,
		}, {
			Key:   RealtimeMonitorCategoryInternal,
			Count: 1,
		}},
		Snapshot: []RealtimeMonitorSnapshotEntry{},
		Cards: []RealtimeMonitorCard{{
			Key:       "sendRate",
			Category:  RealtimeMonitorCategoryGateway,
			Stage:     RealtimeMonitorStageSendEntry,
			Source:    RealtimeMonitorSourcePrometheus,
			Tone:      RealtimeMonitorToneNormal,
			Unit:      "msg/s",
			Value:     12.5,
			Available: true,
			Series: []RealtimeMonitorPoint{{
				Timestamp: 1781767200000,
				Value:     12.5,
			}},
			Stats: []RealtimeMonitorStat{{
				Key:   "avg",
				Value: 12.5,
				Unit:  "msg/s",
			}},
		}, {
			Key:       "rpcSuccessRate",
			Category:  RealtimeMonitorCategoryInternal,
			Stage:     RealtimeMonitorStageInternalNetwork,
			Source:    RealtimeMonitorSourcePrometheus,
			Tone:      RealtimeMonitorToneNormal,
			Unit:      "%",
			Value:     99.96,
			Available: true,
			Series: []RealtimeMonitorPoint{{
				Timestamp: 1781767200000,
				Value:     99.96,
			}},
			Stats: []RealtimeMonitorStat{},
		}},
	}}
	srv := authenticatedManagerHandler(t, Options{RealtimeMonitor: provider})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/realtime-monitor?window=15m&step=20s&category=internal", nil)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if provider.query.Window != 15*time.Minute || provider.query.Step != 20*time.Second {
		t.Fatalf("provider query = %#v, want 15m/20s", provider.query)
	}
	if provider.query.Category != RealtimeMonitorCategoryInternal {
		t.Fatalf("provider query category = %q, want %q", provider.query.Category, RealtimeMonitorCategoryInternal)
	}
	if !jsonEqual(rec.Body.String(), `{
		"status":"ready",
		"generated_at":"2026-06-18T10:00:00Z",
		"window_seconds":900,
		"step_seconds":20,
		"scope":{"view":"realtime_monitor","node_id":1},
		"sources":{
			"prometheus":{"enabled":true,"base_url":"http://127.0.0.1:9090","query_ms":18,"error":""},
			"control_snapshot":{"enabled":true,"query_ms":1,"error":""}
		},
		"categories":[
			{"key":"common","count":2},
			{"key":"gateway","count":1},
			{"key":"internal","count":1}
		],
		"snapshot":[],
		"cards":[
			{"key":"sendRate","category":"gateway","stage":"sendEntry","source":"prometheus","tone":"normal","unit":"msg/s","value":12.5,"series":[{"timestamp":1781767200000,"value":12.5}],"stats":[{"key":"avg","value":12.5,"unit":"msg/s"}],"available":true,"error":""},
			{"key":"rpcSuccessRate","category":"internal","stage":"internalNetwork","source":"prometheus","tone":"normal","unit":"%","value":99.96,"series":[{"timestamp":1781767200000,"value":99.96}],"stats":[],"available":true,"error":""}
		]
	}`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestManagerRealtimeMonitorParsesNodeID(t *testing.T) {
	provider := &managerMonitorStub{response: RealtimeMonitorResponse{
		Status:        RealtimeMonitorStatusReady,
		GeneratedAt:   time.Date(2026, 6, 18, 10, 0, 0, 0, time.UTC),
		WindowSeconds: 900,
		StepSeconds:   20,
		Scope:         RealtimeMonitorScope{View: RealtimeMonitorScopeUnified, NodeID: 2},
		Snapshot:      []RealtimeMonitorSnapshotEntry{},
		Cards:         []RealtimeMonitorCard{},
	}}
	srv := authenticatedManagerHandler(t, Options{RealtimeMonitor: provider})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/realtime-monitor?window=15m&node_id=2", nil)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if provider.query.NodeID != 2 {
		t.Fatalf("provider query NodeID = %d, want 2", provider.query.NodeID)
	}
}

func TestManagerRealtimeMonitorDefaultsToCommonCategory(t *testing.T) {
	provider := &managerMonitorStub{response: RealtimeMonitorResponse{
		Status:        RealtimeMonitorStatusReady,
		GeneratedAt:   time.Date(2026, 6, 18, 10, 0, 0, 0, time.UTC),
		WindowSeconds: 900,
		StepSeconds:   20,
		Scope:         RealtimeMonitorScope{View: RealtimeMonitorScopeUnified},
		Snapshot:      []RealtimeMonitorSnapshotEntry{},
		Cards:         []RealtimeMonitorCard{},
	}}
	srv := authenticatedManagerHandler(t, Options{RealtimeMonitor: provider})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/realtime-monitor", nil)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if provider.query.Category != "common" {
		t.Fatalf("provider query category = %q, want common", provider.query.Category)
	}
}

func TestManagerRealtimeMonitorParsesDatabaseCategory(t *testing.T) {
	provider := &managerMonitorStub{response: RealtimeMonitorResponse{
		Status:        RealtimeMonitorStatusReady,
		GeneratedAt:   time.Date(2026, 6, 18, 10, 0, 0, 0, time.UTC),
		WindowSeconds: 900,
		StepSeconds:   20,
		Scope:         RealtimeMonitorScope{View: RealtimeMonitorScopeUnified},
		Snapshot:      []RealtimeMonitorSnapshotEntry{},
		Cards:         []RealtimeMonitorCard{},
	}}
	srv := authenticatedManagerHandler(t, Options{RealtimeMonitor: provider})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/realtime-monitor?category=database", nil)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if provider.query.Category != RealtimeMonitorCategoryDatabase {
		t.Fatalf("provider query category = %q, want %q", provider.query.Category, RealtimeMonitorCategoryDatabase)
	}
}

func TestManagerRealtimeMonitorRejectsInvalidQuery(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want string
	}{
		{name: "invalid window", url: "/manager/realtime-monitor?window=soon", want: "window invalid"},
		{name: "unsupported window", url: "/manager/realtime-monitor?window=2h", want: "window invalid"},
		{name: "invalid step", url: "/manager/realtime-monitor?step=soon", want: "step invalid"},
		{name: "too small step", url: "/manager/realtime-monitor?step=1s", want: "step invalid"},
		{name: "invalid node id", url: "/manager/realtime-monitor?node_id=bad", want: "invalid node_id"},
		{name: "zero node id", url: "/manager/realtime-monitor?node_id=0", want: "invalid node_id"},
		{name: "all category removed", url: "/manager/realtime-monitor?category=all", want: "category invalid"},
		{name: "invalid category", url: "/manager/realtime-monitor?category=business", want: "category invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := authenticatedManagerHandler(t, Options{RealtimeMonitor: &managerMonitorStub{}})

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.url, nil)

			srv.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
			}
			if !jsonEqual(rec.Body.String(), `{"error":"invalid_request","message":"`+tt.want+`"}`) {
				t.Fatalf("body = %s", rec.Body.String())
			}
		})
	}
}

func TestManagerRealtimeMonitorRequiresNodeReadPermission(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "viewer",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.slot",
				Actions:  []string{"r"},
			}},
		}}),
		RealtimeMonitor: &managerMonitorStub{},
	})

	denied := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/realtime-monitor", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "viewer"))
	srv.Engine().ServeHTTP(denied, req)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("denied status = %d, want %d", denied.Code, http.StatusForbidden)
	}
}

func TestManagerRealtimeMonitorRemovesOldRoutes(t *testing.T) {
	provider := &managerMonitorStub{}
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{
			{
				Username: "node-reader",
				Password: "secret",
				Permissions: []PermissionConfig{{
					Resource: "cluster.node",
					Actions:  []string{"r"},
				}},
			},
		}),
		RealtimeMonitor: provider,
	})

	missing := httptest.NewRecorder()
	srv.Engine().ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/manager/realtime-monitor", nil))
	if missing.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want %d", missing.Code, http.StatusUnauthorized)
	}

	for _, path := range []string{"/manager/monitor/realtime", "/manager/cluster-monitor/realtime"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "node-reader"))
		srv.Engine().ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want %d", path, rec.Code, http.StatusNotFound)
		}
	}

	allowed := httptest.NewRecorder()
	allowedReq := httptest.NewRequest(http.MethodGet, "/manager/realtime-monitor", nil)
	allowedReq.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "node-reader"))
	srv.Engine().ServeHTTP(allowed, allowedReq)
	if allowed.Code != http.StatusOK {
		t.Fatalf("allowed status = %d, want %d; body=%s", allowed.Code, http.StatusOK, allowed.Body.String())
	}
	if provider.query.Window != 15*time.Minute || provider.query.Step != 20*time.Second {
		t.Fatalf("allowed provider query = %#v, want default 15m window and 20s step", provider.query)
	}
}

func TestManagerSlotsReturnsReadOnlyInventory(t *testing.T) {
	reportedAt := time.Date(2026, 6, 16, 11, 0, 0, 0, time.UTC)
	var gotOpts managementusecase.ListSlotsOptions
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.slot",
				Actions:  []string{"r"},
			}},
		}}),
		Management: managerNodesStub{
			lastSlotsOptions: &gotOpts,
			slots: []managementusecase.Slot{{
				SlotID: 9,
				HashSlots: &managementusecase.SlotHashSlots{
					Count: 2,
					Items: []uint16{3, 4},
				},
				State: managementusecase.SlotState{
					Quorum:      "ready",
					Sync:        "matched",
					LeaderMatch: true,
				},
				Assignment: managementusecase.SlotAssignment{
					DesiredPeers:    []uint64{1, 2},
					PreferredLeader: 1,
					ConfigEpoch:     7,
				},
				Task: &managementusecase.SlotTask{
					TaskID:           "slot-9-bootstrap-7",
					Kind:             "bootstrap",
					Step:             "create_slot",
					Status:           "pending",
					TargetNode:       1,
					TargetPeers:      []uint64{1, 2},
					CompletionPolicy: "all_target_peers",
					ConfigEpoch:      7,
					Participants: []managementusecase.SlotTaskParticipant{
						{NodeID: 1, Status: "done"},
						{NodeID: 2, Attempt: 1, Status: "failed", LastError: "open failed"},
					},
				},
				Runtime: managementusecase.SlotRuntime{
					CurrentPeers:        []uint64{1, 2},
					CurrentVoters:       []uint64{1, 2},
					LeaderID:            1,
					PreferredLeaderID:   1,
					HealthyVoters:       2,
					HasQuorum:           true,
					ObservedConfigEpoch: 7,
					LastReportAt:        reportedAt,
				},
				NodeLog: &managementusecase.SlotNodeLogStatus{
					NodeID:       2,
					LeaderID:     1,
					Role:         "follower",
					CommitIndex:  93,
					AppliedIndex: 91,
				},
			}},
		},
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/slots?node_id=2", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "admin"))

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if gotOpts.NodeID != 2 {
		t.Fatalf("node filter = %d, want 2", gotOpts.NodeID)
	}
	if !jsonEqual(rec.Body.String(), `{
		"total": 1,
		"items": [{
			"slot_id": 9,
			"hash_slots": {
				"count": 2,
				"items": [3, 4]
			},
			"state": {
				"quorum": "ready",
				"sync": "matched",
				"leader_match": true,
				"leader_transfer_pending": false
			},
			"assignment": {
				"desired_peers": [1, 2],
				"preferred_leader_id": 1,
				"config_epoch": 7,
				"balance_version": 0
			},
			"task": {
				"task_id": "slot-9-bootstrap-7",
				"kind": "bootstrap",
				"step": "create_slot",
				"status": "pending",
				"target_node": 1,
				"target_peers": [1, 2],
				"completion_policy": "all_target_peers",
				"config_epoch": 7,
				"attempt": 0,
				"participants": [{
					"node_id": 1,
					"attempt": 0,
					"status": "done"
				}, {
					"node_id": 2,
					"attempt": 1,
					"status": "failed",
					"last_error": "open failed"
				}]
			},
				"runtime": {
					"current_peers": [1, 2],
					"current_voters": [1, 2],
					"leader_id": 1,
					"preferred_leader_id": 1,
					"healthy_voters": 2,
					"has_quorum": true,
					"observed_config_epoch": 7,
				"last_report_at": "2026-06-16T11:00:00Z"
			},
			"node_log": {
				"node_id": 2,
				"leader_id": 1,
				"role": "follower",
				"commit_index": 93,
				"applied_index": 91
			}
		}]
	}`) {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestManagerSlotsRequiresSlotReadPermission(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "viewer",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.node",
				Actions:  []string{"r"},
			}},
		}}),
		Management: managerNodesStub{},
	})

	missing := httptest.NewRecorder()
	srv.Engine().ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/manager/slots", nil))
	if missing.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want %d", missing.Code, http.StatusUnauthorized)
	}

	denied := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/slots", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "viewer"))
	srv.Engine().ServeHTTP(denied, req)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("denied status = %d, want %d", denied.Code, http.StatusForbidden)
	}
}

func TestManagerBusinessChannelsReturnsReadOnlyList(t *testing.T) {
	nextCursor := managementusecase.ChannelListCursor{SlotID: 1, ChannelID: "g1", ChannelType: 2, TypeFilter: 2, KeywordHash: 0xabc}
	var gotReq managementusecase.ListBusinessChannelsRequest
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.channel",
				Actions:  []string{"r"},
			}},
		}}),
		Management: managerNodesStub{
			lastBusinessChannelsRequest: &gotReq,
			businessChannels: managementusecase.ListBusinessChannelsResponse{
				Items: []managementusecase.BusinessChannelListItem{{
					ChannelID:                 "g1",
					ChannelType:               2,
					SlotID:                    9,
					HashSlot:                  7,
					Ban:                       true,
					SendBan:                   true,
					SubscriberMutationVersion: 5,
				}},
				HasMore:    true,
				NextCursor: nextCursor,
			},
		},
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/channels?node_id=2&type=2&keyword=g&limit=1", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "admin"))

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if gotReq.NodeID != 2 || gotReq.TypeFilter != 2 || gotReq.Keyword != "g" || gotReq.Limit != 1 {
		t.Fatalf("request = %#v, want node 2 type 2 keyword g limit 1", gotReq)
	}
	var body struct {
		Items      []BusinessChannelListItemDTO `json:"items"`
		HasMore    bool                         `json:"has_more"`
		NextCursor string                       `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if len(body.Items) != 1 || body.Items[0].ChannelID != "g1" || body.Items[0].ChannelType != 2 || body.Items[0].SlotID != 9 || body.Items[0].HashSlot != 7 || !body.Items[0].Ban || !body.Items[0].SendBan || body.Items[0].Disband || body.Items[0].SubscriberMutationVersion != 5 {
		t.Fatalf("items = %#v, want business channel row", body.Items)
	}
	if !body.HasMore || body.NextCursor == "" {
		t.Fatalf("pagination = has_more:%t next:%q, want next cursor", body.HasMore, body.NextCursor)
	}
	decoded, err := decodeBusinessChannelCursor(body.NextCursor)
	if err != nil {
		t.Fatalf("decodeBusinessChannelCursor() error = %v", err)
	}
	if decoded != nextCursor {
		t.Fatalf("decoded cursor = %#v, want %#v", decoded, nextCursor)
	}
}

func TestManagerChannelRuntimeMetaReturnsClusterRuntimeList(t *testing.T) {
	nextCursor := managementusecase.ChannelRuntimeMetaListCursor{SlotID: 1, ChannelID: "g1", ChannelType: 2}
	var gotReq managementusecase.ListChannelRuntimeMetaRequest
	maxSeq := uint64(88)
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.channel",
				Actions:  []string{"r"},
			}},
		}}),
		Management: managerNodesStub{
			lastChannelRuntimeMetaRequest: &gotReq,
			channelRuntimeMeta: managementusecase.ListChannelRuntimeMetaResponse{
				Items: []managementusecase.ChannelRuntimeMeta{{
					ChannelID:       "g1",
					ChannelType:     2,
					SlotID:          9,
					ChannelEpoch:    11,
					LeaderEpoch:     5,
					Leader:          2,
					SlotLeader:      3,
					PreferredLeader: 1,
					Replicas:        []uint64{1, 2, 3},
					ISR:             []uint64{1, 2},
					MinISR:          2,
					MaxMessageSeq:   &maxSeq,
					Status:          "active",
				}},
				HasMore:    true,
				NextCursor: nextCursor,
			},
		},
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/channel-runtime-meta?node_id=2&node_scope=leader&include_max_message_seq=true&channel_id=g&limit=1", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "admin"))

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if gotReq.NodeID != 2 || gotReq.NodeScope != managementusecase.ChannelRuntimeMetaNodeScopeLeader || gotReq.ChannelIDQuery != "g" || gotReq.Limit != 1 || !gotReq.IncludeMaxMessageSeq {
		t.Fatalf("request = %#v, want node 2 leader scope channel g include max seq limit 1", gotReq)
	}
	var body ChannelRuntimeMetaListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if len(body.Items) != 1 || body.Items[0].ChannelID != "g1" || body.Items[0].Leader != 2 || body.Items[0].SlotLeader != 3 || body.Items[0].PreferredLeader != 1 || body.Items[0].MaxMessageSeq == nil || *body.Items[0].MaxMessageSeq != 88 {
		t.Fatalf("items = %#v, want runtime meta row with max seq", body.Items)
	}
	if !body.HasMore || body.NextCursor == "" {
		t.Fatalf("pagination = has_more:%t next:%q, want next cursor", body.HasMore, body.NextCursor)
	}
	decoded, err := decodeChannelRuntimeMetaCursor(body.NextCursor)
	if err != nil {
		t.Fatalf("decodeChannelRuntimeMetaCursor() error = %v", err)
	}
	if decoded != nextCursor {
		t.Fatalf("decoded cursor = %#v, want %#v", decoded, nextCursor)
	}
}

func TestManagerChannelRuntimeMetaExactUsesPointRead(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin", Password: "secret",
			Permissions: []PermissionConfig{{Resource: "cluster.channel", Actions: []string{"r"}}},
		}}),
		Management: managerNodesStub{channelRuntimeMetaPoint: managementusecase.ChannelRuntimeMeta{
			ChannelID: "g1____cmd", ChannelType: 2, SlotID: 4, Leader: 3, Status: "active",
		}},
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/channel-runtime-meta?exact=1&channel_id=g1____cmd&channel_type=2", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "admin"))
	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var body ChannelRuntimeMetaListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if len(body.Items) != 1 || body.Items[0].ChannelID != "g1____cmd" || body.Items[0].Leader != 3 {
		t.Fatalf("items = %#v, want exact command runtime row", body.Items)
	}
}

func TestManagerBusinessChannelsRejectsInvalidNodeID(t *testing.T) {
	srv := authenticatedManagerHandler(t, Options{Management: managerNodesStub{}})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/channels?node_id=bad", nil)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	if !jsonEqual(rec.Body.String(), `{"error":"bad_request","message":"invalid node_id"}`) {
		t.Fatalf("body = %s, want invalid node_id", rec.Body.String())
	}
}

func TestManagerBusinessChannelsRequiresChannelReadPermission(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "viewer",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "cluster.slot",
				Actions:  []string{"r"},
			}},
		}}),
		Management: managerNodesStub{},
	})

	missing := httptest.NewRecorder()
	srv.Engine().ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/manager/channels", nil))
	if missing.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want %d", missing.Code, http.StatusUnauthorized)
	}

	denied := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/manager/channels", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "viewer"))
	srv.Engine().ServeHTTP(denied, req)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("denied status = %d, want %d", denied.Code, http.StatusForbidden)
	}
}

func TestManagerBusinessChannelCreateRouteUsesWritePermission(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "*",
				Actions:  []string{"*"},
			}},
		}}),
		Management: managerNodesStub{},
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/manager/channels", bytes.NewBufferString(`{"channel_id":"g1","channel_type":2}`))
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "admin"))
	req.Header.Set("Content-Type", "application/json")

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want %d body=%s", rec.Code, http.StatusCreated, rec.Body.String())
	}
}

func TestManagerBusinessChannelMemberExactLookupAndMutationContracts(t *testing.T) {
	var listReq managementusecase.ListBusinessChannelMembersRequest
	var mutationReq managementusecase.MutateBusinessChannelMembersRequest
	srv := authenticatedManagerHandler(t, Options{Management: managerNodesStub{
		lastBusinessChannelMembersRequest:  &listReq,
		lastBusinessChannelMutationRequest: &mutationReq,
		businessChannelMembers: managementusecase.ListBusinessChannelMembersResponse{
			Items: []managementusecase.BusinessChannelMember{{UID: "u1"}},
		},
		businessChannelMutation: managementusecase.MutateBusinessChannelMembersResponse{
			ChannelID: "g1", ChannelType: 2, ListKind: "denylist", RequestedCount: 2, ChangedCount: 1,
		},
	}})

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manager/channels/2/g1/subscribers?uid=u1&limit=100", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("exact lookup status=%d body=%s", rec.Code, rec.Body.String())
	}
	if listReq.UID != "u1" || listReq.ListKind != "subscribers" || listReq.Limit != 100 {
		t.Fatalf("list request = %#v", listReq)
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/manager/channels/2/g1/denylist/remove", bytes.NewBufferString(`{"uids":["u1","u2"]}`))
	req.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"requested_count":2`) || !strings.Contains(rec.Body.String(), `"changed_count":1`) {
		t.Fatalf("mutation status=%d body=%s", rec.Code, rec.Body.String())
	}
	if mutationReq.ListKind != "denylist" || mutationReq.Add || len(mutationReq.UIDs) != 2 {
		t.Fatalf("mutation request = %#v", mutationReq)
	}
}

func TestManagerBusinessChannelMemberLookupRejectsUIDWithCursor(t *testing.T) {
	srv := authenticatedManagerHandler(t, Options{Management: managerNodesStub{}})
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manager/channels/2/g1/subscribers?uid=u1&cursor=opaque", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestManagerBusinessChannelMutationDecodesLegacySlashID(t *testing.T) {
	var mutationReq managementusecase.MutateBusinessChannelMembersRequest
	srv := authenticatedManagerHandler(t, Options{Management: managerNodesStub{
		lastBusinessChannelMutationRequest: &mutationReq,
	}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodPost,
		"/manager/channels/2/legacy%252Fchannel/allowlist/add",
		bytes.NewBufferString(`{"uids":["u1"]}`),
	)
	req.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if mutationReq.ChannelID != "legacy/channel" {
		t.Fatalf("channel_id=%q, want %q", mutationReq.ChannelID, "legacy/channel")
	}
}

func TestManagerBusinessChannelMutationRejectsMalformedUTF8(t *testing.T) {
	srv := authenticatedManagerHandler(t, Options{Management: managerNodesStub{}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodPost,
		"/manager/channels/2/g1/allowlist/add",
		bytes.NewReader([]byte{'{', '"', 'u', 'i', 'd', 's', '"', ':', '[', '"', 0xff, '"', ']', '}'}),
	)
	req.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestManagerSlotOperationRoutesStayUnmigrated(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "*",
				Actions:  []string{"*"},
			}},
		}}),
		Management: managerNodesStub{},
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/manager/slots", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "admin"))

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestManagerNodeOperationRoutesStayUnmigrated(t *testing.T) {
	srv := New(Options{
		Auth: testAuthConfig([]UserConfig{{
			Username: "admin",
			Password: "secret",
			Permissions: []PermissionConfig{{
				Resource: "*",
				Actions:  []string{"*"},
			}},
		}}),
		Management: managerNodesStub{},
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/manager/nodes/1/draining", nil)
	req.Header.Set("Authorization", "Bearer "+mustIssueTestToken(t, srv, "admin"))

	srv.Engine().ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestManagerStartRequiresListenAddr(t *testing.T) {
	srv := New(Options{})

	if err := srv.Start(); err != ErrListenAddrRequired {
		t.Fatalf("Start() error = %v, want %v", err, ErrListenAddrRequired)
	}
}

type loginResponseBody struct {
	Username    string           `json:"username"`
	TokenType   string           `json:"token_type"`
	AccessToken string           `json:"access_token"`
	ExpiresIn   int64            `json:"expires_in"`
	ExpiresAt   time.Time        `json:"expires_at"`
	Permissions []permissionBody `json:"permissions"`
}

type permissionBody struct {
	Resource string   `json:"resource"`
	Actions  []string `json:"actions"`
}

// authenticatedManagerHandler exercises the real route and permission middleware
// with a signed operator session for handler tests that are independent of login.
func authenticatedManagerHandler(t *testing.T, opts Options) http.Handler {
	t.Helper()
	opts.Auth = testAuthConfig([]UserConfig{{
		Username: "operator", Password: "test-password",
		Permissions: []PermissionConfig{{Resource: "*", Actions: []string{"*"}}},
	}})
	srv := New(opts)
	token := mustIssueTestToken(t, srv, "operator")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+token)
		srv.Engine().ServeHTTP(w, r)
	})
}

func testAuthConfig(users []UserConfig) AuthConfig {
	return AuthConfig{
		On:        true,
		JWTSecret: "test-secret",
		JWTIssuer: "wukongim-manager",
		JWTExpire: time.Hour,
		Users:     users,
	}
}

func mustIssueTestToken(t *testing.T, srv *Server, username string) string {
	t.Helper()
	token, err := srv.issueToken(username, time.Now())
	if err != nil {
		t.Fatalf("issueToken() error = %v", err)
	}
	return token
}

type managerNodesStub struct {
	nodes                              managementusecase.NodeList
	nodeConfigSnapshot                 managementusecase.NodeConfigSnapshot
	slots                              []managementusecase.Slot
	channelRuntimeMeta                 managementusecase.ListChannelRuntimeMetaResponse
	channelRuntimeMetaPoint            managementusecase.ChannelRuntimeMeta
	channelMigrationSummary            managementusecase.ChannelMigrationSummary
	channelMigrationList               managementusecase.ChannelMigrationListResponse
	businessChannels                   managementusecase.ListBusinessChannelsResponse
	businessChannelMembers             managementusecase.ListBusinessChannelMembersResponse
	businessChannelMutation            managementusecase.MutateBusinessChannelMembersResponse
	recentConversations                managementusecase.RecentConversationsResponse
	messagesPage                       managementusecase.ListMessagesResponse
	connectionsPage                    managementusecase.ListConnectionsResponse
	connectionDetail                   managementusecase.ConnectionDetail
	pluginList                         managementusecase.NodePluginList
	pluginDetail                       managementusecase.Plugin
	pluginMutationDetail               managementusecase.Plugin
	pluginBindingList                  managementusecase.PluginBindingListResponse
	pluginBindingMutation              managementusecase.PluginBindingMutationResponse
	usersPage                          managementusecase.ListUsersResponse
	userDetail                         managementusecase.UserDetail
	slotLogEntriesPage                 managementusecase.SlotLogEntriesResponse
	controllerLogEntriesPage           managementusecase.ControllerLogEntriesResponse
	controllerTasksResponse            managementusecase.ListControllerTasksResponse
	controllerTask                     managementusecase.ControllerTask
	controllerTaskAuditsResponse       managementusecase.ControllerTaskAuditListResponse
	controllerTaskAuditEventsResponse  managementusecase.ControllerTaskAuditEventsResponse
	controllerRaftStatus               managementusecase.ControllerRaftStatus
	controllerRaftCompactResult        managementusecase.ControllerRaftCompactionResult
	controllerRaftCompactSummary       managementusecase.ControllerRaftCompactionSummary
	slotRaftCompactSummary             managementusecase.SlotRaftCompactionSummary
	joinNodeResponse                   managementusecase.JoinNodeResponse
	activateNodeResponse               managementusecase.ActivateNodeResponse
	markNodeLeaving                    managementusecase.MarkNodeLeavingResponse
	markNodeRemoved                    managementusecase.MarkNodeRemovedResponse
	promoteControllerVoterResponse     managementusecase.PromoteControllerVoterResponse
	slotLeaderTransferResponse         managementusecase.SlotLeaderTransferResponse
	slotLeaderTransferBatchPlan        managementusecase.SlotLeaderTransferBatchPlanResponse
	slotLeaderTransferBatchExecute     managementusecase.SlotLeaderTransferBatchExecuteResponse
	nodeOnboardingPlan                 managementusecase.NodeOnboardingPlanResponse
	nodeOnboardingStart                managementusecase.NodeOnboardingStartResponse
	nodeOnboardingAdvance              managementusecase.NodeOnboardingStartResponse
	nodeOnboardingStatus               managementusecase.NodeOnboardingStatusResponse
	slotMoveOutPlan                    managementusecase.NodeSlotMoveOutPlanResponse
	slotMoveOutAdvance                 managementusecase.NodeSlotMoveOutAdvanceResponse
	scaleInPlan                        managementusecase.NodeScaleInPlanResponse
	scaleInAdvance                     managementusecase.NodeScaleInAdvanceResponse
	scaleInStatus                      managementusecase.NodeScaleInStatusResponse
	scaleInDrain                       managementusecase.SetNodeDrainModeResponse
	dynamicNodeDiagnostics             managementusecase.DynamicNodeDiagnosticsResponse
	diagnosticsResponse                managementusecase.DiagnosticsQueryResponse
	diagnosticsTrackingCreateResponse  managementusecase.DiagnosticsTrackingMutationResponse
	diagnosticsTrackingListResponse    managementusecase.DiagnosticsTrackingListResponse
	diagnosticsTrackingDeleteResponse  managementusecase.DiagnosticsTrackingDeleteResponse
	kickUserResponse                   managementusecase.KickUserResponse
	resetUserTokenResponse             managementusecase.ResetUserTokenResponse
	retentionResult                    managementusecase.AdvanceMessageRetentionResponse
	systemUsers                        managementusecase.ListSystemUsersResponse
	systemUsersMutation                managementusecase.MutateSystemUsersResponse
	lastSlotsOptions                   *managementusecase.ListSlotsOptions
	lastChannelRuntimeMetaRequest      *managementusecase.ListChannelRuntimeMetaRequest
	lastChannelLeaderTransferRequest   *managementusecase.LeaderTransferInput
	lastChannelReplicaReplaceRequest   *managementusecase.ReplicaReplaceInput
	lastChannelMigrationListRequest    *managementusecase.ChannelMigrationListInput
	lastChannelMigrationLookupRequest  *managementusecase.ChannelMigrationLookupInput
	lastChannelMigrationAbortRequest   *managementusecase.ChannelMigrationAbortInput
	lastBusinessChannelsRequest        *managementusecase.ListBusinessChannelsRequest
	lastBusinessChannelMembersRequest  *managementusecase.ListBusinessChannelMembersRequest
	lastBusinessChannelMutationRequest *managementusecase.MutateBusinessChannelMembersRequest
	nodeConfigNodeSink                 *uint64
	nodeConfigCallCount                *int
	recentConversationsReqSink         *managementusecase.RecentConversationsRequest
	messagesReqSink                    *managementusecase.ListMessagesRequest
	connectionsReqSink                 *managementusecase.ListConnectionsRequest
	connectionDetailReqSink            *managementusecase.GetConnectionRequest
	pluginListNodeSink                 *uint64
	pluginDetailNodeSink               *uint64
	pluginDetailNoSink                 *string
	pluginConfigUpdateNodeSink         *uint64
	pluginConfigUpdateNoSink           *string
	pluginConfigUpdateBodySink         *string
	pluginRestartNodeSink              *uint64
	pluginRestartNoSink                *string
	pluginUninstallNodeSink            *uint64
	pluginUninstallNoSink              *string
	pluginBindingListReqSink           *managementusecase.PluginBindingListRequest
	pluginBindingMutationReqSink       *managementusecase.PluginBindingMutationRequest
	pluginBindingUnbindReqSink         *managementusecase.PluginBindingMutationRequest
	slotLogEntriesReqSink              *managementusecase.ListSlotLogEntriesRequest
	controllerLogEntriesReqSink        *managementusecase.ListControllerLogEntriesRequest
	controllerTasksReqSink             *managementusecase.ListControllerTasksRequest
	controllerTaskIDSink               *string
	controllerTaskAuditsReqSink        *managementusecase.ControllerTaskAuditListRequest
	controllerTaskAuditEventsIDSink    *string
	controllerRaftStatusNodeSink       *uint64
	controllerRaftCompactNodeSink      *uint64
	slotRaftCompactNodeSink            *uint64
	slotRaftCompactSlotSink            *uint32
	joinNodeReqSink                    *managementusecase.JoinNodeRequest
	activateNodeReqSink                *managementusecase.ActivateNodeRequest
	markNodeLeavingReqSink             *managementusecase.MarkNodeLeavingRequest
	markNodeRemovedReqSink             *managementusecase.MarkNodeRemovedRequest
	promoteControllerVoterReqSink      *managementusecase.PromoteControllerVoterRequest
	slotLeaderTransferReqSink          *managementusecase.SlotLeaderTransferRequest
	slotLeaderTransferBatchPlanSink    *managementusecase.SlotLeaderTransferBatchPlanRequest
	slotLeaderTransferBatchExecuteSink *managementusecase.SlotLeaderTransferBatchExecuteRequest
	nodeOnboardingPlanReqSink          *managementusecase.NodeOnboardingPlanRequest
	nodeOnboardingStartReqSink         *managementusecase.NodeOnboardingStartRequest
	nodeOnboardingAdvanceReqSink       *managementusecase.NodeOnboardingAdvanceRequest
	nodeOnboardingStatusReqSink        *managementusecase.NodeOnboardingStatusRequest
	slotMoveOutPlanReqSink             *managementusecase.NodeSlotMoveOutPlanRequest
	slotMoveOutAdvanceReqSink          *managementusecase.NodeSlotMoveOutAdvanceRequest
	scaleInPlanReqSink                 *managementusecase.NodeScaleInPlanRequest
	scaleInAdvanceReqSink              *managementusecase.NodeScaleInAdvanceRequest
	scaleInStatusReqSink               *managementusecase.NodeScaleInStatusRequest
	scaleInDrainReqSink                *managementusecase.SetNodeDrainModeRequest
	dynamicNodeDiagnosticsReqSink      *managementusecase.DynamicNodeDiagnosticsRequest
	diagnosticsReqSink                 *managementusecase.DiagnosticsQueryRequest
	diagnosticsTrackingCreateReqSink   *managementusecase.DiagnosticsTrackingCreateRequest
	diagnosticsTrackingDeleteRuleSink  *string
	retentionReqSink                   *managementusecase.AdvanceMessageRetentionRequest
	usersReqSink                       *managementusecase.ListUsersRequest
	kickUserReqSink                    *managementusecase.KickUserRequest
	resetUserTokenReqSink              *managementusecase.ResetUserTokenRequest
	systemUsersAddReq                  *managementusecase.MutateSystemUsersRequest
	systemUsersRemoveReq               *managementusecase.MutateSystemUsersRequest
	err                                error
	nodeConfigErr                      error
	slotsErr                           error
	channelRuntimeMetaErr              error
	channelMigrationErr                error
	businessChannelsErr                error
	recentConversationsErr             error
	messagesErr                        error
	listMessagesFn                     func(context.Context, managementusecase.ListMessagesRequest) (managementusecase.ListMessagesResponse, error)
	inspectAgentGroupFn                func(context.Context, string, string) (managementusecase.AgentGroupInspection, error)
	updateAgentGroupPolicyFn           func(context.Context, string, managementusecase.UpdateAgentGroupPolicyRequest) (managementusecase.AgentGroupPolicyInfo, error)
	updateAgentGroupMemberAttrsFn      func(context.Context, string, []managementusecase.AgentGroupMemberAttrPatch) error
	addAgentGroupMembersFn             func(context.Context, string, []managementusecase.AgentGroupMemberAddSpec) (managementusecase.MutateBusinessChannelMembersResponse, error)
	connectionsErr                     error
	connectionDetailErr                error
	pluginListErr                      error
	pluginDetailErr                    error
	pluginMutationErr                  error
	pluginBindingListErr               error
	pluginBindingMutationErr           error
	pluginBindingUnbindErr             error
	slotLogEntriesErr                  error
	controllerLogEntriesErr            error
	controllerTasksErr                 error
	controllerTaskErr                  error
	controllerTaskAuditsErr            error
	controllerTaskAuditEventsErr       error
	controllerRaftStatusErr            error
	controllerRaftCompactErr           error
	controllerRaftCompactAllErr        error
	slotRaftCompactErr                 error
	joinNodeErr                        error
	activateNodeErr                    error
	markNodeLeavingErr                 error
	markNodeRemovedErr                 error
	promoteControllerVoterErr          error
	slotLeaderTransferErr              error
	slotLeaderTransferBatchPlanErr     error
	slotLeaderTransferBatchExecuteErr  error
	nodeOnboardingPlanErr              error
	nodeOnboardingStartErr             error
	nodeOnboardingAdvanceErr           error
	nodeOnboardingStatusErr            error
	slotMoveOutPlanErr                 error
	slotMoveOutAdvanceErr              error
	scaleInPlanErr                     error
	scaleInAdvanceErr                  error
	scaleInStatusErr                   error
	scaleInDrainErr                    error
	dynamicNodeDiagnosticsErr          error
	diagnosticsErr                     error
	diagnosticsTrackingCreateErr       error
	diagnosticsTrackingListErr         error
	diagnosticsTrackingDeleteErr       error
	retentionErr                       error
	usersErr                           error
	userDetailErr                      error
	kickUserErr                        error
	resetUserTokenErr                  error
	systemUsersErr                     error
	systemUsersMutationErr             error
}

type managerTopStub struct {
	snapshot accessapi.TopSnapshot
	err      error
	query    accessapi.TopSnapshotQuery
}

type managerMonitorStub struct {
	response RealtimeMonitorResponse
	err      error
	query    RealtimeMonitorQuery
}

func (s *managerTopStub) SnapshotTop(_ context.Context, query accessapi.TopSnapshotQuery) (accessapi.TopSnapshot, error) {
	s.query = query
	if s.err != nil {
		return accessapi.TopSnapshot{}, s.err
	}
	return s.snapshot, nil
}

func (s *managerMonitorStub) RealtimeMonitor(_ context.Context, query RealtimeMonitorQuery) (RealtimeMonitorResponse, error) {
	s.query = query
	if s.err != nil {
		return RealtimeMonitorResponse{}, s.err
	}
	return s.response, nil
}

func testFloat64Ptr(v float64) *float64 {
	return &v
}

func (s managerNodesStub) ListNodes(context.Context) (managementusecase.NodeList, error) {
	return s.nodes, s.err
}

func (s managerNodesStub) NodeConfigSnapshot(_ context.Context, nodeID uint64) (managementusecase.NodeConfigSnapshot, error) {
	if s.nodeConfigNodeSink != nil {
		*s.nodeConfigNodeSink = nodeID
	}
	if s.nodeConfigCallCount != nil {
		*s.nodeConfigCallCount++
	}
	return s.nodeConfigSnapshot, s.nodeConfigErr
}

func (s managerNodesStub) JoinNode(_ context.Context, req managementusecase.JoinNodeRequest) (managementusecase.JoinNodeResponse, error) {
	if s.joinNodeReqSink != nil {
		*s.joinNodeReqSink = req
	}
	return s.joinNodeResponse, s.joinNodeErr
}

func (s managerNodesStub) ActivateNode(_ context.Context, req managementusecase.ActivateNodeRequest) (managementusecase.ActivateNodeResponse, error) {
	if s.activateNodeReqSink != nil {
		*s.activateNodeReqSink = req
	}
	return s.activateNodeResponse, s.activateNodeErr
}

func (s managerNodesStub) MarkNodeLeaving(_ context.Context, req managementusecase.MarkNodeLeavingRequest) (managementusecase.MarkNodeLeavingResponse, error) {
	if s.markNodeLeavingReqSink != nil {
		*s.markNodeLeavingReqSink = req
	}
	return s.markNodeLeaving, s.markNodeLeavingErr
}

func (s managerNodesStub) MarkNodeRemoved(_ context.Context, req managementusecase.MarkNodeRemovedRequest) (managementusecase.MarkNodeRemovedResponse, error) {
	if s.markNodeRemovedReqSink != nil {
		*s.markNodeRemovedReqSink = req
	}
	return s.markNodeRemoved, s.markNodeRemovedErr
}

func (s managerNodesStub) PromoteControllerVoter(_ context.Context, req managementusecase.PromoteControllerVoterRequest) (managementusecase.PromoteControllerVoterResponse, error) {
	if s.promoteControllerVoterReqSink != nil {
		*s.promoteControllerVoterReqSink = req
	}
	return s.promoteControllerVoterResponse, s.promoteControllerVoterErr
}

func (s managerNodesStub) ListSlots(_ context.Context, opts managementusecase.ListSlotsOptions) ([]managementusecase.Slot, error) {
	if s.lastSlotsOptions != nil {
		*s.lastSlotsOptions = opts
	}
	return s.slots, s.slotsErr
}

func (s managerNodesStub) ListChannelRuntimeMeta(_ context.Context, req managementusecase.ListChannelRuntimeMetaRequest) (managementusecase.ListChannelRuntimeMetaResponse, error) {
	if s.lastChannelRuntimeMetaRequest != nil {
		*s.lastChannelRuntimeMetaRequest = req
	}
	return s.channelRuntimeMeta, s.channelRuntimeMetaErr
}

func (s managerNodesStub) GetChannelRuntimeMeta(_ context.Context, channelID string, channelType int64) (managementusecase.ChannelRuntimeMeta, error) {
	if s.channelRuntimeMetaErr != nil {
		return managementusecase.ChannelRuntimeMeta{}, s.channelRuntimeMetaErr
	}
	item := s.channelRuntimeMetaPoint
	if item.ChannelID == "" {
		item.ChannelID = channelID
		item.ChannelType = channelType
	}
	return item, nil
}

func (s managerNodesStub) RequestChannelLeaderTransfer(_ context.Context, req managementusecase.LeaderTransferInput) (managementusecase.ChannelMigrationSummary, error) {
	if s.lastChannelLeaderTransferRequest != nil {
		*s.lastChannelLeaderTransferRequest = req
	}
	return s.channelMigrationSummary, s.channelMigrationErr
}

func (s managerNodesStub) RequestChannelReplicaReplace(_ context.Context, req managementusecase.ReplicaReplaceInput) (managementusecase.ChannelMigrationSummary, error) {
	if s.lastChannelReplicaReplaceRequest != nil {
		*s.lastChannelReplicaReplaceRequest = req
	}
	return s.channelMigrationSummary, s.channelMigrationErr
}

func (s managerNodesStub) ActiveChannelMigration(_ context.Context, req managementusecase.ChannelMigrationListInput) (managementusecase.ChannelMigrationSummary, bool, error) {
	if s.lastChannelMigrationListRequest != nil {
		*s.lastChannelMigrationListRequest = req
	}
	return s.channelMigrationSummary, s.channelMigrationSummary.TaskID != "", s.channelMigrationErr
}

func (s managerNodesStub) ListActiveChannelMigrations(_ context.Context, req managementusecase.ChannelMigrationListInput) (managementusecase.ChannelMigrationListResponse, error) {
	if s.lastChannelMigrationListRequest != nil {
		*s.lastChannelMigrationListRequest = req
	}
	return s.channelMigrationList, s.channelMigrationErr
}

func (s managerNodesStub) ChannelMigration(_ context.Context, req managementusecase.ChannelMigrationLookupInput) (managementusecase.ChannelMigrationSummary, error) {
	if s.lastChannelMigrationLookupRequest != nil {
		*s.lastChannelMigrationLookupRequest = req
	}
	return s.channelMigrationSummary, s.channelMigrationErr
}

func (s managerNodesStub) AbortChannelMigration(_ context.Context, req managementusecase.ChannelMigrationAbortInput) (managementusecase.ChannelMigrationSummary, error) {
	if s.lastChannelMigrationAbortRequest != nil {
		*s.lastChannelMigrationAbortRequest = req
	}
	return s.channelMigrationSummary, s.channelMigrationErr
}

func (s managerNodesStub) ListSlotLogEntries(_ context.Context, req managementusecase.ListSlotLogEntriesRequest) (managementusecase.SlotLogEntriesResponse, error) {
	if s.slotLogEntriesReqSink != nil {
		*s.slotLogEntriesReqSink = req
	}
	return s.slotLogEntriesPage, s.slotLogEntriesErr
}

func (s managerNodesStub) ListControllerLogEntries(_ context.Context, req managementusecase.ListControllerLogEntriesRequest) (managementusecase.ControllerLogEntriesResponse, error) {
	if s.controllerLogEntriesReqSink != nil {
		*s.controllerLogEntriesReqSink = req
	}
	return s.controllerLogEntriesPage, s.controllerLogEntriesErr
}

func (s managerNodesStub) ListControllerTasks(_ context.Context, req managementusecase.ListControllerTasksRequest) (managementusecase.ListControllerTasksResponse, error) {
	if s.controllerTasksReqSink != nil {
		*s.controllerTasksReqSink = req
	}
	return s.controllerTasksResponse, s.controllerTasksErr
}

func (s managerNodesStub) ControllerTask(_ context.Context, taskID string) (managementusecase.ControllerTask, error) {
	if s.controllerTaskIDSink != nil {
		*s.controllerTaskIDSink = taskID
	}
	return s.controllerTask, s.controllerTaskErr
}

func (s managerNodesStub) ListControllerTaskAudits(_ context.Context, req managementusecase.ControllerTaskAuditListRequest) (managementusecase.ControllerTaskAuditListResponse, error) {
	if s.controllerTaskAuditsReqSink != nil {
		*s.controllerTaskAuditsReqSink = req
	}
	return s.controllerTaskAuditsResponse, s.controllerTaskAuditsErr
}

func (s managerNodesStub) ControllerTaskAuditEvents(_ context.Context, taskID string) (managementusecase.ControllerTaskAuditEventsResponse, error) {
	if s.controllerTaskAuditEventsIDSink != nil {
		*s.controllerTaskAuditEventsIDSink = taskID
	}
	return s.controllerTaskAuditEventsResponse, s.controllerTaskAuditEventsErr
}

func (s managerNodesStub) ControllerRaftStatus(_ context.Context, nodeID uint64) (managementusecase.ControllerRaftStatus, error) {
	if s.controllerRaftStatusNodeSink != nil {
		*s.controllerRaftStatusNodeSink = nodeID
	}
	return s.controllerRaftStatus, s.controllerRaftStatusErr
}

func (s managerNodesStub) CompactControllerRaftLog(_ context.Context, nodeID uint64) (managementusecase.ControllerRaftCompactionResult, error) {
	if s.controllerRaftCompactNodeSink != nil {
		*s.controllerRaftCompactNodeSink = nodeID
	}
	return s.controllerRaftCompactResult, s.controllerRaftCompactErr
}

func (s managerNodesStub) CompactControllerRaftLogs(context.Context) (managementusecase.ControllerRaftCompactionSummary, error) {
	return s.controllerRaftCompactSummary, s.controllerRaftCompactAllErr
}

func (s managerNodesStub) CompactSlotRaftLog(_ context.Context, nodeID uint64, slotID uint32) (managementusecase.SlotRaftCompactionSummary, error) {
	if s.slotRaftCompactNodeSink != nil {
		*s.slotRaftCompactNodeSink = nodeID
	}
	if s.slotRaftCompactSlotSink != nil {
		*s.slotRaftCompactSlotSink = slotID
	}
	return s.slotRaftCompactSummary, s.slotRaftCompactErr
}

func (s managerNodesStub) RequestSlotLeaderTransfer(_ context.Context, req managementusecase.SlotLeaderTransferRequest) (managementusecase.SlotLeaderTransferResponse, error) {
	if s.slotLeaderTransferReqSink != nil {
		*s.slotLeaderTransferReqSink = req
	}
	return s.slotLeaderTransferResponse, s.slotLeaderTransferErr
}

func (s managerNodesStub) PlanSlotLeaderTransfers(_ context.Context, req managementusecase.SlotLeaderTransferBatchPlanRequest) (managementusecase.SlotLeaderTransferBatchPlanResponse, error) {
	if s.slotLeaderTransferBatchPlanSink != nil {
		*s.slotLeaderTransferBatchPlanSink = req
	}
	return s.slotLeaderTransferBatchPlan, s.slotLeaderTransferBatchPlanErr
}

func (s managerNodesStub) ExecuteSlotLeaderTransferBatch(_ context.Context, req managementusecase.SlotLeaderTransferBatchExecuteRequest) (managementusecase.SlotLeaderTransferBatchExecuteResponse, error) {
	if s.slotLeaderTransferBatchExecuteSink != nil {
		*s.slotLeaderTransferBatchExecuteSink = req
	}
	return s.slotLeaderTransferBatchExecute, s.slotLeaderTransferBatchExecuteErr
}

func (s managerNodesStub) PlanNodeOnboarding(_ context.Context, req managementusecase.NodeOnboardingPlanRequest) (managementusecase.NodeOnboardingPlanResponse, error) {
	if s.nodeOnboardingPlanReqSink != nil {
		*s.nodeOnboardingPlanReqSink = req
	}
	return s.nodeOnboardingPlan, s.nodeOnboardingPlanErr
}

func (s managerNodesStub) StartNodeOnboarding(_ context.Context, req managementusecase.NodeOnboardingStartRequest) (managementusecase.NodeOnboardingStartResponse, error) {
	if s.nodeOnboardingStartReqSink != nil {
		*s.nodeOnboardingStartReqSink = req
	}
	return s.nodeOnboardingStart, s.nodeOnboardingStartErr
}

func (s managerNodesStub) AdvanceNodeOnboarding(_ context.Context, req managementusecase.NodeOnboardingAdvanceRequest) (managementusecase.NodeOnboardingStartResponse, error) {
	if s.nodeOnboardingAdvanceReqSink != nil {
		*s.nodeOnboardingAdvanceReqSink = req
	}
	return s.nodeOnboardingAdvance, s.nodeOnboardingAdvanceErr
}

func (s managerNodesStub) NodeOnboardingStatus(_ context.Context, req managementusecase.NodeOnboardingStatusRequest) (managementusecase.NodeOnboardingStatusResponse, error) {
	if s.nodeOnboardingStatusReqSink != nil {
		*s.nodeOnboardingStatusReqSink = req
	}
	return s.nodeOnboardingStatus, s.nodeOnboardingStatusErr
}

func (s managerNodesStub) PlanNodeSlotMoveOut(_ context.Context, req managementusecase.NodeSlotMoveOutPlanRequest) (managementusecase.NodeSlotMoveOutPlanResponse, error) {
	if s.slotMoveOutPlanReqSink != nil {
		*s.slotMoveOutPlanReqSink = req
	}
	return s.slotMoveOutPlan, s.slotMoveOutPlanErr
}

func (s managerNodesStub) AdvanceNodeSlotMoveOut(_ context.Context, req managementusecase.NodeSlotMoveOutAdvanceRequest) (managementusecase.NodeSlotMoveOutAdvanceResponse, error) {
	if s.slotMoveOutAdvanceReqSink != nil {
		*s.slotMoveOutAdvanceReqSink = req
	}
	return s.slotMoveOutAdvance, s.slotMoveOutAdvanceErr
}

func (s managerNodesStub) PlanNodeScaleIn(_ context.Context, req managementusecase.NodeScaleInPlanRequest) (managementusecase.NodeScaleInPlanResponse, error) {
	if s.scaleInPlanReqSink != nil {
		*s.scaleInPlanReqSink = req
	}
	return s.scaleInPlan, s.scaleInPlanErr
}

func (s managerNodesStub) AdvanceNodeScaleIn(_ context.Context, req managementusecase.NodeScaleInAdvanceRequest) (managementusecase.NodeScaleInAdvanceResponse, error) {
	if s.scaleInAdvanceReqSink != nil {
		*s.scaleInAdvanceReqSink = req
	}
	return s.scaleInAdvance, s.scaleInAdvanceErr
}

func (s managerNodesStub) NodeScaleInStatus(_ context.Context, req managementusecase.NodeScaleInStatusRequest) (managementusecase.NodeScaleInStatusResponse, error) {
	if s.scaleInStatusReqSink != nil {
		*s.scaleInStatusReqSink = req
	}
	return s.scaleInStatus, s.scaleInStatusErr
}

func (s managerNodesStub) SetNodeDrainMode(_ context.Context, req managementusecase.SetNodeDrainModeRequest) (managementusecase.SetNodeDrainModeResponse, error) {
	if s.scaleInDrainReqSink != nil {
		*s.scaleInDrainReqSink = req
	}
	return s.scaleInDrain, s.scaleInDrainErr
}

func (s managerNodesStub) DynamicNodeDiagnostics(_ context.Context, req managementusecase.DynamicNodeDiagnosticsRequest) (managementusecase.DynamicNodeDiagnosticsResponse, error) {
	if s.dynamicNodeDiagnosticsReqSink != nil {
		*s.dynamicNodeDiagnosticsReqSink = req
	}
	return s.dynamicNodeDiagnostics, s.dynamicNodeDiagnosticsErr
}

func (s managerNodesStub) QueryDiagnostics(_ context.Context, req managementusecase.DiagnosticsQueryRequest) (managementusecase.DiagnosticsQueryResponse, error) {
	if s.diagnosticsReqSink != nil {
		*s.diagnosticsReqSink = req
	}
	return s.diagnosticsResponse, s.diagnosticsErr
}

func (s managerNodesStub) CreateDiagnosticsTrackingRule(_ context.Context, req managementusecase.DiagnosticsTrackingCreateRequest) (managementusecase.DiagnosticsTrackingMutationResponse, error) {
	if s.diagnosticsTrackingCreateReqSink != nil {
		*s.diagnosticsTrackingCreateReqSink = req
	}
	return s.diagnosticsTrackingCreateResponse, s.diagnosticsTrackingCreateErr
}

func (s managerNodesStub) ListDiagnosticsTrackingRules(context.Context) (managementusecase.DiagnosticsTrackingListResponse, error) {
	return s.diagnosticsTrackingListResponse, s.diagnosticsTrackingListErr
}

func (s managerNodesStub) DeleteDiagnosticsTrackingRule(_ context.Context, ruleID string) (managementusecase.DiagnosticsTrackingDeleteResponse, error) {
	if s.diagnosticsTrackingDeleteRuleSink != nil {
		*s.diagnosticsTrackingDeleteRuleSink = ruleID
	}
	return s.diagnosticsTrackingDeleteResponse, s.diagnosticsTrackingDeleteErr
}

func (s managerNodesStub) ListBusinessChannels(_ context.Context, req managementusecase.ListBusinessChannelsRequest) (managementusecase.ListBusinessChannelsResponse, error) {
	if s.lastBusinessChannelsRequest != nil {
		*s.lastBusinessChannelsRequest = req
	}
	return s.businessChannels, s.businessChannelsErr
}

func (s managerNodesStub) GetBusinessChannel(_ context.Context, channelID string, channelType int64) (managementusecase.BusinessChannelDetail, error) {
	if s.businessChannelsErr != nil {
		return managementusecase.BusinessChannelDetail{}, s.businessChannelsErr
	}
	return managementusecase.BusinessChannelDetail{
		BusinessChannelListItem: managementusecase.BusinessChannelListItem{ChannelID: channelID, ChannelType: channelType},
	}, nil
}

func (s managerNodesStub) CreateBusinessChannel(_ context.Context, req managementusecase.CreateBusinessChannelRequest) (managementusecase.BusinessChannelDetail, error) {
	if s.businessChannelsErr != nil {
		return managementusecase.BusinessChannelDetail{}, s.businessChannelsErr
	}
	return managementusecase.BusinessChannelDetail{
		BusinessChannelListItem: managementusecase.BusinessChannelListItem{ChannelID: req.ChannelID, ChannelType: req.ChannelType, Ban: req.Ban, Disband: req.Disband, SendBan: req.SendBan},
	}, nil
}

func (s managerNodesStub) UpdateBusinessChannel(_ context.Context, req managementusecase.UpdateBusinessChannelRequest) (managementusecase.BusinessChannelDetail, error) {
	if s.businessChannelsErr != nil {
		return managementusecase.BusinessChannelDetail{}, s.businessChannelsErr
	}
	return managementusecase.BusinessChannelDetail{
		BusinessChannelListItem: managementusecase.BusinessChannelListItem{ChannelID: req.ChannelID, ChannelType: req.ChannelType, Ban: req.Ban, Disband: req.Disband, SendBan: req.SendBan},
	}, nil
}

func (s managerNodesStub) ListBusinessChannelMembers(_ context.Context, req managementusecase.ListBusinessChannelMembersRequest) (managementusecase.ListBusinessChannelMembersResponse, error) {
	if s.lastBusinessChannelMembersRequest != nil {
		*s.lastBusinessChannelMembersRequest = req
	}
	return s.businessChannelMembers, s.businessChannelsErr
}

func (s managerNodesStub) MutateBusinessChannelMembers(_ context.Context, req managementusecase.MutateBusinessChannelMembersRequest) (managementusecase.MutateBusinessChannelMembersResponse, error) {
	if s.lastBusinessChannelMutationRequest != nil {
		*s.lastBusinessChannelMutationRequest = req
	}
	if s.businessChannelMutation.ChannelID != "" {
		return s.businessChannelMutation, s.businessChannelsErr
	}
	if s.businessChannelsErr != nil {
		return managementusecase.MutateBusinessChannelMembersResponse{}, s.businessChannelsErr
	}
	return managementusecase.MutateBusinessChannelMembersResponse{
		ChannelID: req.ChannelID, ChannelType: req.ChannelType, ListKind: req.ListKind,
		RequestedCount: len(req.UIDs), ChangedCount: len(req.UIDs),
	}, nil
}

func (s managerNodesStub) ListRecentConversations(_ context.Context, req managementusecase.RecentConversationsRequest) (managementusecase.RecentConversationsResponse, error) {
	if s.recentConversationsReqSink != nil {
		*s.recentConversationsReqSink = req
	}
	return s.recentConversations, s.recentConversationsErr
}

func (s managerNodesStub) InspectAgentGroup(ctx context.Context, channelID string, threadRootMsgID string) (managementusecase.AgentGroupInspection, error) {
	if s.inspectAgentGroupFn != nil {
		return s.inspectAgentGroupFn(ctx, channelID, threadRootMsgID)
	}
	return managementusecase.AgentGroupInspection{ChannelID: channelID, ChannelType: 12, TargetChannelID: channelID, TargetChannelType: 12}, s.businessChannelsErr
}

func (s managerNodesStub) UpdateAgentGroupPolicy(ctx context.Context, channelID string, req managementusecase.UpdateAgentGroupPolicyRequest) (managementusecase.AgentGroupPolicyInfo, error) {
	if s.updateAgentGroupPolicyFn != nil {
		return s.updateAgentGroupPolicyFn(ctx, channelID, req)
	}
	return managementusecase.AgentGroupPolicyInfo{}, s.businessChannelsErr
}

func (s managerNodesStub) UpdateAgentGroupMemberAttributes(ctx context.Context, channelID string, updates []managementusecase.AgentGroupMemberAttrPatch) error {
	if s.updateAgentGroupMemberAttrsFn != nil {
		return s.updateAgentGroupMemberAttrsFn(ctx, channelID, updates)
	}
	return s.businessChannelsErr
}

func (s managerNodesStub) AddAgentGroupMembers(ctx context.Context, channelID string, specs []managementusecase.AgentGroupMemberAddSpec) (managementusecase.MutateBusinessChannelMembersResponse, error) {
	if s.addAgentGroupMembersFn != nil {
		return s.addAgentGroupMembersFn(ctx, channelID, specs)
	}
	return managementusecase.MutateBusinessChannelMembersResponse{ChannelID: channelID, ChannelType: 12, ListKind: "subscribers", RequestedCount: len(specs), ChangedCount: len(specs)}, s.businessChannelsErr
}

func (s managerNodesStub) ListMessages(ctx context.Context, req managementusecase.ListMessagesRequest) (managementusecase.ListMessagesResponse, error) {
	if s.messagesReqSink != nil {
		*s.messagesReqSink = req
	}
	if s.listMessagesFn != nil {
		return s.listMessagesFn(ctx, req)
	}
	return s.messagesPage, s.messagesErr
}

func (s managerNodesStub) ListConnections(_ context.Context, req managementusecase.ListConnectionsRequest) (managementusecase.ListConnectionsResponse, error) {
	if s.connectionsReqSink != nil {
		*s.connectionsReqSink = req
	}
	resp := s.connectionsPage
	resp.Items = append([]managementusecase.Connection(nil), s.connectionsPage.Items...)
	return resp, s.connectionsErr
}

func (s managerNodesStub) GetConnection(_ context.Context, req managementusecase.GetConnectionRequest) (managementusecase.ConnectionDetail, error) {
	if s.connectionDetailReqSink != nil {
		*s.connectionDetailReqSink = req
	}
	return s.connectionDetail, s.connectionDetailErr
}

func (s managerNodesStub) ListNodePlugins(_ context.Context, nodeID uint64) (managementusecase.NodePluginList, error) {
	if s.pluginListNodeSink != nil {
		*s.pluginListNodeSink = nodeID
	}
	return s.pluginList, s.pluginListErr
}

func (s managerNodesStub) GetNodePlugin(_ context.Context, nodeID uint64, pluginNo string) (managementusecase.Plugin, error) {
	if s.pluginDetailNodeSink != nil {
		*s.pluginDetailNodeSink = nodeID
	}
	if s.pluginDetailNoSink != nil {
		*s.pluginDetailNoSink = pluginNo
	}
	return s.pluginDetail, s.pluginDetailErr
}

func (s managerNodesStub) UpdateNodePluginConfig(_ context.Context, nodeID uint64, pluginNo string, config json.RawMessage) (managementusecase.Plugin, error) {
	if s.pluginConfigUpdateNodeSink != nil {
		*s.pluginConfigUpdateNodeSink = nodeID
	}
	if s.pluginConfigUpdateNoSink != nil {
		*s.pluginConfigUpdateNoSink = pluginNo
	}
	if s.pluginConfigUpdateBodySink != nil {
		*s.pluginConfigUpdateBodySink = string(config)
	}
	return s.pluginMutationDetail, s.pluginMutationErr
}

func (s managerNodesStub) RestartNodePlugin(_ context.Context, nodeID uint64, pluginNo string) (managementusecase.Plugin, error) {
	if s.pluginRestartNodeSink != nil {
		*s.pluginRestartNodeSink = nodeID
	}
	if s.pluginRestartNoSink != nil {
		*s.pluginRestartNoSink = pluginNo
	}
	return s.pluginMutationDetail, s.pluginMutationErr
}

func (s managerNodesStub) UninstallNodePlugin(_ context.Context, nodeID uint64, pluginNo string) error {
	if s.pluginUninstallNodeSink != nil {
		*s.pluginUninstallNodeSink = nodeID
	}
	if s.pluginUninstallNoSink != nil {
		*s.pluginUninstallNoSink = pluginNo
	}
	return s.pluginMutationErr
}

func (s managerNodesStub) ListPluginBindings(_ context.Context, req managementusecase.PluginBindingListRequest) (managementusecase.PluginBindingListResponse, error) {
	if s.pluginBindingListReqSink != nil {
		*s.pluginBindingListReqSink = req
	}
	return s.pluginBindingList, s.pluginBindingListErr
}

func (s managerNodesStub) BindPluginUser(_ context.Context, req managementusecase.PluginBindingMutationRequest) (managementusecase.PluginBindingMutationResponse, error) {
	if s.pluginBindingMutationReqSink != nil {
		*s.pluginBindingMutationReqSink = req
	}
	return s.pluginBindingMutation, s.pluginBindingMutationErr
}

func (s managerNodesStub) UnbindPluginUser(_ context.Context, req managementusecase.PluginBindingMutationRequest) error {
	if s.pluginBindingUnbindReqSink != nil {
		*s.pluginBindingUnbindReqSink = req
	}
	return s.pluginBindingUnbindErr
}

func (s managerNodesStub) AdvanceMessageRetention(_ context.Context, req managementusecase.AdvanceMessageRetentionRequest) (managementusecase.AdvanceMessageRetentionResponse, error) {
	if s.retentionReqSink != nil {
		*s.retentionReqSink = req
	}
	return s.retentionResult, s.retentionErr
}

func (s managerNodesStub) ListUsers(_ context.Context, req managementusecase.ListUsersRequest) (managementusecase.ListUsersResponse, error) {
	if s.usersReqSink != nil {
		*s.usersReqSink = req
	}
	return s.usersPage, s.usersErr
}

func (s managerNodesStub) GetUser(_ context.Context, _ string) (managementusecase.UserDetail, error) {
	return s.userDetail, s.userDetailErr
}

func (s managerNodesStub) KickUser(_ context.Context, req managementusecase.KickUserRequest) (managementusecase.KickUserResponse, error) {
	if s.kickUserReqSink != nil {
		*s.kickUserReqSink = req
	}
	return s.kickUserResponse, s.kickUserErr
}

func (s managerNodesStub) ResetUserToken(_ context.Context, req managementusecase.ResetUserTokenRequest) (managementusecase.ResetUserTokenResponse, error) {
	if s.resetUserTokenReqSink != nil {
		*s.resetUserTokenReqSink = req
	}
	return s.resetUserTokenResponse, s.resetUserTokenErr
}

func (s managerNodesStub) ListSystemUsers(context.Context) (managementusecase.ListSystemUsersResponse, error) {
	return s.systemUsers, s.systemUsersErr
}

func (s managerNodesStub) AddSystemUsers(_ context.Context, req managementusecase.MutateSystemUsersRequest) (managementusecase.MutateSystemUsersResponse, error) {
	if s.systemUsersAddReq != nil {
		*s.systemUsersAddReq = req
	}
	return s.systemUsersMutation, s.systemUsersMutationErr
}

func (s managerNodesStub) RemoveSystemUsers(_ context.Context, req managementusecase.MutateSystemUsersRequest) (managementusecase.MutateSystemUsersResponse, error) {
	if s.systemUsersRemoveReq != nil {
		*s.systemUsersRemoveReq = req
	}
	return s.systemUsersMutation, s.systemUsersMutationErr
}

func jsonEqual(got, want string) bool {
	var gotValue any
	var wantValue any
	if err := json.Unmarshal([]byte(got), &gotValue); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		return false
	}
	return deepEqualJSON(gotValue, wantValue)
}

func deepEqualJSON(a, b any) bool {
	encodedA, err := json.Marshal(a)
	if err != nil {
		return false
	}
	encodedB, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return bytes.Equal(encodedA, encodedB)
}
