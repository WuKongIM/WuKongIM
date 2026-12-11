package controller

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/fsm"
	controllerraft "github.com/WuKongIM/WuKongIM/pkg/controller/raft"
	"github.com/WuKongIM/WuKongIM/pkg/controller/server"
	cv2sync "github.com/WuKongIM/WuKongIM/pkg/controller/sync"
)

// Voter state files are bounded-lag checkpoints of WAL-recoverable state, so a
// Controller entry costs one WAL fsync instead of eight (issue #1098). Raft
// checkpoints before WAL compaction and on shutdown; these bound replay.
const (
	voterStateCheckpointEntries  = 4096
	voterStateCheckpointInterval = 30 * time.Second
)

func (r *Runtime) startVoter(ctx context.Context) error {
	sm, err := fsm.New(r.store, fsm.WithCheckpointPolicy(voterStateCheckpointEntries, voterStateCheckpointInterval))
	if err != nil {
		return err
	}
	transport := r.cfg.RaftTransport
	if transport == nil {
		transport = noopRaftTransport{}
	}
	service, err := controllerraft.NewService(controllerraft.Config{
		NodeID:                 r.cfg.NodeID,
		Peers:                  r.raftPeers(),
		AllowBootstrap:         r.cfg.AllowBootstrap,
		RaftDir:                filepath.Join(r.cfg.StateDir, "raft"),
		StateMachine:           sm,
		Transport:              transport,
		Observer:               r.cfg.RaftObserver,
		TaskTransitionObserver: r.cfg.TaskTransitionObserver,
		TickInterval:           r.cfg.TickInterval,
		Logger:                 r.cfg.Logger,
	})
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.sm, r.raft = sm, service
	r.mu.Unlock()
	if err := service.Start(ctx); err != nil {
		r.mu.Lock()
		r.sm, r.raft = nil, nil
		r.mu.Unlock()
		return err
	}
	srv, err := server.New(server.Config{StateSource: sm, Proposer: service, Now: r.cfg.Now})
	if err != nil {
		_ = service.Stop()
		return err
	}
	syncServer := r.newStateSyncServer()
	r.mu.Lock()
	r.server = srv
	r.syncServer = syncServer
	r.mu.Unlock()
	if len(r.cfg.Voters) > 1 {
		if meta := sm.Metadata(); meta.Revision != 0 && meta.SlotCount >= int(r.cfg.InitialSlotCount) {
			if err := r.publishFromState(ctx); err != nil {
				_ = service.Stop()
				return err
			}
		}
		r.startRefreshLoop()
		return nil
	}
	if err := r.bootstrapIfNeeded(ctx); err != nil {
		_ = service.Stop()
		return err
	}
	if err := r.publishFromState(ctx); err != nil {
		_ = service.Stop()
		return err
	}
	r.startRefreshLoop()
	return nil
}

func (r *Runtime) startMirror(ctx context.Context) error {
	client := r.cfg.SyncClient
	if client == nil {
		if r.cfg.SyncPeers == nil {
			return errors.New("controller: mirror sync peers required")
		}
		client = cv2sync.NewClient(cv2sync.ClientConfig{
			ClusterID: r.cfg.ClusterID,
			Store:     r.store,
			Peers:     r.cfg.SyncPeers,
		})
	}
	srv, err := server.New(server.Config{SyncClient: syncClientAdapter{client: client}})
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.server = srv
	r.syncClient = client
	r.mu.Unlock()
	if err := srv.SyncOnce(ctx); err != nil {
		return err
	}
	if err := r.publishState(srv.LocalState()); err != nil {
		return err
	}
	r.startRefreshLoop()
	return nil
}
