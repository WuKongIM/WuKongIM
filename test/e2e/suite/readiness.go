//go:build e2e

package suite

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	wkclient "github.com/WuKongIM/WuKongIM/pkg/client"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

const readyPollInterval = 100 * time.Millisecond

// readyProbeTimeout bounds each individual HTTP/TCP readiness probe attempt so
// a single stalled loopback connection retries instead of consuming the entire
// outer readiness deadline. Tests may shorten it.
var readyProbeTimeout = 3 * time.Second

func newReadyHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}
}

// HTTPObservation captures the last observed HTTP status/body pair from a probe.
type HTTPObservation struct {
	StatusCode int
	Body       string
}

// WaitWKProtoReady waits until a real WKProto handshake succeeds on the address.
func WaitWKProtoReady(ctx context.Context, addr string) error {
	return waitWKProtoReady(ctx, addr, nil)
}

func waitWKProtoReady(ctx context.Context, addr string, process *NodeProcess) error {
	ticker := time.NewTicker(readyPollInterval)
	defer ticker.Stop()
	processDone := process.Done()

	uid, deviceID, token := "e2e-ready", "e2e-ready-device", ""
	tokenRegistered := process == nil || process.Spec.APIAddr == ""
	if !tokenRegistered {
		uid = fmt.Sprintf("e2e-ready-%d", process.Spec.ID)
		deviceID = uid + "-device"
		token = uid + "-token"
	}
	var lastErr error
	for {
		if err := processReadinessExitError(process, "WKProto readiness"); err != nil {
			return err
		}
		if !tokenRegistered {
			attemptCtx, cancelAttempt := context.WithTimeout(ctx, readyProbeTimeout)
			regErr := RegisterUserToken(attemptCtx, process.Spec.APIAddr, uid, token)
			cancelAttempt()
			if regErr != nil {
				// Never include registration payloads or a server echo in diagnostics.
				lastErr = fmt.Errorf("WKProto readiness token registration failed")
			} else {
				tokenRegistered = true
			}
		}
		if tokenRegistered {
			client, err := wkclient.New(wkclient.Config{Addr: addr, OperationTimeout: defaultWKProtoTimeout})
			if err != nil {
				return err
			}
			_, err = client.Connect(ctx, wkclient.ConnectOptions{UID: uid, DeviceID: deviceID, DeviceFlag: frame.APP, Token: token})
			_ = client.Close()
			if err == nil {
				return nil
			}
			lastErr = err
		}

		select {
		case <-ctx.Done():
			if lastErr != nil {
				return lastErr
			}
			return ctx.Err()
		case <-processDone:
			return processReadinessExitErrorAfterDone(process, "WKProto readiness")
		case <-ticker.C:
		}
	}
}

// WaitHTTPReady waits until the HTTP endpoint starts returning status 200.
func WaitHTTPReady(ctx context.Context, addr, path string) error {
	_, err := waitHTTPReadyDetailed(ctx, addr, path)
	return err
}

// WaitHTTPReady waits for HTTP readiness while also failing when this child exits.
func (p *NodeProcess) WaitHTTPReady(ctx context.Context, addr, path string) (HTTPObservation, error) {
	return waitHTTPReadyDetailedForProcess(ctx, addr, path, p)
}

// WaitWKProtoReady registers a dedicated token through this node's public API
// before probing its real authenticated handshake, and fails when the child exits.
func (p *NodeProcess) WaitWKProtoReady(ctx context.Context, addr string) error {
	return waitWKProtoReady(ctx, addr, p)
}

// WaitTCPReady waits until a TCP listener accepts a connection on addr.
func WaitTCPReady(ctx context.Context, addr string) error {
	ticker := time.NewTicker(readyPollInterval)
	defer ticker.Stop()

	var lastErr error
	for {
		attemptCtx, cancelAttempt := context.WithTimeout(ctx, readyProbeTimeout)
		dialer := net.Dialer{}
		conn, err := dialer.DialContext(attemptCtx, "tcp", addr)
		cancelAttempt()
		if err == nil {
			_ = conn.Close()
			return nil
		}
		lastErr = err

		select {
		case <-ctx.Done():
			if lastErr != nil {
				return lastErr
			}
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func waitHTTPReadyDetailed(ctx context.Context, addr, path string) (HTTPObservation, error) {
	return waitHTTPReadyDetailedForProcess(ctx, addr, path, nil)
}

func waitHTTPReadyDetailedForProcess(ctx context.Context, addr, path string, process *NodeProcess) (HTTPObservation, error) {
	ticker := time.NewTicker(readyPollInterval)
	defer ticker.Stop()
	processDone := process.Done()

	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	client := newReadyHTTPClient()
	var (
		lastErr error
		lastObs HTTPObservation
	)
	for {
		if err := processReadinessExitError(process, "HTTP readiness"); err != nil {
			return lastObs, err
		}
		attemptCtx, cancelAttempt := context.WithTimeout(ctx, readyProbeTimeout)
		req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, "http://"+addr+path, nil)
		if err != nil {
			cancelAttempt()
			return lastObs, err
		}

		resp, err := client.Do(req)
		if err == nil {
			body, readErr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			cancelAttempt()
			if readErr != nil {
				lastErr = readErr
			} else {
				lastObs = HTTPObservation{
					StatusCode: resp.StatusCode,
					Body:       strings.TrimSpace(string(body)),
				}
				if resp.StatusCode == http.StatusOK {
					return lastObs, nil
				}
				lastErr = fmt.Errorf("http readiness %s returned %d: %s", path, resp.StatusCode, lastObs.Body)
			}
		} else {
			cancelAttempt()
			lastErr = err
		}

		select {
		case <-ctx.Done():
			if lastErr != nil {
				return lastObs, lastErr
			}
			return lastObs, ctx.Err()
		case <-processDone:
			return lastObs, processReadinessExitErrorAfterDone(process, "HTTP readiness")
		case <-ticker.C:
		}
	}
}

func processReadinessExitError(process *NodeProcess, readiness string) error {
	if process == nil {
		return nil
	}
	err, exited := process.ExitResult()
	if !exited {
		return nil
	}
	if err != nil {
		return fmt.Errorf("process exited before %s: %w", readiness, err)
	}
	return fmt.Errorf("process exited before %s", readiness)
}

func processReadinessExitErrorAfterDone(process *NodeProcess, readiness string) error {
	if err := processReadinessExitError(process, readiness); err != nil {
		return err
	}
	return fmt.Errorf("process exited before %s", readiness)
}

// RegisterUserToken provisions an APP device token through the public product
// HTTP API, so scenario WKProto clients authenticate without disabling token
// auth. Errors never include the payload or a server echo of the token.
func RegisterUserToken(ctx context.Context, apiAddr, uid, token string) error {
	_, err := PostJSON(ctx, "http://"+apiAddr+"/user/token", map[string]any{
		"uid": uid, "token": token, "device_flag": frame.APP, "device_level": 1,
	}, nil)
	if err != nil {
		return fmt.Errorf("register WKProto token for %s failed", uid)
	}
	return nil
}
