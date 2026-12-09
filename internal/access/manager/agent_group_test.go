package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	channelusecase "github.com/WuKongIM/WuKongIM/internal/usecase/channel"
	managementusecase "github.com/WuKongIM/WuKongIM/internal/usecase/management"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

func TestManagerAgentGroupRoutesFailureModesAndContracts(t *testing.T) {
	t.Run("rejects non-12 channel_type and invalid thread_root_message_id", func(t *testing.T) {
		srv := authenticatedManagerHandler(t, Options{Management: managerNodesStub{}})

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manager/channels/2/room-1/agent-group", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
		}

		rec2 := httptest.NewRecorder()
		srv.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/manager/channels/12/room-1/agent-group?thread_root_message_id=not-a-num", nil))
		if rec2.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", rec2.Code, rec2.Body.String())
		}
	})

	t.Run("write endpoints require cluster.channel:w permission", func(t *testing.T) {
		srv := New(Options{
			Management: managerNodesStub{},
			Auth: testAuthConfig([]UserConfig{{
				Username: "reader",
				Password: "secret",
				Permissions: []PermissionConfig{{
					Resource: "cluster.channel",
					Actions:  []string{"r"},
				}},
			}}),
		})
		token := loginTestManagerUser(t, srv.Engine(), "reader", "secret")

		for _, tc := range []struct {
			method string
			path   string
			body   string
		}{
			{http.MethodPatch, "/manager/channels/12/room-1/agent-group/policy", `{"max_consecutive_agent_turns":8,"max_hop_depth":4}`},
			{http.MethodPost, "/manager/channels/12/room-1/agent-group/member-attributes", `{"updates":[{"uid":"a1","wake_mode":"always"}]}`},
			{http.MethodPost, "/manager/channels/12/room-1/agent-group/members/add", `{"member_specs":[{"uid":"a2","role":"agent"}]}`},
		} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			srv.Engine().ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s status = %d, want 403; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("restore maintenance blocks agent-group routes", func(t *testing.T) {
		srv := authenticatedManagerHandler(t, Options{
			Management:  managerNodesStub{},
			Maintenance: func() bool { return true },
		})
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manager/channels/12/room-1/agent-group", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("maps actor_kind_immutable 409 and member_not_found 404", func(t *testing.T) {
		stub := managerNodesStub{
			updateAgentGroupMemberAttrsFn: func(context.Context, string, []managementusecase.AgentGroupMemberAttrPatch) error {
				return channelusecase.ErrAgentGroupActorKindImmutable
			},
		}
		srv := authenticatedManagerHandler(t, Options{Management: stub})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/manager/channels/12/room-1/agent-group/member-attributes",
			bytes.NewBufferString(`{"updates":[{"uid":"a1","actor_kind":"human","wake_mode":"always"}]}`))
		req.Header.Set("Content-Type", "application/json")
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}

		stub2 := managerNodesStub{
			inspectAgentGroupFn: func(context.Context, string, string) (managementusecase.AgentGroupInspection, error) {
				return managementusecase.AgentGroupInspection{}, metadb.ErrNotFound
			},
		}
		srv2 := authenticatedManagerHandler(t, Options{Management: stub2})
		rec2 := httptest.NewRecorder()
		srv2.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/manager/channels/12/missing/agent-group", nil))
		if rec2.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", rec2.Code, rec2.Body.String())
		}
	})

	t.Run("messages endpoint serializes agent_routing with decimal causation_msg_id", func(t *testing.T) {
		const bigCausation uint64 = 9007199254740993888
		stub := managerNodesStub{
			listMessagesFn: func(context.Context, managementusecase.ListMessagesRequest) (managementusecase.ListMessagesResponse, error) {
				return managementusecase.ListMessagesResponse{
					Items: []managementusecase.Message{{
						MessageID:   9007199254740993999,
						MessageSeq:  3,
						ChannelID:   "room-1",
						ChannelType: 12,
						FromUID:     "agent:coder",
						Timestamp:   1700000000,
						Payload:     []byte(`{"type":1,"content":"hi"}`),
						AgentRouting: &managementusecase.AgentRoutingInfo{
							WakeUIDs:       []string{"agent:reviewer"},
							TraceID:        "tr-1",
							CausationMsgID: bigCausation,
							HopDepth:       2,
						},
					}},
				}, nil
			},
		}
		srv := authenticatedManagerHandler(t, Options{Management: stub})
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/manager/messages?channel_id=room-1&channel_type=12", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var out struct {
			Items []struct {
				MessageID    string `json:"message_id"`
				AgentRouting *struct {
					WakeUIDs       []string `json:"wake_uids"`
					TraceID        string   `json:"trace_id"`
					CausationMsgID string   `json:"causation_msg_id"`
					HopDepth       uint16   `json:"hop_depth"`
				} `json:"agent_routing"`
			} `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if len(out.Items) != 1 || out.Items[0].AgentRouting == nil {
			t.Fatalf("missing agent_routing in response: %s", rec.Body.String())
		}
		ar := out.Items[0].AgentRouting
		if ar.CausationMsgID != "9007199254740993888" || ar.TraceID != "tr-1" || ar.HopDepth != 2 {
			t.Fatalf("unexpected agent_routing: %+v", ar)
		}
	})
}

func loginTestManagerUser(t *testing.T, handler http.Handler, username, password string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/manager/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	var resp loginResponseBody
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	return resp.AccessToken
}
