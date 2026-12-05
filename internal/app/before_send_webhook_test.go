package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	runtimewebhook "github.com/WuKongIM/WuKongIM/internal/runtime/webhook"
	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/codec"
	"github.com/stretchr/testify/require"
)

func TestBeforeSendWebhookDefaultsAndIndependentWiring(t *testing.T) {
	cfg, err := NormalizeWebhookConfig(WebhookConfig{})
	require.NoError(t, err)
	require.False(t, cfg.BeforeSend.Enabled)
	require.Equal(t, 500*time.Millisecond, cfg.BeforeSend.Timeout)
	require.Equal(t, 256, cfg.BeforeSend.MaxInFlight)
	require.Equal(t, "deny", cfg.BeforeSend.OnTimeout)
	require.Equal(t, "deny", cfg.BeforeSend.OnError)

	pluginConfig := PluginConfig{}
	pluginConfig.SetEnableExplicit(true)
	app, err := newTestApp(t, Config{DataDir: t.TempDir(), Plugin: pluginConfig,
		Webhook: WebhookConfig{BeforeSend: BeforeSendWebhookConfig{Enabled: true, HTTPAddr: "https://business.example/hook"}},
	}, WithCluster(&fakeCluster{}), WithGateway(nil))
	require.NoError(t, err)
	require.Nil(t, app.plugins)
	require.Nil(t, app.webhook)
	require.NotNil(t, app.beforeSendWebhook)
	// Oversized input proves the configured admission runs before either HTTP
	// or the unwired authority submitter, even when plugin hooks are skipped.
	result, err := app.Messages().Send(context.Background(), message.SendCommand{
		FromUID: "u1", ChannelID: "g1", ChannelType: 2, SkipPluginHooks: true, Payload: make([]byte, codec.PayloadMaxSize+1),
	})
	require.NoError(t, err)
	require.Equal(t, message.ReasonInvalidRequest, result.Reason)
}

func TestBeforeSendWebhookSecretInheritanceAndOverride(t *testing.T) {
	for _, tc := range []struct {
		name             string
		webhookSecret    string
		beforeSendSecret string
		wantSecret       string
	}{
		{
			name:             "inherits webhook.secret when before_send.secret is empty",
			webhookSecret:    "shared-webhook-secret",
			beforeSendSecret: "",
			wantSecret:       "shared-webhook-secret",
		},
		{
			name:             "uses dedicated before_send.secret over webhook.secret",
			webhookSecret:    "shared-webhook-secret",
			beforeSendSecret: "dedicated-before-send-secret",
			wantSecret:       "dedicated-before-send-secret",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotTimestamp string
			var gotSignature string
			var gotBody []byte
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotTimestamp = r.Header.Get(runtimewebhook.HeaderTimestamp)
				gotSignature = r.Header.Get(runtimewebhook.HeaderSignature)
				var err error
				gotBody, err = io.ReadAll(r.Body)
				require.NoError(t, err)
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"allow":false,"reason_code":201}`))
			}))
			defer srv.Close()

			app, err := newTestApp(t, Config{
				DataDir: t.TempDir(),
				Webhook: WebhookConfig{
					Secret: tc.webhookSecret,
					BeforeSend: BeforeSendWebhookConfig{
						Enabled:  true,
						HTTPAddr: srv.URL + "/hook",
						Secret:   tc.beforeSendSecret,
					},
				},
			}, WithCluster(&fakeCluster{}), WithGateway(nil))
			require.NoError(t, err)

			result, err := app.Messages().Send(context.Background(), message.SendCommand{
				FromUID: "u1", ChannelID: "g1", ChannelType: 2, SkipPluginHooks: true, Payload: []byte("hello"),
			})
			require.NoError(t, err)
			require.EqualValues(t, 201, result.Reason)
			require.NotEmpty(t, gotTimestamp)

			mac := hmac.New(sha256.New, []byte(tc.wantSecret))
			mac.Write([]byte(gotTimestamp))
			mac.Write([]byte{'.'})
			mac.Write(gotBody)
			require.Equal(t, "sha256="+hex.EncodeToString(mac.Sum(nil)), gotSignature)
		})
	}
}

func TestNormalizeWebhookConfigRejectsWhitespaceOnlySecrets(t *testing.T) {
	_, err := NormalizeWebhookConfig(WebhookConfig{Secret: "   "})
	require.ErrorIs(t, err, ErrInvalidConfig)

	_, err = NormalizeWebhookConfig(WebhookConfig{BeforeSend: BeforeSendWebhookConfig{Secret: "\t "}})
	require.ErrorIs(t, err, ErrInvalidConfig)
}
