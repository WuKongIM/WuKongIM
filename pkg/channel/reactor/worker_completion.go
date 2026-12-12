package reactor

import "github.com/WuKongIM/WuKongIM/pkg/channel/worker"

func (r *Reactor) handleWorkerResult(event Event) {
	switch event.Worker.Kind {
	case worker.TaskQuorumInstall:
		r.handleQuorumInstallResult(event.Worker)
	case worker.TaskQuorumMQTTAnchor:
		r.handleQuorumMQTTAnchorResult(event.Worker)
	case worker.TaskQuorumMQTTRetirement:
		r.handleQuorumMQTTRetirementResult(event.Worker)
	case worker.TaskQuorumCommit:
		r.handleQuorumCommitResult(event.Worker)
	case worker.TaskQuorumResolvePending:
		r.handleQuorumResolvePendingResult(event.Worker)
	case worker.TaskStoreAppend:
		r.handleStoreAppendResult(event.Worker)
	case worker.TaskStoreLoad, worker.TaskColdStoreLoad:
		r.handleStoreLoadResult(event.Worker)
	case worker.TaskStoreReadLog:
		r.handleStoreReadLogResult(event.Worker)
	case worker.TaskStoreLookupMessage:
		r.handleStoreLookupMessageResult(event.Worker)
	case worker.TaskStoreMQTTSource:
		r.handleStoreMQTTSourceResult(event.Worker)
	case worker.TaskStoreMQTTReplay:
		r.handleStoreMQTTReplayResult(event.Worker)
	case worker.TaskStoreMQTTPlan:
		r.handleStoreMQTTPlanResult(event.Worker)
	case worker.TaskStoreWillReceipt:
		r.handleStoreWillReceiptResult(event.Worker)
	case worker.TaskStoreCheckpoint:
		r.handleStoreCheckpointResult(event.Worker)
	case worker.TaskStoreClose:
	case worker.TaskStoreRetention:
		r.handleStoreRetentionResult(event.Worker)
	case worker.TaskRPCPull:
		r.handleRPCPullResult(event.Worker)
	case worker.TaskStoreApply:
		r.handleStoreApplyResult(event.Worker)
	case worker.TaskRPCAck:
		r.handleRPCAckResult(event.Worker)
	case worker.TaskRPCPullHint:
		r.handleRPCPullHintResult(event.Worker)
	case worker.TaskMetaResolve:
		r.handleMetaResolveResult(event.Worker)
	case worker.TaskColdMetaResolve:
		r.handleColdMetaResolveResult(event.Worker)
	}
}
