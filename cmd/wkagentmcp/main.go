package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "watch" {
		cfg, err := parseWatchConfig(args[1:], getenv, stderr)
		if err != nil {
			if stderr != nil {
				_, _ = fmt.Fprintf(stderr, "wkagentmcp watch: %v\n", err)
			}
			return 2
		}
		return runWatch(ctx, cfg, stdout, stderr)
	}

	cfg, err := parseConfig(args, getenv, stderr)
	if err != nil {
		if stderr != nil {
			_, _ = fmt.Fprintf(stderr, "wkagentmcp: %v\n", err)
		}
		return 2
	}

	api := NewProductAPIClient(cfg.APIURL, cfg.APIToken, cfg.RequestTimeout)
	ws := NewWSAgentSession(cfg, api, stderr)
	var (
		sub   <-chan InboxItem
		unsub func()
	)
	if cfg.EnableClaudeChannel {
		sub, unsub = ws.Subscribe(max(cfg.InboxSize, defaultInboxSize))
		defer unsub()
	}
	if err := ws.Start(ctx); err != nil {
		if stderr != nil {
			_, _ = fmt.Fprintf(stderr, "wkagentmcp: startup failed: %v\n", err)
		}
		return 1
	}
	defer ws.Close()

	initializedCh := make(chan struct{})
	var initOnce sync.Once
	var onInitialized func()
	if cfg.EnableClaudeChannel {
		onInitialized = func() {
			initOnce.Do(func() { close(initializedCh) })
		}
	}

	server := NewMCPServer(cfg, api, ws, onInitialized)
	switch cfg.Transport {
	case "stdio":
		var transport mcp.Transport = &mcp.StdioTransport{}
		var pusherDone chan struct{}
		if cfg.EnableClaudeChannel {
			chTransport := newClaudeChannelTransport(transport)
			transport = chTransport
			pusherCtx, cancelPusher := context.WithCancel(ctx)
			pusherDone = make(chan struct{})
			go func() {
				defer close(pusherDone)
				runClaudeChannelPusher(pusherCtx, initializedCh, sub, chTransport, cfg.UID, cfg.ChannelID, cfg.IncludeSelf, stderr)
			}()
			defer func() {
				cancelPusher()
				<-pusherDone
			}()
		}
		if err := server.Run(ctx, transport); err != nil && !errors.Is(err, context.Canceled) {
			if stderr != nil {
				_, _ = fmt.Fprintf(stderr, "wkagentmcp: stdio server stopped: %v\n", err)
			}
			return 1
		}
		return 0
	case "http":
		if err := runStreamableHTTP(ctx, cfg.ListenAddr, server, ws, stderr); err != nil && !errors.Is(err, context.Canceled) {
			if stderr != nil {
				_, _ = fmt.Fprintf(stderr, "wkagentmcp: http server stopped: %v\n", err)
			}
			return 1
		}
		return 0
	default:
		return 2
	}
}

func runStreamableHTTP(ctx context.Context, listenAddr string, server *mcp.Server, ws *WSAgentSession, stderr io.Writer) error {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}
	return serveStreamableHTTP(ctx, ln, server, ws, stderr)
}

func serveStreamableHTTP(ctx context.Context, ln net.Listener, server *mcp.Server, ws *WSAgentSession, stderr io.Writer) error {
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{
		Stateless:      true,
		JSONResponse:   true,
		SessionTimeout: 10 * time.Minute,
	})
	mux := http.NewServeMux()
	mux.Handle("/mcp", http.NewCrossOriginProtection().Handler(handler))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ready":        true,
			"ws_connected": ws != nil && ws.Connected(),
		})
	})

	if stderr != nil {
		_, _ = fmt.Fprintf(stderr, "wkagentmcp: listening on http://%s/mcp\n", ln.Addr().String())
	}
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
