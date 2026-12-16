package chatlifecycle

import (
	"container/heap"
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"math/bits"
	"runtime/trace"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	wkclient "github.com/WuKongIM/WuKongIM/pkg/client"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

const relationshipLogicalBase = uint64(1) << 62

const (
	maxActivityRouteScans = 64
	activityRouteDeferral = time.Nanosecond
	// lifecycleApprovalReplayRetention covers twelve maximum five-second
	// coordinator control rounds after one completed reheat admission.
	lifecycleApprovalReplayRetention = time.Minute
	// lifecycleApprovalReplayCapacity covers every member of the one fixed
	// cohort completing inside the same retained retry window.
	lifecycleApprovalReplayCapacity = lifecycleCohortSize
	// completionFairnessQuantum bounds each completion batch and consecutive
	// SEND work before yielding to session drains and rechecking completions.
	completionFairnessQuantum = 32
	// grantDispatchTolerance permits ten subsecond scheduler intervals of
	// jitter. Older primary arrivals become explicit under-delivery instead of
	// accumulating into a catch-up burst after a stalled load generator.
	grantDispatchTolerance = 10 * workerTrafficAdvanceCadence
)

var (
	errEngineConfig          = errors.New("chat lifecycle engine: configuration is invalid")
	errEngineRunning         = errors.New("chat lifecycle engine: already running")
	errEngineNotRunning      = errors.New("chat lifecycle engine: not running")
	errEngineNotDrained      = errors.New("chat lifecycle engine: admitted work is not drained")
	errSchedulerClock        = errors.New("chat lifecycle scheduler: clock moved backwards or login credit overflowed")
	errGroupRouteUnavailable = errors.New("chat lifecycle engine: group route is temporarily unavailable")
)

// EngineConfig fixes every local retained-state and per-advance work bound.
type EngineConfig struct {
	Clock     SessionClock
	Sessions  *SessionPool
	Schedule  ScheduleModel
	Graph     RelationshipGraph
	Traffic   TrafficModel
	Generator *TrafficGenerator
	Retry     RetryPolicy
	Verifier  *Verifier
	Evidence  *EvidenceRecorder
	// EnableDriverDiagnostics retains fixed first-miss timing prefixes for local
	// diagnosis. Additional enabled clock reads are a diagnostic confound.
	EnableDriverDiagnostics bool
	// DriverCPUClockProbe is an optional independent process-CPU observation.
	// It requires the explicit driver diagnostic opt-in and is nil by default.
	DriverCPUClockProbe func() DriverCPUClockSample
	// DriverYieldClockProbe optionally supplies nonblocking monotonic nanoseconds
	// for owner-only Gosched observation. It requires driver diagnostics; nil
	// uses an enabled-only monotonic origin, outside the business SessionClock.
	DriverYieldClockProbe func() (int64, bool)
	// EnableDriverAdmissionDiagnostics selects the independent SDK child and
	// requires the explicit driver parent; it never changes workload admission.
	EnableDriverAdmissionDiagnostics bool
	// DriverAdmissionClockProbe is a trusted nonblocking, concurrency-safe
	// monotonic observation, independent of SessionClock and the yield probe.
	DriverAdmissionClockProbe func() (int64, bool)
	// WorkerID is this engine's zero-based worker partition.
	WorkerID uint64
	// WorkerCount must match the workload and identity partition count.
	WorkerCount uint64

	CommandCapacity   int
	WorkCapacity      int
	RetryCapacity     int
	InflightCapacity  int
	MaxWorkPerAdvance int
	// AttemptTimeout is the wait budget for each hot SENDACK attempt and retry,
	// independently of the percentile latency limits.
	AttemptTimeout time.Duration
	// FirstAttemptTimeout overrides only attempt zero across all traffic classes.
	// Zero retains the existing hot/cold policy; retries never inherit it.
	FirstAttemptTimeout time.Duration
	// ColdAttemptTimeout is the retry deadline for the deterministic first
	// person-channel create and an all-node-proven cold reheat.
	ColdAttemptTimeout time.Duration
	// ActivityEligibilityWindow bounds how long a due mandatory initial,
	// revisit, or canary SEND may wait for an eligible online route.
	ActivityEligibilityWindow time.Duration
}

// EngineSnapshot is constant-size worker runtime evidence.
type EngineSnapshot struct {
	Running                    bool
	Generation                 uint64
	WorkerID                   uint64
	WorkerCount                uint64
	OnlineTarget               int
	ActiveLoops                int
	ActiveSteps                int
	Online                     int
	LoginStarting              int
	Closing                    int
	TrafficReady               int
	FactoryFailed              uint64
	FactoryCanceled            uint64
	ConnectStarted             uint64
	ConnectCompleted           uint64
	ConnectFailed              uint64
	ConnectCanceled            uint64
	SyncStarted                uint64
	SyncCompleted              uint64
	SyncFailed                 uint64
	SyncCanceled               uint64
	GatewayConnectLatency      WorkerHistogramSnapshot
	ConversationSyncLatency    WorkerHistogramSnapshot
	ConversationSyncThresholds LatencyThresholdCounters
	SendPendingToWriteLatency  WorkerHistogramSnapshot
	SendWriteToAckLatency      WorkerHistogramSnapshot
	// MetaCreatePersonByHashSlot counts successful unique first person SENDs
	// without retaining channel identities or history-sized state.
	MetaCreatePersonByHashSlot MetaCreateHashSlotCounts
	// MetaCreateGroupByHashSlot counts fixed-catalog groups after their first
	// successful SEND proves that runtime metadata was actually required.
	MetaCreateGroupByHashSlot MetaCreateHashSlotCounts
	QueueCurrent              int
	FutureCurrent             int
	ActivityCurrent           int
	// DeferredGroupRoutes counts accepted primary grants waiting for a fixed-roster route.
	DeferredGroupRoutes     int
	ActivityUnderDelivered  uint64
	ActivityFutureCanceled  uint64
	ActivityPlannedCanceled uint64
	QueuePeak               int
	QueueCapacity           int
	RetryQueueDepth         int
	RetryQueuePeak          int
	RetryQueueCapacity      int
	InflightCurrent         int
	InflightPeak            int
	InflightCapacity        int
	// AdmissionPending owns queued or executing local SDK submissions until
	// their result rejoins the owner; queued submissions are not verifier SENDs.
	AdmissionPending           int
	TransportQueueDepth        int
	TransportQueueCapacity     int
	TransportInflight          int
	TransportAdmissionRejected uint64
	RelationshipLookback       int
	ActiveLifecycleTimers      int
	ActiveHotChannels          int
	PendingHotChannels         int
	ColdEvidencePending        int
	LoginPlannedNew            uint64
	LoginPlannedReturning      uint64
	LoginAdmittedNew           uint64
	LoginAdmittedReturning     uint64
	LoginCompletedNew          uint64
	LoginCompletedReturning    uint64
	LoginSkipped               uint64
	LoginReplacements          uint64
	SessionsExpired            uint64
	SessionCloseReasons        SessionCloseReasonSnapshot
	RetryAttempts              uint64
	FinalFailures              uint64
	HarnessInvalid             uint64
	CommandSaturation          uint64
	CompletionQueueDepth       int
	CompletionQueueCapacity    int
	Classification             SyncClassification
	NextFutureAt               time.Time
	NextRetryAt                time.Time

	LifecycleApprovalRejections LifecycleApprovalRejectionSnapshot
}

// LifecycleApprovalRejectionSnapshot is a closed, identity-free diagnostic
// projection for an exact lifecycle reheat lease rejected by the Engine owner.
type LifecycleApprovalRejectionSnapshot struct {
	MissingTimer   uint64 `json:"missing_timer"`
	InvalidShape   uint64 `json:"invalid_shape"`
	TimerFence     uint64 `json:"timer_fence"`
	ActivityFence  uint64 `json:"activity_fence"`
	Invalidated    uint64 `json:"invalidated"`
	FenceExhausted uint64 `json:"fence_exhausted"`
	Deadline       uint64 `json:"deadline"`
	ReplayExpired  uint64 `json:"replay_expired"`
	ReplayMismatch uint64 `json:"replay_mismatch"`
}

type lifecycleApprovalRejection uint8

const (
	lifecycleApprovalMissingTimer lifecycleApprovalRejection = iota + 1
	lifecycleApprovalInvalidShape
	lifecycleApprovalTimerToken
	lifecycleApprovalActivityVersion
	lifecycleApprovalInvalidated
	lifecycleApprovalFenceExhausted
	lifecycleApprovalDeadline
	lifecycleApprovalReplayExpired
	lifecycleApprovalReplayMismatch
)

func (s *LifecycleApprovalRejectionSnapshot) increment(reason lifecycleApprovalRejection) {
	var counter *uint64
	switch reason {
	case lifecycleApprovalMissingTimer:
		counter = &s.MissingTimer
	case lifecycleApprovalInvalidShape:
		counter = &s.InvalidShape
	case lifecycleApprovalTimerToken:
		counter = &s.TimerFence
	case lifecycleApprovalActivityVersion:
		counter = &s.ActivityFence
	case lifecycleApprovalInvalidated:
		counter = &s.Invalidated
	case lifecycleApprovalFenceExhausted:
		counter = &s.FenceExhausted
	case lifecycleApprovalDeadline:
		counter = &s.Deadline
	case lifecycleApprovalReplayExpired:
		counter = &s.ReplayExpired
	case lifecycleApprovalReplayMismatch:
		counter = &s.ReplayMismatch
	}
	if counter != nil {
		*counter = saturatingIncrement(*counter)
	}
}

// EngineStepSnapshot is one bounded orchestration result. Login counters
// distinguish requested shape from actual admission and completed sync.
type EngineStepSnapshot struct {
	PlannedNew         int
	PlannedReturning   int
	AdmittedNew        int
	AdmittedReturning  int
	CompletedNew       int
	CompletedReturning int
	LoginsCompleted    int
	BootstrapNew       int
	LoginsSkipped      int
	ReplacementLogins  int
	Expired            int
	Online             int
	Traffic            TrafficTickSnapshot
	Advanced           int
}

// EngineGrantResult identifies whether a coordinator grant crossed the engine
// admission fence. Admitted grants must never be regenerated, even when their
// subsequent bounded work returns an error.
type EngineGrantResult struct {
	Snapshot TrafficTickSnapshot
	Admitted bool
}

type sessionScheduler struct {
	workload          WorkloadConfig
	workerID          uint64
	workerCount       uint64
	onlineTarget      int
	lastStep          time.Time
	credit            uint64
	creditRemainder   uint64
	globalLoginTokens uint64
	// bootstrapSecond is the last UTC-aligned login bucket considered by this worker.
	bootstrapSecond               int64
	replacements                  uint64
	loginOrdinal                  uint64
	nextNewIndex                  uint64
	bootstrapping                 bool
	groupReturningOrdinal         uint64
	groupReturningCategoryOrdinal [4]uint64
}

type sessionSchedulerMetrics struct {
	plannedNew         atomic.Uint64
	plannedReturning   atomic.Uint64
	admittedNew        atomic.Uint64
	admittedReturning  atomic.Uint64
	completedNew       atomic.Uint64
	completedReturning atomic.Uint64
	skipped            atomic.Uint64
	replacements       atomic.Uint64
	expired            atomic.Uint64
}

func (m *sessionSchedulerMetrics) reset() {
	m.plannedNew.Store(0)
	m.plannedReturning.Store(0)
	m.admittedNew.Store(0)
	m.admittedReturning.Store(0)
	m.completedNew.Store(0)
	m.completedReturning.Store(0)
	m.skipped.Store(0)
	m.replacements.Store(0)
	m.expired.Store(0)
}

func (s *sessionScheduler) reset(now time.Time) {
	s.lastStep = now
	s.credit = 0
	s.creditRemainder = 0
	s.globalLoginTokens = 0
	s.bootstrapSecond = now.Unix()
	s.replacements = 0
	s.loginOrdinal = 0
	s.bootstrapping = true
	s.groupReturningOrdinal = 0
	s.groupReturningCategoryOrdinal = [4]uint64{}
}

func (s *sessionScheduler) addReplacements(count uint64) {
	limit := uint64(s.onlineTarget)
	if count > limit-s.replacements {
		s.replacements = limit
		return
	}
	s.replacements += count
}

func (s *sessionScheduler) release(now time.Time) (int, error) {
	if now.Before(s.lastStep) {
		return 0, errSchedulerClock
	}
	elapsed := uint64(now.Sub(s.lastStep))
	s.lastStep = now
	if s.bootstrapping {
		return s.releaseBootstrap(now)
	}
	numerator := uint64(s.workload.NewUsersPerDay) * distributionCycle
	denominator := uint64(secondsPerDay) * uint64(time.Second) * uint64(s.workload.Login.NewPercent)
	hi, lo := bits.Mul64(elapsed, numerator)
	if denominator == 0 || hi >= denominator {
		return 0, errSchedulerClock
	}
	globalWhole, remainder := bits.Div64(hi, lo, denominator)
	remainder += s.creditRemainder
	if remainder >= denominator {
		globalWhole++
		remainder -= denominator
	}
	s.creditRemainder = remainder
	nextGlobalTokens := s.globalLoginTokens + globalWhole
	if nextGlobalTokens < s.globalLoginTokens {
		return 0, errSchedulerClock
	}
	before, err := workerTokenCount(s.globalLoginTokens, s.workerID, s.workerCount)
	if err != nil {
		return 0, err
	}
	after, err := workerTokenCount(nextGlobalTokens, s.workerID, s.workerCount)
	if err != nil {
		return 0, err
	}
	s.globalLoginTokens = nextGlobalTokens
	localWhole := after - before
	localBurst, err := workerOnlineTarget(s.workload.MaxGlobalBurst, s.workerID, s.workerCount)
	if err != nil {
		return 0, err
	}
	burst := uint64(localBurst)
	if localWhole >= burst || s.credit >= burst-localWhole {
		s.credit = burst
	} else {
		s.credit += localWhole
	}
	due := s.credit
	if s.replacements > due {
		due = s.replacements
	}
	if due > uint64(s.onlineTarget) {
		due = uint64(s.onlineTarget)
	}
	return int(due), nil
}

func (s *sessionScheduler) releaseBootstrap(now time.Time) (int, error) {
	rate := s.workload.BootstrapLoginsPerSecond
	second := now.Unix()
	if rate <= 0 || second < 0 || second < s.bootstrapSecond {
		return 0, errSchedulerClock
	}
	if second == s.bootstrapSecond {
		// Unused bootstrap credit expires at the next scheduler step. A second
		// step in the same shared wall-clock bucket cannot mint more credit.
		s.credit = 0
		return 0, nil
	}

	// Every worker owns one immutable share of each UTC-aligned second. Keeping
	// the extra token on the same worker prevents adjacent buckets observed
	// across a subsecond boundary from combining into a multi-bucket burst.
	localWhole, err := workerOnlineTarget(rate, s.workerID, s.workerCount)
	if err != nil {
		return 0, err
	}
	s.bootstrapSecond = second
	s.creditRemainder = 0
	s.globalLoginTokens = 0
	s.credit = uint64(localWhole)
	if s.credit > uint64(s.onlineTarget) {
		s.credit = uint64(s.onlineTarget)
	}
	return int(s.credit), nil
}

// workerTokenCount returns how many ordinals in [0,total) belong to workerID
// under the stable ordinal modulo partition. It is exact for every prefix.
func workerTokenCount(total, workerID, workerCount uint64) (uint64, error) {
	if workerCount == 0 || workerCount > maxRateWorkers || workerID >= workerCount {
		return 0, errEngineConfig
	}
	count := total / workerCount
	if workerID < total%workerCount {
		count++
	}
	return count, nil
}

func (s *sessionScheduler) consumeOne() {
	if s.credit > 0 {
		s.credit--
	}
	if s.replacements > 0 {
		s.replacements--
	}
}

// nextGlobalLoginOrdinal advances this worker's local attempt sequence and
// maps it into the shared interleaved login schedule without shared state.
func (s *sessionScheduler) nextGlobalLoginOrdinal() (uint64, error) {
	hi, lo := bits.Mul64(s.loginOrdinal, s.workerCount)
	if hi != 0 || lo > math.MaxUint64-s.workerID {
		return 0, errEngineConfig
	}
	ordinal := lo + s.workerID
	s.loginOrdinal++
	return ordinal, nil
}

func (s *sessionScheduler) planLogin(
	sessions *SessionPool,
	graph RelationshipGraph,
	schedule ScheduleModel,
	catalog GroupCatalog,
	loginOrdinal uint64,
	kind LoginIdentity,
) (SessionLogin, LoginIdentity, ReturningCandidate, bool, error) {
	if kind == LoginNew || s.bootstrapping {
		globalIndex, err := graph.identity.GlobalIndex(s.workerID, s.nextNewIndex)
		if err != nil {
			return SessionLogin{}, kind, ReturningCandidate{}, false, err
		}
		uid := graph.identity.UID(globalIndex)
		return SessionLogin{UID: uid, UserIndex: globalIndex, LoginOrdinal: loginOrdinal, NewIdentity: true}, LoginNew, ReturningCandidate{}, true, nil
	}
	frontier, err := graph.identity.GlobalIndex(s.workerID, s.nextNewIndex)
	if err != nil {
		return SessionLogin{}, kind, ReturningCandidate{}, false, err
	}
	for probe := uint64(0); probe < 64; probe++ {
		if probe > (math.MaxUint64-loginOrdinal)/distributionCycle {
			return SessionLogin{}, kind, ReturningCandidate{}, false, errEngineConfig
		}
		candidateOrdinal := loginOrdinal + probe*distributionCycle
		candidate, err := graph.ReturningCandidate(schedule, frontier, candidateOrdinal, uint64(schedule.newUsersPerDay))
		if err != nil {
			return SessionLogin{}, kind, ReturningCandidate{}, false, err
		}
		if !candidate.Available {
			continue
		}
		candidateWorker, _ := graph.identity.Owner(candidate.UserIndex)
		if candidateWorker != s.workerID {
			continue
		}
		// Replenish paired worker-local fixed-group members on every older-preferred
		// returning slot. While frontier <= new_users_per_day (the first 24 hours of
		// a fresh soak), HistoryOlder is empty; falling back to the HistoryRecent
		// range preserves exact bucket accounting while preventing small groups from
		// starving once initial 6-hour bootstrap sessions expire.
		if candidate.PreferredBucket == HistoryOlder {
			recent, older := returningCandidateRanges(frontier, uint64(schedule.newUsersPerDay))
			targetRange := older
			wantBucket := HistoryOlder
			if !targetRange.available {
				targetRange = recent
				wantBucket = HistoryRecent
			}
			if targetRange.available {
				member, memberOK, memberErr := s.nextGroupReturningMember(catalog, targetRange.min, targetRange.max)
				if memberErr != nil {
					return SessionLogin{}, kind, ReturningCandidate{}, false, memberErr
				}
				if memberOK {
					rosterCandidate, rosterErr := graph.returningCandidateAt(
						schedule, frontier, candidateOrdinal, uint64(schedule.newUsersPerDay), member.UserIndex,
					)
					if rosterErr != nil {
						return SessionLogin{}, kind, ReturningCandidate{}, false, rosterErr
					}
					rosterWorker, _ := graph.identity.Owner(rosterCandidate.UserIndex)
					if rosterCandidate.Available && rosterWorker == s.workerID && rosterCandidate.ActualBucket == wantBucket && !sessions.isOwned(rosterCandidate.UserUID) {
						return SessionLogin{
							UID: rosterCandidate.UserUID, UserIndex: rosterCandidate.UserIndex, LoginOrdinal: loginOrdinal,
						}, LoginReturning, rosterCandidate, true, nil
					}
				}
			}
		}
		if sessions.isOwned(candidate.UserUID) {
			continue
		}
		return SessionLogin{
			UID: candidate.UserUID, UserIndex: candidate.UserIndex, LoginOrdinal: loginOrdinal,
		}, LoginReturning, candidate, true, nil
	}
	return SessionLogin{}, kind, ReturningCandidate{}, false, nil
}

// groupReturningCategorySchedule distributes the exact 80/15/4/1 fixed-group
// returning shares across a 100-slot cycle while keeping every Small, Medium,
// and Large replenishment aligned to consecutive pairs (2k, 2k+1). Interleaving
// avoids long 80-slot droughts where Medium/Large pairs expire before the next
// replenishment in 2,500-user local soaks.
var groupReturningCategorySchedule = [100]int{
	0, 0, 1, 1, 0, 0, 2, 2, 0, 0,
	0, 0, 0, 0, 0, 0, 1, 1, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	1, 1, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 1, 1, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 2, 2, 0, 0,
	1, 1, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 1, 1, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 1, 1,
	0, 0, 0, 0, 0, 0, 0, 0, 1, 3,
}

func (s *sessionScheduler) nextGroupReturningMember(catalog GroupCatalog, minimum, maximum uint64) (GroupReturningMember, bool, error) {
	if s.groupReturningOrdinal == math.MaxUint64 {
		return GroupReturningMember{}, false, errEngineConfig
	}
	position := s.groupReturningOrdinal % uint64(len(groupReturningCategorySchedule))
	s.groupReturningOrdinal++
	categoryIndex := groupReturningCategorySchedule[position]
	hasAnyCategory := false
	for probe := 0; probe < len(catalog.counts); probe++ {
		candidate := (categoryIndex + probe) % len(catalog.counts)
		if catalog.counts[candidate] == 0 {
			continue
		}
		hasAnyCategory = true
		ordinal := s.groupReturningCategoryOrdinal[candidate]
		if ordinal == math.MaxUint64 {
			return GroupReturningMember{}, false, errEngineConfig
		}
		member, ok, err := catalog.ReturningMemberForWorker(GroupCategory(candidate+1), ordinal, minimum, maximum, s.workerID)
		if err != nil {
			return GroupReturningMember{}, false, err
		}
		if !ok {
			continue
		}
		s.groupReturningCategoryOrdinal[candidate]++
		return member, true, nil
	}
	if !hasAnyCategory {
		return GroupReturningMember{}, false, errEngineConfig
	}
	return GroupReturningMember{}, false, nil
}

type engineWorkKind uint8

const (
	engineWorkSend engineWorkKind = iota + 1
	engineWorkTimeout
	engineWorkLifecycle
	engineWorkGroupRoute
)

type engineWork struct {
	due                 time.Time
	eligibilityDeadline time.Time
	// dispatchDeadline bounds lateness only for paced initial grant SENDs;
	// retries, lifecycle timers, and the first bootstrap grant retain their policy.
	dispatchDeadline time.Time
	// senderLoginOrdinal binds mandatory activity to the exact session
	// generation that planned it. A later login of the same UID must not inherit
	// old activity or turn its cancellation into offered-load under-delivery.
	senderLoginOrdinal uint64
	senderLoginBound   bool
	// bootstrapActivity marks initial relationship activity created before the
	// global traffic barrier. bootstrapDelay retains the relationship activation
	// spacing from the bootstrap origin plus its offset inside the configured
	// initial-message window, so rephasing cannot collapse cold Channels into one
	// startup burst or replay one bootstrap user's complete history at a time.
	bootstrapActivity   bool
	bootstrapDelay      time.Duration
	kind                engineWorkKind
	intent              TrafficIntent
	attempt             uint8
	clientSeq           uint64
	order               uint64
	index               int
	edge                RelationshipEdge
	schedule            ChannelSchedule
	relationshipOrdinal uint64
	coldConfirmed       bool
	// lifecycleLeaseInvalidated preserves the harness failure after activity
	// arrives on a timer whose exact cold lease was already approved.
	lifecycleLeaseInvalidated bool
	// lifecycleFenceExhausted permanently fences a timer whose activity version
	// cannot advance without wrapping.
	lifecycleFenceExhausted bool
	// lifecycleTimerToken distinguishes replacement timers for the same channel;
	// activityVersion distinguishes quiet windows within one live timer.
	lifecycleTimerToken uint64
	activityVersion     uint64
	// lifecycleCandidateTier/Slot/Position identify exactly one owner-managed
	// primary array cell or standby heap cell; none means the timer is unindexed.
	lifecycleCandidateTier     engineLifecycleCandidateTier
	lifecycleCandidateSlot     uint8
	lifecycleCandidatePosition int
	requiredSender             string
	offered                    bool
	// initialSequence and lastActivityAt are retained only on one live revisit
	// timer so a lifecycle lease can be reconstructed without channel history.
	initialSequence        uint64
	lastActivityAt         time.Time
	observedLoaded         bool
	initialActivityPending int
}

type engineLifecycleCandidateEntry struct {
	work            *engineWork
	timerToken      uint64
	activityVersion uint64
}

// engineLifecycleApprovalReplay is one generation-bound idempotency tombstone.
// It retains only a canonical identity digest, never the raw channel identity.
type engineLifecycleApprovalReplay struct {
	channelDigest   [sha256.Size]byte
	activityVersion uint64
	expiresAt       time.Time
}

type engineLifecycleCandidateBucket struct {
	items [lifecyclePerSlot]engineLifecycleCandidateEntry
	count uint8
}

type engineLifecycleCandidateTier uint8

const (
	engineLifecycleCandidateNone engineLifecycleCandidateTier = iota
	engineLifecycleCandidatePrimary
	engineLifecycleCandidateStandby
)

// engineLifecycleCandidateStandbyHeap keeps one Slot's best replacement at
// the root while every indexed work records its owner-only heap position.
type engineLifecycleCandidateStandbyHeap []*engineWork

func (h engineLifecycleCandidateStandbyHeap) Len() int { return len(h) }
func (h engineLifecycleCandidateStandbyHeap) Less(i, j int) bool {
	return lifecycleCandidateWorkLess(h[i], h[j])
}
func (h engineLifecycleCandidateStandbyHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].lifecycleCandidatePosition = i
	h[j].lifecycleCandidatePosition = j
}
func (h *engineLifecycleCandidateStandbyHeap) Push(value any) {
	work := value.(*engineWork)
	work.lifecycleCandidatePosition = len(*h)
	*h = append(*h, work)
}
func (h *engineLifecycleCandidateStandbyHeap) Pop() any {
	old := *h
	last := len(old) - 1
	work := old[last]
	old[last] = nil
	*h = old[:last]
	return work
}

type engineWorkHeap []*engineWork

func (h engineWorkHeap) Len() int { return len(h) }
func (h engineWorkHeap) Less(i, j int) bool {
	if h[i].due.Equal(h[j].due) {
		return h[i].order < h[j].order
	}
	return h[i].due.Before(h[j].due)
}
func (h engineWorkHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].index, h[j].index = i, j
}
func (h *engineWorkHeap) Push(value any) {
	work := value.(*engineWork)
	work.index = len(*h)
	*h = append(*h, work)
}
func (h *engineWorkHeap) Pop() any {
	old := *h
	last := len(old) - 1
	work := old[last]
	old[last] = nil
	work.index = -1
	*h = old[:last]
	return work
}

type engineInflight struct {
	intent TrafficIntent
	// senderLeaseUID identifies the exact session expiry lease owned by this
	// logical SEND across every retry until its final completion.
	senderLeaseUID   string
	attempt          uint8
	currentClientSeq uint64
	clientSeqs       [maxSendAttemptIdentities]uint64
	// clientSeqStartedAt binds every bounded retry identity to the conservative
	// local time immediately before its physical SEND admission. A successful
	// delayed ACK must not move the server runtime's natural-idle boundary later.
	clientSeqStartedAt [maxSendAttemptIdentities]time.Time
	clientSeqCount     uint8
	retryScheduled     bool
	timeout            *engineWork
}

func (i *engineInflight) registerClientSeq(clientSeq uint64, startedAt time.Time) bool {
	if i == nil || clientSeq == 0 || startedAt.IsZero() || i.clientSeqCount >= uint8(maxSendAttemptIdentities) || i.hasClientSeq(clientSeq) {
		return false
	}
	i.clientSeqs[i.clientSeqCount] = clientSeq
	i.clientSeqStartedAt[i.clientSeqCount] = startedAt
	i.clientSeqCount++
	return true
}

func (i *engineInflight) startedAtForClientSeq(clientSeq uint64) (time.Time, bool) {
	if i == nil || clientSeq == 0 {
		return time.Time{}, false
	}
	for index := uint8(0); index < i.clientSeqCount; index++ {
		if i.clientSeqs[index] == clientSeq && !i.clientSeqStartedAt[index].IsZero() {
			return i.clientSeqStartedAt[index], true
		}
	}
	return time.Time{}, false
}

func (i *engineInflight) hasClientSeq(clientSeq uint64) bool {
	if i == nil || clientSeq == 0 {
		return false
	}
	for index := uint8(0); index < i.clientSeqCount; index++ {
		if i.clientSeqs[index] == clientSeq {
			return true
		}
	}
	return false
}

type engineActiveChannel struct {
	edge      RelationshipEdge
	direction PersonDirection
	// warmed travels with a pending Channel when it enters the active set.
	warmed bool
}

type enginePendingChannel struct {
	active    engineActiveChannel
	lifecycle *engineWork
}

type engineCommand struct {
	run func()
}

type engineCompletion struct {
	ack             *frame.SendackPacket
	verificationErr error
	clientSeq       uint64
	clientMsgNo     string
	// observedAt captures async transport failure before owner-queue delay.
	observedAt time.Time
}

type engineLoginResult struct {
	login            SessionLogin
	kind             LoginIdentity
	candidate        ReturningCandidate
	ordinal          uint64
	globalNewOrdinal uint64
	replacement      bool
	err              error
}

type advanceResult struct {
	processed int
	err       error
}

type activationResult struct {
	activated bool
	err       error
}

// Engine owns one bounded command loop, all future work heaps, and only the
// online SessionPool. It creates no goroutine or timer per user or channel.
type Engine struct {
	clock        SessionClock
	sessions     *SessionPool
	schedule     ScheduleModel
	graph        RelationshipGraph
	traffic      TrafficModel
	generator    *TrafficGenerator
	retry        RetryPolicy
	verifier     *Verifier
	evidence     *EvidenceRecorder
	workerID     uint64
	workers      uint64
	onlineTarget int
	// driverDiagnostics is nil by default; driverTurn is active-owner-only.
	driverDiagnostics *engineDriverRecorder
	// driverSDKAdmission has independent bounded retention and probe ownership.
	// Its generation is replaced only after the previous dispatcher/owner join.
	driverSDKAdmission *engineSDKAdmissionRecorder
	driverTurn         *driverTurn
	// driverCPURecorder is a separate opt-in numeric observation. Its mutable
	// records stay on the owner until Stop joins; they never enter native wire.
	driverCPURecorder *engineDriverCPURecorder

	commandCapacity  int
	workCapacity     int
	retryCapacity    int
	inflightCapacity int
	maxWork          int
	attemptTimeout   time.Duration
	// firstAttemptTimeout overrides only attempt zero; zero keeps hot/cold policy.
	firstAttemptTimeout time.Duration
	// coldAttemptTimeout prevents valid cold activation from entering the hot
	// retry path before the configured cold p99.9 observation bound.
	coldAttemptTimeout        time.Duration
	activityEligibilityWindow time.Duration
	// bootstrapActivityRefresh is consumed by the first owner-applied traffic
	// operation so pre-clock activity cannot spend its eligibility window waiting.
	bootstrapActivityRefresh bool
	bootstrapActivityBarrier time.Time
	bootstrapActivityOrigin  time.Time

	lifecycleMu sync.Mutex
	// stepMu covers the caller's complete time transaction and any accepted
	// owner continuation, even when a canceled caller returns before its job.
	stepMu           sync.Mutex
	running          bool
	accepting        bool
	stopping         bool
	generation       uint64
	commands         chan engineCommand
	completions      chan engineCompletion
	loginResults     chan engineLoginResult
	stop             chan struct{}
	done             chan struct{}
	generationCtx    context.Context
	generationCancel context.CancelFunc
	cached           EngineSnapshot
	// snapshotGate bounds external queue observations to one captured client set.
	// It is acquired outside the owner and before allocating that set.
	snapshotGate chan struct{}
	// sessionOps also joins generation-bound snapshot probes before client close.
	sessionOps sync.WaitGroup
	stepOps    sync.WaitGroup
	// logicalJobs joins accepted advances after their callers may have exited.
	// Add shares the accepting fence; Stop waits before closing the dispatcher.
	logicalJobs sync.WaitGroup
	// tickOps leases public Tick calls to their admission generation, including
	// time spent waiting for the shared time-transaction boundary.
	tickOps          sync.WaitGroup
	loginOps         sync.WaitGroup
	scheduler        sessionScheduler
	schedulerMetrics sessionSchedulerMetrics

	activeLoops atomic.Int64
	// Dispatcher tickets retain work credit until the SDK result rejoins.
	// These counters and the first failure are mutated only by the owner.
	dispatcher             *engineDispatcher
	admissionQueued        int
	admissionInitialQueued int
	admissionOutstanding   int
	admissionError         error
	activeSteps            atomic.Int64
	commandSaturation      atomic.Uint64

	// The fields below are owned exclusively by the active command loop.
	// advanceJob is the one generation-owned continuation, never a public queue.
	advanceJob    *engineAdvanceJob
	work          engineWorkHeap
	activity      engineWorkHeap
	retries       *RetryScheduler
	inflight      map[string]*engineInflight
	workPeak      int
	queuedSends   int
	inflightPeak  int
	nextOrder     uint64
	nextClientSeq uint64
	// nextLifecycleTimerToken is generation-local, command-loop-owned, and never
	// wraps because a repeated token could admit an ABA replacement timer.
	nextLifecycleTimerToken uint64
	activeLifecycleTimers   int
	lifecycleByChannel      map[string]*engineWork
	// lifecycleApprovalReplays retains only bounded one-minute completed retry
	// windows across the worst-case overlapping proof cohorts. The reverse digest
	// index rejects same-channel ABA without storing channel identities.
	lifecycleApprovalReplays         map[uint64]engineLifecycleApprovalReplay
	lifecycleApprovalReplayByChannel map[[sha256.Size]byte]uint64
	// lifecycleApprovalReplayPruneScanned is an owner-only CPU audit counter;
	// it is intentionally absent from snapshots and durable reports.
	lifecycleApprovalReplayPruneScanned uint64
	// lifecycleCandidateSlots is the immutable no-migration mapping used to
	// build the fixed twelve-by-one-hundred live lease index.
	lifecycleCandidateSlots LifecycleSlotAssignment
	lifecycleCandidates     [formalLogicalSlotGroups]engineLifecycleCandidateBucket
	// lifecycleCandidateStandbys retain every eligible overflow timer while
	// lifecycleCandidateIndexed bounds both tiers by workCapacity.
	lifecycleCandidateStandbys     [formalLogicalSlotGroups]engineLifecycleCandidateStandbyHeap
	lifecycleCandidateIndexed      int
	lifecycleCandidateLeaseScanned int
	lifecycleApprovalRejections    LifecycleApprovalRejectionSnapshot
	activeChannels                 []engineActiveChannel
	activePosition                 map[string]int
	// warmingChannels prevents a second logical SEND from being counted as the
	// Channel's metadata create while the first candidate is still in flight.
	warmingChannels map[string]struct{}
	pendingChannels []enginePendingChannel
	pendingPosition map[string]int
	activeCursor    uint64
	// grantSenders makes each coordinator release exhaust distinct online
	// sessions before sparse-test compatibility may reuse one. It is cleared
	// between grants and never retains history.
	grantSenders       map[string]struct{}
	grantRoutingActive bool
	// firstGrantPersonSenders preserves scarce active-person endpoints while the
	// pre-clock grant chooses flexible group members. It is released at grant end.
	firstGrantPersonSenders map[string]struct{}
	// externalGrantsApplied keeps only the generation-local control sequence.
	// The first pre-clock grant queues immediately; later grants retain their
	// seeded due times. Neither waits for local SDK calls in the grant RPC.
	externalGrantsApplied   uint64
	retryAttempts           uint64
	finalFailures           uint64
	harnessInvalid          uint64
	activityUnderDelivered  uint64
	activityFutureCanceled  uint64
	activityPlannedCanceled uint64
	// deferredGroupRoutes is included in future-work capacity and must drain before shutdown.
	deferredGroupRoutes int
	// canaryUnavailableSince bounds one continuous fixed-roster gap without
	// retaining canary identities or interrupting primary grant admission.
	canaryUnavailableSince     time.Time
	plannedShutdown            bool
	metaCreatePersonByHashSlot MetaCreateHashSlotCounts
	metaCreateGroupByHashSlot  MetaCreateHashSlotCounts
	metaCreateGroupSeen        [maxGroupCatalogCount]bool
	now                        time.Time
}

// NewEngine wires the existing deterministic models and bounded verifier.
func NewEngine(config EngineConfig) (*Engine, error) {
	if ((config.DriverCPUClockProbe != nil || config.DriverYieldClockProbe != nil) && !config.EnableDriverDiagnostics) ||
		(config.EnableDriverAdmissionDiagnostics && !config.EnableDriverDiagnostics) ||
		(config.DriverAdmissionClockProbe != nil && !config.EnableDriverAdmissionDiagnostics) ||
		config.Clock == nil || config.Sessions == nil || config.Schedule.identity == nil ||
		config.Graph.identity == nil || config.Traffic.identity == nil || config.Generator == nil ||
		config.Retry.identity == nil || config.Verifier == nil || config.Evidence == nil ||
		config.CommandCapacity <= 0 || config.WorkCapacity <= 0 || config.RetryCapacity <= 0 ||
		config.InflightCapacity <= 0 || config.MaxWorkPerAdvance <= 0 || config.AttemptTimeout <= 0 || config.FirstAttemptTimeout < 0 ||
		config.ColdAttemptTimeout < config.AttemptTimeout || config.ActivityEligibilityWindow <= 0 ||
		config.CommandCapacity > maxVerifierCapacity || config.WorkCapacity > maxVerifierCapacity ||
		config.RetryCapacity > maxVerifierCapacity || config.InflightCapacity > maxVerifierCapacity ||
		config.WorkerCount == 0 || config.WorkerCount != config.Schedule.identity.Workers() ||
		config.WorkerID >= config.WorkerCount {
		return nil, errEngineConfig
	}
	identity := config.Schedule.identity
	if config.Graph.identity != identity || config.Traffic.identity != identity || config.Retry.identity != identity ||
		config.Generator.identity != identity || config.Sessions.identity != identity || config.Sessions.catalog != config.Generator.catalog {
		return nil, errEngineConfig
	}
	if config.Generator.workerID != config.WorkerID || config.Generator.workers != config.WorkerCount {
		return nil, errEngineConfig
	}
	lifecycleCandidateSlots, err := newInitialLifecycleSlotAssignment()
	if err != nil {
		return nil, errEngineConfig
	}
	onlineTarget, err := workerOnlineTarget(config.Generator.workload.OnlineUsers, config.WorkerID, config.WorkerCount)
	if err != nil {
		return nil, err
	}
	engine := &Engine{
		clock: config.Clock, sessions: config.Sessions, schedule: config.Schedule, graph: config.Graph,
		traffic: config.Traffic, generator: config.Generator, retry: config.Retry,
		verifier: config.Verifier, evidence: config.Evidence,
		workerID: config.WorkerID, workers: config.WorkerCount, onlineTarget: onlineTarget,
		commandCapacity: config.CommandCapacity, workCapacity: config.WorkCapacity,
		retryCapacity: config.RetryCapacity, inflightCapacity: config.InflightCapacity,
		maxWork: config.MaxWorkPerAdvance, attemptTimeout: config.AttemptTimeout,
		firstAttemptTimeout:       config.FirstAttemptTimeout,
		coldAttemptTimeout:        config.ColdAttemptTimeout,
		activityEligibilityWindow: config.ActivityEligibilityWindow,
		lifecycleCandidateSlots:   lifecycleCandidateSlots,
		snapshotGate:              make(chan struct{}, 1),
		scheduler: sessionScheduler{
			workload: config.Generator.workload, workerID: config.WorkerID,
			workerCount: config.WorkerCount, onlineTarget: onlineTarget, bootstrapping: true,
		},
	}
	if config.EnableDriverDiagnostics {
		engine.driverDiagnostics = newEngineDriverRecorder(config.DriverYieldClockProbe)
	}
	if config.EnableDriverAdmissionDiagnostics {
		// The generation start initializes its default origin, without a probe
		// or clock read merely for constructing the configured Engine.
		engine.driverSDKAdmission = &engineSDKAdmissionRecorder{configuredProbe: config.DriverAdmissionClockProbe}
	}
	if config.DriverCPUClockProbe != nil {
		engine.driverCPURecorder = &engineDriverCPURecorder{probe: config.DriverCPUClockProbe}
	}
	if err := config.Sessions.setEngineObservers(engine.sessionSendack, engine.sessionAsyncSendError); err != nil {
		return nil, err
	}
	if engine.verifier.attemptLinkEnabled() {
		config.Sessions.mu.Lock()
		config.Sessions.onAsyncSendErrorEvidence = engine.sessionAsyncSendErrorWithEvidence
		config.Sessions.mu.Unlock()
	}
	engine.cached = engine.emptySnapshot(false)
	return engine, nil
}

func workerOnlineTarget(total int, workerID, workerCount uint64) (int, error) {
	if total <= 0 || workerCount == 0 || workerCount > maxRateWorkers || workerID >= workerCount {
		return 0, errEngineConfig
	}
	target := total / int(workerCount)
	if workerID < uint64(total%int(workerCount)) {
		target++
	}
	return target, nil
}

// Start creates one fresh generation and discards all prior generator credit.
func (e *Engine) Start(ctx context.Context) error {
	if e == nil {
		return errEngineConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	return e.startGenerationLocked(ctx, e.generation+1)
}

// StartGeneration starts the exact externally assigned generation. The fence
// must move forward so stale assignments can never reuse logical identities.
func (e *Engine) StartGeneration(ctx context.Context, generation uint64) error {
	if e == nil {
		return errEngineConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	if generation == 0 || generation > maxLogicalGeneration || generation <= e.generation {
		return errEngineConfig
	}
	return e.startGenerationLocked(ctx, generation)
}

func (e *Engine) startGenerationLocked(ctx context.Context, nextGeneration uint64) error {
	if e.running {
		return errEngineRunning
	}
	if nextGeneration == 0 || nextGeneration > maxLogicalGeneration {
		return errEngineConfig
	}
	if e.driverDiagnostics != nil {
		e.driverDiagnostics = newEngineDriverRecorder(e.driverDiagnostics.yieldProbe)
	}
	if e.driverSDKAdmission != nil {
		e.driverSDKAdmission = newEngineSDKAdmissionRecorder(e.driverSDKAdmission.configuredProbe)
	}
	if e.driverCPURecorder != nil {
		e.driverCPURecorder = &engineDriverCPURecorder{probe: e.driverCPURecorder.probe}
	}
	e.driverTurn = nil
	e.evidence.reset()
	e.verifier.resetRuntime()
	if err := e.sessions.resetRuntime(); err != nil {
		return err
	}
	if err := e.generator.reset(e.clock.Now(), nextGeneration); err != nil {
		return err
	}
	retries, err := NewRetryScheduler(e.retry, e.retryCapacity)
	if err != nil {
		return err
	}
	e.work = nil
	heap.Init(&e.work)
	e.activity = nil
	heap.Init(&e.activity)
	e.retries = retries
	e.inflight = make(map[string]*engineInflight)
	e.lifecycleByChannel = make(map[string]*engineWork)
	e.lifecycleApprovalReplays = make(map[uint64]engineLifecycleApprovalReplay, lifecycleApprovalReplayCapacity)
	e.lifecycleApprovalReplayByChannel = make(map[[sha256.Size]byte]uint64, lifecycleApprovalReplayCapacity)
	e.lifecycleApprovalReplayPruneScanned = 0
	e.activeChannels = nil
	e.activePosition = make(map[string]int)
	e.warmingChannels = make(map[string]struct{})
	e.pendingChannels = nil
	e.pendingPosition = make(map[string]int)
	e.activeCursor = 0
	e.grantSenders = make(map[string]struct{})
	e.grantRoutingActive = false
	e.externalGrantsApplied = 0
	e.workPeak = 0
	e.queuedSends = 0
	e.admissionQueued = 0
	e.admissionInitialQueued = 0
	e.admissionOutstanding = 0
	e.admissionError = nil
	e.advanceJob = nil
	e.inflightPeak = 0
	e.nextOrder = 0
	e.nextClientSeq = 0
	e.nextLifecycleTimerToken = 0
	e.activeLifecycleTimers = 0
	e.lifecycleCandidates = [formalLogicalSlotGroups]engineLifecycleCandidateBucket{}
	e.lifecycleCandidateStandbys = [formalLogicalSlotGroups]engineLifecycleCandidateStandbyHeap{}
	e.lifecycleCandidateIndexed = 0
	e.lifecycleCandidateLeaseScanned = 0
	e.lifecycleApprovalRejections = LifecycleApprovalRejectionSnapshot{}
	e.retryAttempts = 0
	e.finalFailures = 0
	e.harnessInvalid = 0
	e.activityUnderDelivered = 0
	e.activityFutureCanceled = 0
	e.activityPlannedCanceled = 0
	e.deferredGroupRoutes = 0
	e.canaryUnavailableSince = time.Time{}
	e.plannedShutdown = false
	e.bootstrapActivityRefresh = false
	e.bootstrapActivityBarrier = time.Time{}
	e.bootstrapActivityOrigin = time.Time{}
	e.metaCreatePersonByHashSlot = MetaCreateHashSlotCounts{}
	e.metaCreateGroupByHashSlot = MetaCreateHashSlotCounts{}
	e.metaCreateGroupSeen = [maxGroupCatalogCount]bool{}
	e.commandSaturation.Store(0)
	e.now = e.clock.Now()
	e.scheduler.reset(e.now)
	e.schedulerMetrics.reset()
	e.commands = make(chan engineCommand, e.commandCapacity)
	e.completions = make(chan engineCompletion, e.commandCapacity)
	e.loginResults = make(chan engineLoginResult, e.sessions.startingCapacity)
	e.stop = make(chan struct{})
	e.done = make(chan struct{})
	e.generationCtx, e.generationCancel = context.WithCancel(ctx)
	if err := e.sessions.startExpiryCleanup(e.onlineTarget); err != nil {
		e.generationCancel()
		return err
	}
	e.generation = nextGeneration
	e.running = true
	e.accepting = true
	e.stopping = false
	e.cached = e.emptySnapshot(true)
	// Admission workers are fixed and joined; no loop scales with online users.
	workers := min(engineAdmissionWorkers, e.workCapacity, e.inflightCapacity)
	commands, generationCtx := e.commands, e.generationCtx
	e.dispatcher = newEngineDispatcher(e.workCapacity, workers,
		func(a *engineAdmission) { e.runAdmission(a, commands, generationCtx) },
		func() { e.activeLoops.Add(-1) })
	e.activeLoops.Add(int64(2 + workers))
	go e.loop(e.commands, e.stop, e.done)
	e.dispatcher.start()
	return nil
}

// Stop fences admission, joins generation-bound operations and SDK executors,
// then joins every session drain and the owner loop before allowing restart.
func (e *Engine) Stop() error {
	if e == nil {
		return nil
	}
	e.lifecycleMu.Lock()
	if !e.running {
		e.lifecycleMu.Unlock()
		return nil
	}
	if e.stopping {
		done := e.done
		e.lifecycleMu.Unlock()
		<-done
		return nil
	}
	e.stopping = true
	e.accepting = false
	generationCancel := e.generationCancel
	stop := e.stop
	done := e.done
	e.lifecycleMu.Unlock()

	generationCancel()
	e.stepOps.Wait()
	e.loginOps.Wait()
	e.sessionOps.Wait()
	// Tick waits last because Tick, Step, and Advance share stepMu. Generation
	// cancellation lets a waiting Tick leave after the earlier holder finishes.
	e.tickOps.Wait()
	// A canceled Step caller may have left stepOps while its accepted advance
	// still creates tickets. Keep dispatcher admission open until that job joins.
	e.logicalJobs.Wait()
	e.dispatcher.closeAndWait()
	e.sessions.stopExpiryCleanup()
	e.activeLoops.Add(-1)
	// Context-aware calls may return before their already-admitted owner
	// command observes generation cancellation. Join that command boundary
	// before closing sessions so no SEND can still be using a client.
	ownerJoined := make(chan struct{}, 1)
	e.commands <- engineCommand{run: func() { ownerJoined <- struct{}{} }}
	<-ownerJoined
	closeErr := e.sessions.CloseAll()
	barrier := make(chan struct{}, 1)
	e.commands <- engineCommand{run: func() {
		// All producers have joined, so one complete queue-capacity batch is
		// the exact terminal drain rather than an unbounded runtime loop.
		e.drainCompletionBatch(cap(e.completions))
		barrier <- struct{}{}
	}}
	<-barrier
	close(stop)
	<-done
	e.lifecycleMu.Lock()
	e.running = false
	e.stopping = false
	e.lifecycleApprovalReplays = nil
	e.lifecycleApprovalReplayByChannel = nil
	e.cached.Running = false
	e.cached.ActiveLoops = int(e.activeLoops.Load())
	e.lifecycleMu.Unlock()
	return closeErr
}

// Login serializes fresh session ownership through the engine generation.
func (e *Engine) Login(ctx context.Context, login SessionLogin) (SessionSnapshot, error) {
	generationCtx, ok := e.beginSessionOp()
	if !ok {
		return SessionSnapshot{}, errEngineNotRunning
	}
	defer e.sessionOps.Done()
	loginCtx, cancel := mergeGenerationContext(generationCtx, ctx)
	defer cancel()
	return e.sessions.login(loginCtx, generationCtx, login)
}

// Logout applies the joined session boundary inside the active generation.
func (e *Engine) Logout(uid string) error {
	if _, ok := e.beginSessionOp(); !ok {
		return errEngineNotRunning
	}
	defer e.sessionOps.Done()
	return e.sessions.Logout(uid)
}

func (e *Engine) beginSessionOp() (context.Context, bool) {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	if !e.running || !e.accepting {
		return nil, false
	}
	e.sessionOps.Add(1)
	return e.generationCtx, true
}

func (e *Engine) beginStep() (context.Context, bool) {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	if !e.running || !e.accepting {
		return nil, false
	}
	e.stepOps.Add(1)
	e.activeSteps.Add(1)
	return e.generationCtx, true
}

func (e *Engine) beginTickOp() (context.Context, bool) {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	if !e.running || !e.accepting {
		return nil, false
	}
	e.tickOps.Add(1)
	return e.generationCtx, true
}

// SubmitGranted retains one transient SEND whose caller already owns a primary
// grant (or the explicitly separate canary grant). Lifecycle activity itself
// never calls this method; Tick substitutes it inside person primary grants.
func (e *Engine) SubmitGranted(intent TrafficIntent, due time.Time) error {
	response := make(chan error, 1)
	if err := e.enqueue(engineCommand{run: func() { response <- e.addSendWork(intent, 0, due) }}); err != nil {
		return err
	}
	return <-response
}

// Tick streams one global TrafficGenerator grant into the bounded future heap
// and admits at most one independently due canary.
func (e *Engine) Tick(now time.Time, demand []uint64) (TrafficTickSnapshot, error) {
	generationCtx, ok := e.beginTickOp()
	if !ok {
		return TrafficTickSnapshot{}, errEngineNotRunning
	}
	defer e.tickOps.Done()
	e.stepMu.Lock()
	defer e.stepMu.Unlock()
	if generationCtx.Err() != nil {
		return TrafficTickSnapshot{}, errEngineNotRunning
	}
	snapshot, err := e.tick(generationCtx, now, demand)
	if generationCtx.Err() != nil &&
		(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return snapshot, errEngineNotRunning
	}
	return snapshot, err
}

// ApplyGrant commits one worker-local release selected by the coordinator's
// single global allocator. Caller cancellation wins before owner admission;
// after admission the engine generation owns completion so delivery retry
// cannot regenerate a partially accepted grant.
func (e *Engine) ApplyGrant(ctx context.Context, now time.Time, released uint64) (EngineGrantResult, error) {
	if e == nil {
		return EngineGrantResult{}, errEngineConfig
	}
	generationCtx, ok := e.beginTickOp()
	if !ok {
		return EngineGrantResult{}, errEngineNotRunning
	}
	defer e.tickOps.Done()
	admissionCtx, cancel := mergeGenerationContext(generationCtx, ctx)
	defer cancel()
	lease := e.lockTimeTransaction(generationCtx)
	defer lease.release()
	if err := e.awaitOwnerTimeAdmission(admissionCtx, now); err != nil {
		return EngineGrantResult{}, err
	}
	if err := admissionCtx.Err(); err != nil {
		return EngineGrantResult{}, err
	}
	// Coordinator grants begin only after every worker has reported its local
	// synchronized share ready, so the first admitted grant is the global
	// bootstrap barrier for externally granted generations.
	e.finishBootstrap(now)
	result := EngineGrantResult{Admitted: true}
	snapshot, first, err := e.applyGrant(generationCtx, now, released)
	result.Snapshot = snapshot
	if err == nil && first {
		_, err = e.advanceWithContext(generationCtx, now, lease)
	}
	if generationCtx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return result, errEngineNotRunning
	}
	return result, err
}

func (e *Engine) applyGrant(ctx context.Context, now time.Time, released uint64) (TrafficTickSnapshot, bool, error) {
	if err := ctx.Err(); err != nil {
		return TrafficTickSnapshot{}, false, err
	}
	response := make(chan struct {
		snapshot TrafficTickSnapshot
		first    bool
		err      error
	}, 1)
	if err := e.enqueue(engineCommand{run: func() {
		e.beginGrantRouting()
		defer e.endGrantRouting()
		if ctxErr := ctx.Err(); ctxErr != nil {
			response <- struct {
				snapshot TrafficTickSnapshot
				first    bool
				err      error
			}{err: ctxErr}
			return
		}
		if timeErr := e.validateOwnerTime(now); timeErr != nil {
			response <- struct {
				snapshot TrafficTickSnapshot
				first    bool
				err      error
			}{err: timeErr}
			return
		}
		e.now = now
		if refreshErr := e.refreshBootstrapActivityEligibility(now); refreshErr != nil {
			response <- struct {
				snapshot TrafficTickSnapshot
				first    bool
				err      error
			}{err: refreshErr}
			return
		}
		if e.externalGrantsApplied == 0 {
			e.firstGrantPersonSenders = make(map[string]struct{}, len(e.activeChannels)*2)
			for _, active := range e.activeChannels {
				e.firstGrantPersonSenders[active.edge.OwnerUID] = struct{}{}
				if active.direction == DirectionAlternating {
					e.firstGrantPersonSenders[active.edge.PeerUID] = struct{}{}
				}
			}
			// A pool at least as large as the entire grant cannot be exhausted by
			// its group share, so retain ordinary group selection in that case.
			if uint64(len(e.firstGrantPersonSenders)) >= released {
				e.firstGrantPersonSenders = nil
			}
		}
		snapshot, grantErr := e.admitGrantedTraffic(now, released)
		first := e.externalGrantsApplied == 0
		if e.externalGrantsApplied == math.MaxUint64 {
			grantErr = errors.Join(grantErr, errEngineConfig)
		} else {
			e.externalGrantsApplied++
		}
		response <- struct {
			snapshot TrafficTickSnapshot
			first    bool
			err      error
		}{snapshot: snapshot, first: first, err: grantErr}
	}}); err != nil {
		return TrafficTickSnapshot{}, false, err
	}
	result := <-response
	return result.snapshot, result.first, result.err
}

// admitGrantedTraffic routes one already apportioned worker grant while the
// engine owner holds the generation's grant-routing boundary.
func (e *Engine) admitGrantedTraffic(now time.Time, released uint64) (TrafficTickSnapshot, error) {
	admit := func(intent TrafficIntent) bool {
		return e.sessions.acquireSendAndCorrelationLease(intent, now)
	}
	ordinal := uint64(0)
	snapshot, grantErr := e.generator.ApplyGrant(released, func(intent TrafficIntent) error {
		due, deadline := now, time.Time{}
		if e.externalGrantsApplied > 0 {
			// The coordinator still owns each exact one-second budget. Independent
			// seeded arrivals avoid synchronizing every worker at its grant boundary
			// without replacing the reviewed short bursts with perfectly even timers.
			offset, err := e.schedule.identity.decisionBelow("primary-grant-arrival/v1", uint64(coordinatorGrantCadence), e.workerID, e.externalGrantsApplied, ordinal)
			if err != nil {
				return err
			}
			due = now.Add(time.Duration(offset))
			deadline = due.Add(grantDispatchTolerance)
		}
		ordinal++
		return e.admitGrantedIntentBefore(intent, now, due, deadline, admit)
	})
	if grantErr == nil {
		grantErr = e.admitDueCanary(now, admit)
	}
	return snapshot, grantErr
}

func (e *Engine) admitGrantedIntent(intent TrafficIntent, now time.Time, admit grantRouteAdmission) error {
	return e.admitGrantedIntentBefore(intent, now, now, time.Time{}, admit)
}

func (e *Engine) admitGrantedIntentBefore(intent TrafficIntent, now, due, deadline time.Time, admit grantRouteAdmission) error {
	if intent.Kind == TrafficPerson {
		routed, err := e.routePersonGrantWithAdmission(intent, now, admit)
		if err != nil {
			return err
		}
		return e.addLeasedSendWorkBefore(routed, 0, due, deadline)
	}
	routed, available, err := e.tryRouteGroupGrantWithAdmission(intent, now, admit)
	if err != nil {
		return err
	}
	if !available {
		return e.addDeferredGroupRouteBefore(intent, now, deadline)
	}
	return e.addLeasedSendWorkBefore(routed, 0, due, deadline)
}

func (e *Engine) tick(ctx context.Context, now time.Time, demand []uint64) (TrafficTickSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return TrafficTickSnapshot{}, err
	}
	response := make(chan struct {
		snapshot TrafficTickSnapshot
		err      error
	}, 1)
	if err := e.enqueue(engineCommand{run: func() {
		e.beginGrantRouting()
		defer e.endGrantRouting()
		if ctxErr := ctx.Err(); ctxErr != nil {
			response <- struct {
				snapshot TrafficTickSnapshot
				err      error
			}{err: ctxErr}
			return
		}
		if timeErr := e.validateOwnerTime(now); timeErr != nil {
			response <- struct {
				snapshot TrafficTickSnapshot
				err      error
			}{err: timeErr}
			return
		}
		e.now = now
		if refreshErr := e.refreshBootstrapActivityEligibility(now); refreshErr != nil {
			response <- struct {
				snapshot TrafficTickSnapshot
				err      error
			}{err: refreshErr}
			return
		}
		admit := func(intent TrafficIntent) bool {
			return e.sessions.acquireSendAndCorrelationLease(intent, now)
		}
		snapshot, tickErr := e.generator.Tick(demand, func(intent TrafficIntent) error {
			return e.admitGrantedIntent(intent, now, admit)
		})
		if tickErr == nil {
			tickErr = e.admitDueCanary(now, admit)
		}
		response <- struct {
			snapshot TrafficTickSnapshot
			err      error
		}{snapshot: snapshot, err: tickErr}
	}}); err != nil {
		return TrafficTickSnapshot{}, err
	}
	select {
	case result := <-response:
		return result.snapshot, result.err
	case <-ctx.Done():
		return TrafficTickSnapshot{}, ctx.Err()
	}
}

// ActivateRelationship schedules the existing Phase 2 initial burst and one
// bounded lifecycle deadline, but only while both endpoints are online.
func (e *Engine) ActivateRelationship(edge RelationshipEdge, relationshipOrdinal uint64) (bool, error) {
	response := make(chan activationResult, 1)
	if err := e.enqueue(engineCommand{run: func() {
		activated, activationErr := e.activateRelationship(edge, relationshipOrdinal)
		response <- activationResult{activated: activated, err: activationErr}
	}}); err != nil {
		return false, err
	}
	result := <-response
	return result.activated, result.err
}

// ObserveNewUser resolves the identity's immutable global new-user ordinal and
// publishes every newly real incoming or outgoing relationship exactly once.
func (e *Engine) ObserveNewUser(userIndex uint64) (considered, activated int, err error) {
	workerID, localNewIndex := e.graph.identity.Owner(userIndex)
	globalNewOrdinal, err := e.schedule.GlobalNewOrdinalFor(workerID, localNewIndex)
	if err != nil {
		return 0, 0, err
	}
	return e.observeNewUser(userIndex, globalNewOrdinal)
}

// ObserveNewUserForOrdinal schedules one planned LoginNew completion using its
// plan-time global new-user ordinal, independent of startup completion order.
func (e *Engine) ObserveNewUserForOrdinal(userIndex, globalNewOrdinal uint64) (considered, activated int, err error) {
	return e.observeNewUser(userIndex, globalNewOrdinal)
}

func (e *Engine) observeNewUser(userIndex, globalNewOrdinal uint64) (considered, activated int, err error) {
	response := make(chan struct {
		considered int
		activated  int
		err        error
	}, 1)
	if enqueueErr := e.enqueue(engineCommand{run: func() {
		result := struct {
			considered int
			activated  int
			err        error
		}{}
		workerID, localNewIndex := e.graph.identity.Owner(userIndex)
		resolvedOrdinal, resolveErr := e.schedule.GlobalNewOrdinalFor(workerID, localNewIndex)
		if resolveErr != nil || resolvedOrdinal != globalNewOrdinal {
			result.err = errors.Join(resolveErr, errScheduleNewOrdinal)
			response <- result
			return
		}
		online, alreadyObserved := e.sessions.relationshipObservation(userIndex)
		if !online || alreadyObserved {
			response <- result
			return
		}

		incoming, incomingErr := e.graph.IncomingForSchedule(e.schedule, userIndex)
		if incomingErr != nil {
			result.err = incomingErr
			response <- result
			return
		}
		for edgeIndex := 0; edgeIndex < incoming.Count; edgeIndex++ {
			edge := incoming.Items[edgeIndex]
			_, ownerObserved := e.sessions.relationshipObservation(edge.OwnerIndex)
			if !ownerObserved {
				continue
			}
			_, ownerLocalNewIndex := e.graph.identity.Owner(edge.OwnerIndex)
			ownerGlobalNewOrdinal, ordinalErr := e.schedule.GlobalNewOrdinalFor(workerID, ownerLocalNewIndex)
			distance := localNewIndex - ownerLocalNewIndex
			if ordinalErr != nil || ownerGlobalNewOrdinal > (math.MaxUint64-(distance-1))/MaxForwardRelationships {
				result.err = errors.Join(ordinalErr, errEngineConfig)
				break
			}
			ordinal := ownerGlobalNewOrdinal*MaxForwardRelationships + distance - 1
			result.considered++
			wasActivated, activationErr := e.activateRelationship(edge, ordinal)
			if activationErr != nil {
				result.err = activationErr
				break
			}
			if wasActivated {
				result.activated++
			}
		}
		if result.err == nil {
			outgoing, outgoingErr := e.graph.OutgoingForOrdinal(userIndex, globalNewOrdinal)
			if outgoingErr != nil {
				result.err = outgoingErr
			} else {
				for edgeIndex := 0; edgeIndex < outgoing.Count; edgeIndex++ {
					edge := outgoing.Items[edgeIndex]
					_, peerObserved := e.sessions.relationshipObservation(edge.PeerIndex)
					if !peerObserved {
						continue
					}
					if globalNewOrdinal > (math.MaxUint64-uint64(edgeIndex))/MaxForwardRelationships {
						result.err = errEngineConfig
						break
					}
					ordinal := globalNewOrdinal*MaxForwardRelationships + uint64(edgeIndex)
					result.considered++
					wasActivated, activationErr := e.activateRelationship(edge, ordinal)
					if activationErr != nil {
						result.err = activationErr
						break
					}
					if wasActivated {
						result.activated++
					}
				}
			}
		}
		if result.err == nil {
			e.sessions.markRelationshipsObserved(userIndex)
		}
		response <- result
	}}); enqueueErr != nil {
		return 0, 0, enqueueErr
	}
	result := <-response
	return result.considered, result.activated, result.err
}

// ApproveColdRevisit attaches prior all-node cold evidence to one still-active
// revisit timer. It never creates a timer or retains a raw channel identity.
func (e *Engine) ApproveColdRevisit(personChannelID string, timerToken, activityVersion uint64) (bool, error) {
	return e.ApproveColdRevisitContext(context.Background(), personChannelID, timerToken, activityVersion)
}

// ApproveColdRevisitContext admits the existing scheduled real SEND only
// when the timer token and post-activity version exactly match its lease.
func (e *Engine) ApproveColdRevisitContext(ctx context.Context, personChannelID string, timerToken, activityVersion uint64) (bool, error) {
	approved, err := e.ApproveColdRevisitsContext(ctx, []WorkerLifecycleReheatItem{{
		ChannelID: personChannelID, TimerToken: timerToken, ActivityVersion: activityVersion,
	}})
	return approved == 1, err
}

// ApproveColdRevisitsContext validates and admits one bounded batch at a
// single owner-clock instant. Either every exact lease is admitted or none is.
func (e *Engine) ApproveColdRevisitsContext(ctx context.Context, items []WorkerLifecycleReheatItem) (int, error) {
	if e == nil || ctx == nil || len(items) == 0 || len(items) > lifecycleCohortSize {
		return 0, errEngineConfig
	}
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		if !validLifecyclePersonChannelID(item.ChannelID) || item.TimerToken == 0 || item.ActivityVersion == 0 {
			return 0, errEngineConfig
		}
		if _, duplicate := seen[item.ChannelID]; duplicate {
			return 0, errEngineConfig
		}
		seen[item.ChannelID] = struct{}{}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	e.lifecycleMu.Lock()
	generation := e.generation
	generationCtx := e.generationCtx
	e.lifecycleMu.Unlock()
	if generationCtx == nil {
		return 0, errEngineNotRunning
	}
	type approvalResult struct {
		approved int
		err      error
	}
	response := make(chan approvalResult, 1)
	var causalState atomic.Uint32
	if err := e.enqueueBlockingContext(ctx, engineCommand{run: func() {
		if ctx.Err() != nil || generationCtx.Err() != nil || !causalState.CompareAndSwap(0, 1) {
			return
		}
		if err := ctx.Err(); err != nil {
			response <- approvalResult{err: err}
			return
		}
		if generationCtx.Err() != nil {
			response <- approvalResult{err: errEngineNotRunning}
			return
		}
		e.lifecycleMu.Lock()
		validGeneration := e.running && e.generation == generation && e.generationCtx == generationCtx
		e.lifecycleMu.Unlock()
		if !validGeneration {
			response <- approvalResult{err: errEngineNotRunning}
			return
		}
		admittedAt := e.clock.Now()
		for _, item := range items {
			channelDigest := sha256.Sum256([]byte(item.ChannelID))
			if replay, exists := e.lifecycleApprovalReplays[item.TimerToken]; exists {
				if !admittedAt.Before(replay.expiresAt) {
					e.removeLifecycleApprovalReplayToken(item.TimerToken, replay)
					e.lifecycleApprovalRejections.increment(lifecycleApprovalReplayExpired)
					response <- approvalResult{}
					return
				}
				if replay.activityVersion != item.ActivityVersion || replay.channelDigest != channelDigest {
					e.lifecycleApprovalRejections.increment(lifecycleApprovalReplayMismatch)
					response <- approvalResult{}
					return
				}
				continue
			}
			work := e.lifecycleByChannel[item.ChannelID]
			if work == nil {
				e.lifecycleApprovalRejections.increment(lifecycleApprovalMissingTimer)
				response <- approvalResult{}
				return
			}
			if work.schedule.Class != LifecycleRevisit || !work.schedule.RequiresColdRuntimeEvidence {
				e.lifecycleApprovalRejections.increment(lifecycleApprovalInvalidShape)
				response <- approvalResult{}
				return
			}
			if work.lifecycleTimerToken != item.TimerToken {
				e.lifecycleApprovalRejections.increment(lifecycleApprovalTimerToken)
				response <- approvalResult{}
				return
			}
			if work.activityVersion != item.ActivityVersion {
				e.lifecycleApprovalRejections.increment(lifecycleApprovalActivityVersion)
				response <- approvalResult{}
				return
			}
			if work.lifecycleLeaseInvalidated {
				e.lifecycleApprovalRejections.increment(lifecycleApprovalInvalidated)
				response <- approvalResult{}
				return
			}
			if work.lifecycleFenceExhausted {
				e.lifecycleApprovalRejections.increment(lifecycleApprovalFenceExhausted)
				response <- approvalResult{}
				return
			}
			if !work.coldConfirmed && !admittedAt.Before(work.due) {
				e.lifecycleApprovalRejections.increment(lifecycleApprovalDeadline)
				response <- approvalResult{}
				return
			}
		}
		for _, item := range items {
			if _, replay := e.lifecycleApprovalReplays[item.TimerToken]; replay {
				continue
			}
			work := e.lifecycleByChannel[item.ChannelID]
			if work.coldConfirmed {
				continue
			}
			work.coldConfirmed = true
			e.removeLifecycleCandidate(work)
		}
		response <- approvalResult{approved: len(items)}
	}}); err != nil {
		return 0, err
	}
	select {
	case result := <-response:
		return result.approved, result.err
	case <-ctx.Done():
		if causalState.CompareAndSwap(0, 2) {
			return 0, ctx.Err()
		}
		result := <-response
		return result.approved, result.err
	case <-generationCtx.Done():
		if causalState.CompareAndSwap(0, 2) {
			return 0, errEngineNotRunning
		}
		result := <-response
		return result.approved, result.err
	}
}

// LeaseLifecycleCandidates reconstructs at most requested current revisit
// timers whose natural quiet interval starts strictly after loadedThrough.
// Completed timers are absent, so memory remains history-independent.
func (e *Engine) LeaseLifecycleCandidates(ctx context.Context, requested int, assignment LifecycleSlotAssignment, loadedThrough time.Time) ([]LifecycleCandidate, error) {
	if ctx == nil || requested <= 0 || requested > lifecycleCohortSize || assignment.HashSlotCount() != formalHashSlots || loadedThrough.IsZero() {
		return nil, errEngineConfig
	}
	if assignment != e.lifecycleCandidateSlots {
		return nil, ErrLifecycleHarnessInvalid
	}
	response := make(chan []LifecycleCandidate, 1)
	if err := e.enqueueBlockingContext(ctx, engineCommand{run: func() {
		candidates := make([]LifecycleCandidate, 0, lifecycleCohortSize)
		e.lifecycleCandidateLeaseScanned = 0
		for slot := range formalLogicalSlotGroups {
			bucket := &e.lifecycleCandidates[slot]
			for position := 0; position < int(bucket.count); {
				e.lifecycleCandidateLeaseScanned++
				entry := bucket.items[position]
				work := entry.work
				indexed := work != nil && work.lifecycleCandidateTier == engineLifecycleCandidatePrimary &&
					work.lifecycleCandidateSlot == uint8(slot+1) && work.lifecycleCandidatePosition == position
				candidateSlot, quietNotBefore, quietDeadline, eligible := e.lifecycleCandidateSlotForAt(work, loadedThrough)
				if !indexed || work.lifecycleTimerToken != entry.timerToken || work.activityVersion != entry.activityVersion ||
					!eligible || candidateSlot != slot {
					if indexed && e.detachLifecyclePrimary(work) {
						e.promoteLifecycleStandbyAt(slot, loadedThrough)
						continue
					}
					position++
					continue
				}
				identity := work.edge.PersonChannelID
				hash := lifecycleHashSlotForKey(identity, formalHashSlots)
				slotID, ok := e.lifecycleCandidateSlots.Lookup(hash)
				if !ok || slotID != uint32(slot+1) {
					position++
					continue
				}
				candidates = append(candidates, LifecycleCandidate{ChannelID: identity, ChannelType: 1, HashSlot: hash, SlotID: slotID,
					TimerToken: work.lifecycleTimerToken, ActivityVersion: work.activityVersion, InitialSequence: work.initialSequence,
					QuietNotBefore: quietNotBefore, QuietDeadline: quietDeadline, ReheatAt: work.due, ObservedLoaded: true})
				position++
			}
		}
		response <- candidates
	}}); err != nil {
		return nil, err
	}
	select {
	case candidates := <-response:
		sort.Slice(candidates, func(i, j int) bool {
			if !candidates[i].ReheatAt.Equal(candidates[j].ReheatAt) {
				return candidates[i].ReheatAt.Before(candidates[j].ReheatAt)
			}
			return candidates[i].ChannelID < candidates[j].ChannelID
		})
		if len(candidates) > requested {
			candidates = candidates[:requested]
		}
		return candidates, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (e *Engine) scheduleReturningCandidate(candidate ReturningCandidate, loginOrdinal uint64, now time.Time) error {
	response := make(chan error, 1)
	if err := e.enqueue(engineCommand{run: func() {
		if candidate.ConversationCount <= 0 || candidate.ConversationCount > len(candidate.Conversations) {
			response <- errEngineConfig
			return
		}
		if candidate.ConversationCount > e.workCapacity-e.futureCount() {
			response <- e.recordRuntimeFailure(RuntimeFailureEngineQueueSaturated, uint64(e.workCapacity))
			return
		}
		for index := 0; index < candidate.ConversationCount; index++ {
			conversation := candidate.Conversations[index]
			ownerIndex, peerIndex := candidate.UserIndex, conversation.PeerIndex
			if ownerIndex > peerIndex {
				ownerIndex, peerIndex = peerIndex, ownerIndex
			}
			edge := e.graph.edge(ownerIndex, peerIndex)
			if edge.PersonChannelID != conversation.PersonChannelID {
				response <- errEngineConfig
				return
			}
			// A returning login must not turn a rotating or long-lived hot
			// conversation into a natural-cooling proof candidate. Primary hot
			// traffic would keep advancing the same Channel after the proof lease
			// and make a healthy runtime look like continued loading.
			if e.lifecycleByChannel[edge.PersonChannelID] != nil {
				continue
			}
			if _, active := e.activePosition[edge.PersonChannelID]; active {
				continue
			}
			if _, pending := e.pendingPosition[edge.PersonChannelID]; pending {
				continue
			}
			delay, err := e.schedule.durationInRange(
				"returning-login-revisit-delay/v1", minimumRevisitDelay, maximumRevisitDelay,
				loginOrdinal, candidate.UserIndex, uint64(index),
			)
			if err != nil {
				response <- err
				return
			}
			messages, err := e.schedule.intInRange(
				"returning-login-revisit-message-count/v1", e.schedule.relationship.ReturningMessages,
				loginOrdinal, candidate.UserIndex, uint64(index),
			)
			if err != nil {
				response <- err
				return
			}
			timerToken, err := e.allocateLifecycleTimerToken()
			if err != nil {
				response <- err
				return
			}
			work := &engineWork{
				due: now.Add(delay), kind: engineWorkLifecycle, edge: edge,
				schedule: ChannelSchedule{
					Class: LifecycleRevisit, RevisitMessages: messages,
					RequiresColdRuntimeEvidence: true, NaturalCooling: true,
				},
				relationshipOrdinal: loginOrdinal*2 + uint64(index),
				requiredSender:      candidate.UserUID,
				lifecycleTimerToken: timerToken,
			}
			deadline, err := e.newEligibilityDeadline(work.due)
			if err != nil {
				response <- err
				return
			}
			work.eligibilityDeadline = deadline
			if err := e.addWork(work); err != nil {
				response <- err
				return
			}
			e.installLifecycleTimer(work)
			e.activeLifecycleTimers++
		}
		response <- nil
	}}); err != nil {
		return err
	}
	return <-response
}

// Advance processes due heaps with a fixed work budget. SEND work transfers to
// the bounded dispatcher; return does not prove SDK completion or SENDACK.
func (e *Engine) Advance(now time.Time) (int, error) {
	generationCtx, ok := e.beginSessionOp()
	if !ok {
		return 0, errEngineNotRunning
	}
	defer e.sessionOps.Done()
	turn := e.beginDriverTurn(now, "advance")
	lease := e.lockTimeTransaction(generationCtx)
	defer lease.release()
	e.driverLockAcquired(turn)
	return e.advanceWithSessionExpiry(generationCtx, generationCtx, now, turn, lease)
}

// AdvanceContext is the cancelable form used by bounded worker drain.
func (e *Engine) AdvanceContext(ctx context.Context, now time.Time) (int, error) {
	generationCtx, ok := e.beginSessionOp()
	if !ok {
		return 0, errEngineNotRunning
	}
	defer e.sessionOps.Done()
	advanceCtx, cancel := mergeGenerationContext(generationCtx, ctx)
	defer cancel()
	turn := e.beginDriverTurn(now, "advance")
	lease := e.lockTimeTransaction(generationCtx)
	defer lease.release()
	e.driverLockAcquired(turn)
	return e.advanceWithSessionExpiry(advanceCtx, generationCtx, now, turn, lease)
}

func (e *Engine) advanceWithContext(ctx context.Context, now time.Time, lease *engineTimeLease) (int, error) {
	return e.enqueueAdvance(ctx, now, lease)
}

func (e *Engine) advanceWithSessionExpiry(admissionCtx, generationCtx context.Context, now time.Time, turn *driverTurn, lease *engineTimeLease) (int, error) {
	if err := e.awaitOwnerTimeAdmissionWithDriver(admissionCtx, now, turn); err != nil {
		return 0, err
	}
	if err := admissionCtx.Err(); err != nil {
		return 0, err
	}
	// Expiry reserves bounded cleanup ownership and detaches the session before
	// owner advancement. The pool's generation loop joins transport cleanup, so
	// Step, Advance, and coordinator grants never wait on socket teardown.
	// Caller cancellation linearizes at the check above; once committed, only
	// generation shutdown may interrupt the remaining owner work.
	expiryStarted := e.driverNow(turn)
	// Runtime regions retain wall time, including synchronization or scheduling
	// waits; they do not attribute the interval to scan CPU.
	var expiryRegion *trace.Region
	if trace.IsEnabled() {
		expiryRegion = trace.StartRegion(generationCtx, "wkbench.session_expiry.advance")
		if turn != nil {
			trace.Log(generationCtx, "wkbench.driver_turn", strconv.FormatUint(turn.record.Turn, 10))
		}
	}
	expired, expiryErr := e.expireSessions(now)
	if expiryRegion != nil {
		expiryRegion.End()
	}
	if turn != nil {
		turn.record.SessionExpiry += e.driverElapsed(turn, expiryStarted)
		turn.record.SessionsExpired += uint64(expired)
	}
	if expiryErr != nil {
		return 0, expiryErr
	}
	processed, err := e.enqueueAdvanceWithDriver(generationCtx, now, turn, lease)
	if generationCtx.Err() != nil &&
		(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return processed, errEngineNotRunning
	}
	return processed, err
}

func (e *Engine) expireSessions(now time.Time) (int, error) {
	return e.sessions.expireAsync(now)
}

// awaitOwnerTimeAdmission preserves the cancellation and monotonic-time fence
// before session expiry or scheduler work performs visible mutation.
func (e *Engine) awaitOwnerTimeAdmission(ctx context.Context, now time.Time) error {
	return e.awaitOwnerTimeAdmissionWithDriver(ctx, now, nil)
}

func (e *Engine) awaitOwnerTimeAdmissionWithDriver(ctx context.Context, now time.Time, turn *driverTurn) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	queuedAt := e.driverNow(turn)
	response := make(chan error, 1)
	if err := e.enqueue(engineCommand{run: func() {
		if err := ctx.Err(); err != nil {
			response <- err
			return
		}
		if turn != nil {
			turn.record.AdmissionWait += e.driverElapsed(turn, queuedAt)
		}
		response <- e.validateOwnerTime(now)
	}}); err != nil {
		return err
	}
	select {
	case err := <-response:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// validateOwnerTime runs only on the engine owner and returns a stable,
// classified failure without changing owner state or evidence.
func (e *Engine) validateOwnerTime(now time.Time) error {
	if now.Before(e.now) {
		return &RuntimeError{code: RuntimeFailureClockMovedBackwards}
	}
	return nil
}

func (e *Engine) enqueueAdvance(ctx context.Context, now time.Time, lease *engineTimeLease) (int, error) {
	return e.enqueueAdvanceWithDriver(ctx, now, nil, lease)
}

func (e *Engine) enqueueAdvanceWithDriver(ctx context.Context, now time.Time, turn *driverTurn, lease *engineTimeLease) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	queuedAt := e.driverNow(turn)
	response := make(chan advanceResult, 1)
	job := &engineAdvanceJob{ctx: ctx, now: now, queuedAt: queuedAt, turn: turn, lease: lease, response: response}
	if err := e.registerLogicalJob(lease); err != nil {
		return 0, err
	}
	if err := e.enqueue(engineCommand{run: func() {
		e.startAdvanceJob(job)
	}}); err != nil {
		// No command was published, so no owner finalizer can release this half.
		lease.release()
		e.logicalJobs.Done()
		return 0, err
	}
	select {
	case result := <-response:
		return result.processed, result.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

// Step is the narrow worker-run boundary: it advances bounded session
// scheduling, optional primary traffic, and due engine work for one fake or
// real clock instant. Control-plane code does not assemble private schedulers.
func (e *Engine) Step(ctx context.Context, now time.Time, demand []uint64) (EngineStepSnapshot, error) {
	if e == nil {
		return EngineStepSnapshot{}, errEngineConfig
	}
	generationCtx, ok := e.beginStep()
	if !ok {
		return EngineStepSnapshot{}, errEngineNotRunning
	}
	defer func() {
		e.activeSteps.Add(-1)
		e.stepOps.Done()
	}()
	stepCtx, cancel := mergeGenerationContext(generationCtx, ctx)
	defer cancel()
	turn := e.beginDriverTurn(now, "step")
	lease := e.lockTimeTransaction(generationCtx)
	defer lease.release()
	e.driverLockAcquired(turn)
	if err := stepCtx.Err(); err != nil {
		return EngineStepSnapshot{}, err
	}
	if err := e.awaitOwnerTimeAdmissionWithDriver(stepCtx, now, turn); err != nil {
		return EngineStepSnapshot{}, err
	}

	prepareStarted := e.driverNow(turn)
	result := EngineStepSnapshot{}
	resultErr := e.drainLoginResults(now, &result)
	// A non-coordinator generation starts local traffic only after its own
	// readiness latch. Coordinator-controlled generations keep demand nil and
	// remain in bootstrap until their first globally fenced grant.
	if demand != nil {
		e.finishBootstrapIfOnline(now)
	}
	if turn != nil {
		turn.record.StepPreparation += e.driverElapsed(turn, prepareStarted)
	}
	expiryStarted := e.driverNow(turn)
	var expiryRegion *trace.Region
	if trace.IsEnabled() {
		expiryRegion = trace.StartRegion(stepCtx, "wkbench.session_expiry.step")
		if turn != nil {
			trace.Log(stepCtx, "wkbench.driver_turn", strconv.FormatUint(turn.record.Turn, 10))
		}
	}
	expired, expireErr := e.expireSessions(now)
	if expiryRegion != nil {
		expiryRegion.End()
	}
	if turn != nil {
		turn.record.SessionExpiry += e.driverElapsed(turn, expiryStarted)
		turn.record.SessionsExpired += uint64(expired)
	}
	prepareStarted = e.driverNow(turn)
	e.schedulerMetrics.expired.Add(uint64(expired))
	result.Expired = expired
	if expireErr != nil {
		return result, errors.Join(resultErr, expireErr)
	}
	replacementCount := uint64(0)
	poolBeforeLogins := e.sessions.Counts()
	ownedBeforeLogins := poolBeforeLogins.Online + poolBeforeLogins.Starting + poolBeforeLogins.Closing
	if !e.scheduler.bootstrapping && ownedBeforeLogins < e.onlineTarget {
		replacementCount = uint64(e.onlineTarget - ownedBeforeLogins)
	}
	e.scheduler.addReplacements(replacementCount)
	loginBudget, err := e.scheduler.release(now)
	if err != nil {
		return EngineStepSnapshot{}, err
	}
	startingSlots := e.sessions.startingCapacity - poolBeforeLogins.Starting
	scheduled := 0
	for loginBudget > 0 && scheduled < e.maxWork && startingSlots > 0 {
		if ownedBeforeLogins+scheduled >= e.onlineTarget {
			break
		}
		ordinal, ordinalErr := e.scheduler.nextGlobalLoginOrdinal()
		if ordinalErr != nil {
			return result, ordinalErr
		}
		loginSchedule, scheduleErr := e.schedule.Login(ordinal)
		if scheduleErr != nil {
			return result, scheduleErr
		}
		identityKind := loginSchedule.Identity
		if identityKind == LoginNew {
			result.PlannedNew++
			e.schedulerMetrics.plannedNew.Add(1)
		} else {
			result.PlannedReturning++
			e.schedulerMetrics.plannedReturning.Add(1)
		}
		login, actualKind, candidate, available, planErr := e.scheduler.planLogin(e.sessions, e.graph, e.schedule, e.generator.catalog, ordinal, identityKind)
		if planErr != nil {
			return result, planErr
		}
		wasReplacement := e.scheduler.replacements > 0
		e.scheduler.consumeOne()
		loginBudget--
		if !available {
			result.LoginsSkipped++
			e.schedulerMetrics.skipped.Add(1)
			scheduled++
			continue
		}
		globalNewOrdinal := uint64(0)
		if actualKind == LoginNew {
			workerID, localNewIndex := e.graph.identity.Owner(login.UserIndex)
			globalNewOrdinal, planErr = e.schedule.GlobalNewOrdinalFor(workerID, localNewIndex)
			if planErr != nil {
				return result, planErr
			}
			login.NewIdentity = true
		}
		if reserveErr := e.sessions.reserveLogin(login.UID); reserveErr != nil {
			result.LoginsSkipped++
			e.schedulerMetrics.skipped.Add(1)
			if !errors.Is(reserveErr, errSessionOnline) {
				resultErr = errors.Join(resultErr, reserveErr)
			}
			scheduled++
			continue
		}
		if identityKind == LoginReturning && actualKind == LoginNew {
			result.BootstrapNew++
		}
		if actualKind == LoginNew {
			result.AdmittedNew++
			e.schedulerMetrics.admittedNew.Add(1)
			e.scheduler.nextNewIndex++
		} else {
			result.AdmittedReturning++
			e.schedulerMetrics.admittedReturning.Add(1)
		}
		completion := engineLoginResult{
			login: login, kind: actualKind, candidate: candidate, ordinal: ordinal,
			globalNewOrdinal: globalNewOrdinal, replacement: wasReplacement,
		}
		e.startScheduledLogin(generationCtx, completion)
		scheduled++
		startingSlots--
	}
	poolAfterLogins := e.sessions.Counts()
	if scheduled >= e.maxWork &&
		poolAfterLogins.Online+poolAfterLogins.Starting+poolAfterLogins.Closing < e.onlineTarget &&
		(e.scheduler.credit > 0 || e.scheduler.replacements > 0) {
		result.Online = poolAfterLogins.Online
		return result, e.recordRuntimeFailureSync(RuntimeFailureSchedulerCPUSaturated, uint64(e.maxWork))
	}
	if demand != nil {
		traffic, tickErr := e.tick(stepCtx, now, demand)
		result.Traffic = traffic
		if tickErr != nil {
			resultErr = errors.Join(resultErr, tickErr)
		}
	}
	if turn != nil {
		turn.record.StepPreparation += e.driverElapsed(turn, prepareStarted)
	}
	advanced, advanceErr := e.enqueueAdvanceWithDriver(stepCtx, now, turn, lease)
	result.Advanced = advanced
	resultErr = errors.Join(resultErr, advanceErr)
	resultErr = errors.Join(resultErr, e.drainLoginResults(now, &result))
	result.Online = e.sessions.Counts().Online
	return result, resultErr
}

// finishBootstrapIfOnline switches rate regimes only at an explicit traffic
// barrier. It is idempotent so an exact grant retry cannot switch twice.
func (e *Engine) finishBootstrapIfOnline(now time.Time) {
	if !e.scheduler.bootstrapping || e.sessions.Counts().Online < e.onlineTarget {
		return
	}
	e.finishBootstrap(now)
}

// finishBootstrap clears all credit and attempt ordinals whose phase belongs to
// the bootstrap regime before the exact steady login sequence begins.
func (e *Engine) finishBootstrap(now time.Time) {
	if !e.scheduler.bootstrapping {
		return
	}
	e.scheduler.bootstrapping = false
	e.scheduler.lastStep = now
	e.scheduler.credit = 0
	e.scheduler.creditRemainder = 0
	e.scheduler.globalLoginTokens = 0
	e.scheduler.replacements = 0
	e.scheduler.loginOrdinal = 0
	e.bootstrapActivityRefresh = true
	e.bootstrapActivityBarrier = now
}

// refreshBootstrapActivityEligibility starts the bounded eligibility wait at
// the first traffic barrier for activity that could not be offered pre-clock.
// It runs only on the engine owner and preserves deterministic due ordering.
func (e *Engine) refreshBootstrapActivityEligibility(now time.Time) error {
	if !e.bootstrapActivityRefresh {
		return nil
	}
	barrier := e.bootstrapActivityBarrier
	if barrier.IsZero() || barrier.After(now) {
		return errEngineConfig
	}
	for _, work := range e.activity {
		if work == nil || work.kind != engineWorkSend || work.eligibilityDeadline.IsZero() || work.bootstrapDelay < 0 {
			return errEngineConfig
		}
		if work.bootstrapActivity {
			work.due = barrier.Add(work.bootstrapDelay)
			if work.due.Before(barrier) {
				return errEngineConfig
			}
			work.bootstrapActivity = false
		}
		deadlineBase := now
		if work.due.After(deadlineBase) {
			deadlineBase = work.due
		}
		deadline, err := e.newEligibilityDeadline(deadlineBase)
		if err != nil {
			return err
		}
		if deadline.After(work.eligibilityDeadline) {
			work.eligibilityDeadline = deadline
		}
	}
	heap.Init(&e.activity)
	e.bootstrapActivityRefresh = false
	e.bootstrapActivityBarrier = time.Time{}
	e.bootstrapActivityOrigin = time.Time{}
	return nil
}

func (e *Engine) startScheduledLogin(generationCtx context.Context, result engineLoginResult) {
	e.loginOps.Add(1)
	go func() {
		defer e.loginOps.Done()
		_, result.err = e.sessions.loginReserved(generationCtx, generationCtx, result.login)
		select {
		case e.loginResults <- result:
		case <-generationCtx.Done():
		}
	}()
}

func (e *Engine) drainLoginResults(now time.Time, snapshot *EngineStepSnapshot) error {
	var result error
	for processed := 0; processed < e.maxWork; processed++ {
		select {
		case completion := <-e.loginResults:
			if completion.err != nil {
				snapshot.LoginsSkipped++
				e.schedulerMetrics.skipped.Add(1)
				result = errors.Join(result, completion.err)
				continue
			}
			snapshot.LoginsCompleted++
			if completion.kind == LoginNew {
				snapshot.CompletedNew++
				e.schedulerMetrics.completedNew.Add(1)
				_, _, observeErr := e.observeNewUser(completion.login.UserIndex, completion.globalNewOrdinal)
				result = errors.Join(result, observeErr)
			} else {
				snapshot.CompletedReturning++
				e.schedulerMetrics.completedReturning.Add(1)
				result = errors.Join(result, e.scheduleReturningCandidate(completion.candidate, completion.ordinal, now))
			}
			if completion.replacement {
				snapshot.ReplacementLogins++
				e.schedulerMetrics.replacements.Add(1)
			}
		default:
			return result
		}
	}
	return result
}

func mergeGenerationContext(generation, caller context.Context) (context.Context, context.CancelFunc) {
	if caller == nil {
		caller = context.Background()
	}
	ctx, cancel := context.WithCancel(generation)
	stopCaller := context.AfterFunc(caller, cancel)
	return ctx, func() {
		stopCaller()
		cancel()
	}
}

// ObserveSendack completes engine inflight ownership after Verifier processing.
func (e *Engine) ObserveSendack(_ string, ack *frame.SendackPacket, verificationErr error) error {
	response := make(chan error, 1)
	if err := e.enqueueBlocking(engineCommand{run: func() { response <- e.observeSendack(ack, verificationErr) }}); err != nil {
		return err
	}
	return <-response
}

// Snapshot works both while running and after the joined stop baseline.
func (e *Engine) Snapshot() (EngineSnapshot, error) {
	return e.SnapshotContext(context.Background())
}

// SnapshotContext is the cancelable worker-control projection.
func (e *Engine) SnapshotContext(ctx context.Context) (EngineSnapshot, error) {
	snapshot, err := e.WorkerRuntimeSnapshotContext(ctx)
	return snapshot.Engine, err
}

// ScheduleRate serializes a control-plane rate update with the generator's
// sole engine owner. The change takes effect on the next traffic tick.
func (e *Engine) ScheduleRate(rate, burst uint64) error {
	return e.ScheduleRateContext(context.Background(), rate, burst)
}

// ScheduleRateContext is the cancelable worker-control rate update.
func (e *Engine) ScheduleRateContext(ctx context.Context, rate, burst uint64) error {
	if e == nil {
		return errEngineConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.lifecycleMu.Lock()
	generation := e.generation
	generationCtx := e.generationCtx
	e.lifecycleMu.Unlock()
	response := make(chan error, 1)
	if err := e.enqueueBlockingContext(ctx, engineCommand{run: func() {
		if err := ctx.Err(); err != nil {
			response <- err
			return
		}
		if generationCtx == nil || generationCtx.Err() != nil {
			response <- errEngineNotRunning
			return
		}
		e.lifecycleMu.Lock()
		validGeneration := e.running && e.generation == generation && e.generationCtx == generationCtx
		e.lifecycleMu.Unlock()
		if !validGeneration {
			response <- errEngineNotRunning
			return
		}
		response <- e.generator.allocator.ScheduleRate(rate, burst)
	}}); err != nil {
		return err
	}
	select {
	case err := <-response:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-generationCtx.Done():
		return errEngineNotRunning
	}
}

// FencePlannedShutdown marks the post-drain boundary after every admitted
// SEND has reached a terminal correlation outcome. Scheduled activities that
// never crossed admission become neutral planned cancellations at Stop.
func (e *Engine) FencePlannedShutdown(ctx context.Context) error {
	if e == nil {
		return errEngineConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.lifecycleMu.Lock()
	generation := e.generation
	generationCtx := e.generationCtx
	e.lifecycleMu.Unlock()
	response := make(chan error, 1)
	if err := e.enqueueBlockingContext(ctx, engineCommand{run: func() {
		e.drainCompletions()
		drain := e.verifier.DrainSnapshot()
		if drain.PendingUnfinished != 0 || drain.CorrelationOutstanding != 0 || len(e.inflight) != 0 || e.queuedSends != 0 ||
			e.retries.Snapshot().Depth != 0 || e.deferredGroupRoutes != 0 || e.admissionOutstanding != 0 {
			response <- errEngineNotDrained
			return
		}
		e.lifecycleMu.Lock()
		validGeneration := e.running && e.generation == generation && e.generationCtx == generationCtx
		e.lifecycleMu.Unlock()
		if !validGeneration {
			response <- errEngineNotRunning
			return
		}
		e.plannedShutdown = true
		response <- nil
	}}); err != nil {
		return err
	}
	select {
	case err := <-response:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-generationCtx.Done():
		return errEngineNotRunning
	}
}

// EngineWorkerRuntimeSnapshot is one command-serialized engine and generator
// projection used by consistent worker checkpoints.
type EngineWorkerRuntimeSnapshot struct {
	Engine                 EngineSnapshot
	Generated              TrafficGeneratorSnapshot
	DriverDiagnostics      *DriverDiagnosticsSnapshot      `json:"driver_diagnostics,omitempty"`
	AttemptLinkDiagnostics *AttemptLinkDiagnosticsSnapshot `json:"attempt_link_diagnostics,omitempty"`
}

// WorkerRuntimeSnapshot serializes engine and generator evidence in one owner
// command so a concurrent Step cannot advance between the two projections.
func (e *Engine) WorkerRuntimeSnapshot() (EngineWorkerRuntimeSnapshot, error) {
	return e.WorkerRuntimeSnapshotContext(context.Background())
}

// WorkerRuntimeSnapshotContext is the cancelable consistent worker checkpoint.
func (e *Engine) WorkerRuntimeSnapshotContext(ctx context.Context) (EngineWorkerRuntimeSnapshot, error) {
	if e == nil {
		return EngineWorkerRuntimeSnapshot{}, errEngineConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return EngineWorkerRuntimeSnapshot{}, err
	}
	e.lifecycleMu.Lock()
	if !e.running {
		// StartGeneration resets the generator under this same lifecycle fence.
		snapshot := EngineWorkerRuntimeSnapshot{Engine: e.cached, Generated: e.generator.Snapshot(), DriverDiagnostics: e.finalDriverDiagnostics(), AttemptLinkDiagnostics: e.verifier.AttemptLinkDiagnostics(e.generation)}
		e.lifecycleMu.Unlock()
		return snapshot, nil
	}
	if !e.accepting {
		e.lifecycleMu.Unlock()
		return EngineWorkerRuntimeSnapshot{}, errEngineNotRunning
	}
	generation, generationCtx := e.generation, e.generationCtx
	// Stop fences admission under lifecycleMu before waiting on sessionOps.
	e.sessionOps.Add(1)
	e.lifecycleMu.Unlock()
	defer e.sessionOps.Done()
	snapshotCtx, cancel := mergeGenerationContext(generationCtx, ctx)
	defer cancel()
	failure := func(err error) (EngineWorkerRuntimeSnapshot, error) {
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if generationCtx.Err() != nil {
			err = errEngineNotRunning
		}
		return EngineWorkerRuntimeSnapshot{}, err
	}
	select {
	case e.snapshotGate <- struct{}{}:
		defer func() { <-e.snapshotGate }()
	case <-snapshotCtx.Done():
		return failure(snapshotCtx.Err())
	}
	type runtimeSnapshotCapture struct {
		snapshot EngineWorkerRuntimeSnapshot
		sessions sessionSnapshotCapture
		err      error
	}
	response := make(chan runtimeSnapshotCapture, 1)
	if err := e.enqueueBlockingContext(snapshotCtx, engineCommand{run: func() {
		if err := snapshotCtx.Err(); err != nil {
			response <- runtimeSnapshotCapture{err: err}
			return
		}
		e.drainCompletions()
		sessions := e.sessions.captureSnapshot()
		snapshot := EngineWorkerRuntimeSnapshot{
			Engine: e.snapshotFromSessions(sessions.snapshot, true), Generated: e.generator.Snapshot(),
			AttemptLinkDiagnostics: e.verifier.AttemptLinkDiagnostics(e.generation),
		}
		if err := snapshotCtx.Err(); err != nil {
			clear(sessions.clients)
			response <- runtimeSnapshotCapture{err: err}
			return
		}
		response <- runtimeSnapshotCapture{snapshot: snapshot, sessions: sessions}
	}}); err != nil {
		return failure(err)
	}
	var captured runtimeSnapshotCapture
	select {
	case captured = <-response:
	case <-snapshotCtx.Done():
		return failure(snapshotCtx.Err())
	}
	if captured.err != nil {
		return failure(captured.err)
	}
	// Client getters are live observations, not owner work. This call remains
	// synchronous so Stop cannot close a client before its actual probe returns.
	sessions, err := e.sessions.observeSnapshotQueues(snapshotCtx, captured.sessions)
	if err != nil {
		return failure(err)
	}
	captured.snapshot.Engine.TransportQueueDepth = sessions.QueueDepth
	captured.snapshot.Engine.TransportQueueCapacity = sessions.QueueCapacity
	captured.snapshot.Engine.TransportInflight = sessions.TransportInflight
	captured.snapshot.Engine.TransportAdmissionRejected = sessions.TransportAdmissionRejected
	if err := snapshotCtx.Err(); err != nil {
		return failure(err)
	}
	e.lifecycleMu.Lock()
	valid := e.running && e.accepting && e.generation == generation && e.generationCtx == generationCtx
	e.lifecycleMu.Unlock()
	if !valid {
		return failure(errEngineNotRunning)
	}
	return captured.snapshot, nil
}

func (e *Engine) loop(commands <-chan engineCommand, stop <-chan struct{}, done chan<- struct{}) {
	defer func() {
		e.cleanupInflight()
		e.cleanupQueuedSendLeases()
		e.sessions.releaseAllCorrelationLeases()
		e.cleanupPendingActivities()
		e.work = nil
		e.activity = nil
		e.queuedSends = 0
		if e.retries != nil {
			e.retries.entries = nil
			e.retries.byMessage = nil
		}
		e.activeLifecycleTimers = 0
		e.lifecycleByChannel = nil
		e.lifecycleCandidates = [formalLogicalSlotGroups]engineLifecycleCandidateBucket{}
		e.lifecycleCandidateStandbys = [formalLogicalSlotGroups]engineLifecycleCandidateStandbyHeap{}
		e.lifecycleCandidateIndexed = 0
		e.lifecycleCandidateLeaseScanned = 0
		e.activeChannels = nil
		e.activePosition = nil
		e.warmingChannels = nil
		e.pendingChannels = nil
		e.pendingPosition = nil
		e.grantSenders = nil
		e.grantRoutingActive = false
		e.externalGrantsApplied = 0
		e.activeLoops.Add(-1)
		snapshot := e.buildSnapshot(false)
		e.lifecycleMu.Lock()
		e.cached = snapshot
		e.lifecycleMu.Unlock()
		close(done)
	}()
	for {
		if e.advanceJob != nil {
			// Freeze one FIFO prefix. New commands cannot extend this share and
			// starve the same private continuation under sustained control load.
			prefix := min(len(commands), completionFairnessQuantum)
			for range prefix {
				command := <-commands
				command.run()
			}
			if e.advanceJob != nil {
				e.runAdvanceSlice(e.advanceJob)
			}
			continue
		}
		select {
		case command := <-commands:
			command.run()
		case completion := <-e.completions:
			e.observeCompletion(completion)
		case <-stop:
			return
		}
	}
}

func (e *Engine) enqueue(command engineCommand) error {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	if !e.running || !e.accepting {
		return errEngineNotRunning
	}
	commands := e.commands
	select {
	case commands <- command:
		return nil
	default:
		e.commandSaturation.Add(1)
		_ = e.evidence.Record(EvidenceEvent{Class: FailureClassHarness, Stage: EvidenceStageCapacity, Code: FailureCodeEngineQueueSaturated, Value: uint64(e.commandCapacity)})
		return &RuntimeError{code: RuntimeFailureEngineQueueSaturated}
	}
}

func (e *Engine) enqueueBlocking(command engineCommand) error {
	return e.enqueueBlockingContext(context.Background(), command)
}

func (e *Engine) enqueueBlockingContext(ctx context.Context, command engineCommand) error {
	if ctx == nil {
		ctx = context.Background()
	}
	e.lifecycleMu.Lock()
	if !e.running || e.stopping {
		e.lifecycleMu.Unlock()
		return errEngineNotRunning
	}
	commands := e.commands
	generationCtx := e.generationCtx
	e.lifecycleMu.Unlock()
	select {
	case commands <- command:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-generationCtx.Done():
		return errEngineNotRunning
	}
}

func (e *Engine) sessionSendack(_ string, ack *frame.SendackPacket, verificationErr error) {
	e.enqueueSessionCompletion(engineCompletion{ack: ack, verificationErr: verificationErr})
}

func (e *Engine) sessionAsyncSendError(_ string, clientSeq uint64, clientMsgNo string) {
	observedAt := e.clock.Now()
	e.verifier.ObserveAttemptErrorAt(clientMsgNo, clientSeq, observedAt)
	e.enqueueSessionCompletion(engineCompletion{clientSeq: clientSeq, clientMsgNo: clientMsgNo, observedAt: observedAt})
}

func (e *Engine) enqueueSessionCompletion(completion engineCompletion) {
	e.lifecycleMu.Lock()
	if !e.running {
		e.lifecycleMu.Unlock()
		return
	}
	completions := e.completions
	stop := e.stop
	e.lifecycleMu.Unlock()
	select {
	case completions <- completion:
	case <-stop:
	}
}

func (e *Engine) addSendWork(intent TrafficIntent, attempt uint8, due time.Time) error {
	return e.addSendWorkAt(intent, attempt, due, e.clock.Now())
}

// addSendWorkAt keeps route selection and lease acquisition on one owner
// admission instant. A large grant may cross a session deadline while its
// intents are routed; consulting the process clock again would turn normal
// lifecycle churn into a partial grant failure.
func (e *Engine) addSendWorkAt(intent TrafficIntent, attempt uint8, due, admittedAt time.Time) error {
	if e.futureCount() >= e.workCapacity {
		return e.recordRuntimeFailure(RuntimeFailureEngineQueueSaturated, uint64(e.workCapacity))
	}
	// Admission owns the current session until this work reaches its terminal
	// result, including work deliberately scheduled beyond the session's
	// nominal TTL. Validate against admission time, not the future due time.
	if attempt == 0 && !e.sessions.acquireSendAndCorrelationLease(intent, admittedAt) {
		return errSessionOffline
	}
	return e.addLeasedSendWorkAt(intent, attempt, due)
}

// addLeasedSendWorkAt transfers a grant route whose session lease was already
// acquired atomically with final route validation. A capacity failure releases
// that ownership before returning so a rejected grant cannot pin session churn.
func (e *Engine) addLeasedSendWorkAt(intent TrafficIntent, attempt uint8, due time.Time) error {
	return e.addLeasedSendWorkBefore(intent, attempt, due, time.Time{})
}

func (e *Engine) addLeasedSendWorkBefore(intent TrafficIntent, attempt uint8, due, deadline time.Time) error {
	if e.futureCount() >= e.workCapacity {
		capacityErr := e.recordRuntimeFailure(RuntimeFailureEngineQueueSaturated, uint64(e.workCapacity))
		if attempt == 0 {
			return errors.Join(capacityErr, e.releaseUnstartedSendLease(intent))
		}
		return capacityErr
	}
	work := &engineWork{due: due, dispatchDeadline: deadline, kind: engineWorkSend, intent: intent, attempt: attempt, order: e.nextOrder}
	e.nextOrder++
	heap.Push(&e.work, work)
	e.queuedSends++
	if intent.Kind == TrafficPerson && intent.MetaCreateCandidate && intent.ChannelID != "" {
		e.warmingChannels[intent.ChannelID] = struct{}{}
	}
	e.observeWorkPeak()
	return nil
}

func (e *Engine) addWork(work *engineWork) error {
	if e.futureCount() >= e.workCapacity {
		return e.recordRuntimeFailure(RuntimeFailureEngineQueueSaturated, uint64(e.workCapacity))
	}
	work.order = e.nextOrder
	e.nextOrder++
	heap.Push(&e.work, work)
	e.observeWorkPeak()
	return nil
}

// addDeferredGroupRouteBefore retains one accepted primary grant whose fixed group
// temporarily lacks the sender/recipient pair required by sampled delivery.
func (e *Engine) addDeferredGroupRouteBefore(intent TrafficIntent, now, dispatchDeadline time.Time) error {
	deadline, err := e.newEligibilityDeadline(now)
	if err != nil {
		return err
	}
	due := now.Add(activityRouteDeferral)
	if !due.After(now) || !due.Before(deadline) {
		return errEngineConfig
	}
	work := &engineWork{
		due: due, eligibilityDeadline: deadline, dispatchDeadline: dispatchDeadline, kind: engineWorkGroupRoute, intent: intent,
	}
	if err := e.addWork(work); err != nil {
		return err
	}
	e.deferredGroupRoutes++
	return nil
}

func (e *Engine) retryDeferredGroupRoute(work *engineWork, now time.Time) error {
	if work == nil || work.kind != engineWorkGroupRoute || work.intent.Kind != TrafficGroup ||
		work.eligibilityDeadline.IsZero() || e.deferredGroupRoutes <= 0 {
		return errEngineConfig
	}
	// Roster availability is established here, after any owner-command wait;
	// it must not inherit an earlier scheduler sample as its dispatch origin.
	if availableAt := e.clock.Now(); availableAt.After(now) {
		now = availableAt
	}
	if !work.eligibilityDeadline.After(now) {
		e.deferredGroupRoutes--
		e.activityUnderDelivered++
		return e.recordGroupUnderDelivery(work.intent, FailureCodeOfferedDeferredGroupEligibility)
	}
	admit := func(intent TrafficIntent) bool {
		return e.sessions.acquireSendAndCorrelationLease(intent, now)
	}
	routed, available, err := e.tryRouteGroupGrantWithAdmission(work.intent, now, admit)
	if err != nil {
		e.deferredGroupRoutes--
		return err
	}
	if !available {
		work.due = now.Add(activityRouteDeferral)
		if !work.due.After(now) || !work.due.Before(work.eligibilityDeadline) {
			e.deferredGroupRoutes--
			e.activityUnderDelivered++
			return e.recordGroupUnderDelivery(work.intent, FailureCodeOfferedDeferredGroupEligibility)
		}
		if err := e.addWork(work); err != nil {
			e.deferredGroupRoutes--
			return err
		}
		return nil
	}
	e.deferredGroupRoutes--
	due, deadline := now, work.dispatchDeadline
	if !deadline.IsZero() {
		// Missing roster members retain their existing bounded eligibility wait.
		// Recovery may not send before the planned arrival. After that arrival,
		// only time spent waiting to dispatch an eligible route is scheduler lag.
		if plannedDue := deadline.Add(-grantDispatchTolerance); plannedDue.After(due) {
			due = plannedDue
		}
		deadline = due.Add(grantDispatchTolerance)
		if deadline.After(work.eligibilityDeadline) {
			deadline = work.eligibilityDeadline
		}
	}
	return e.addLeasedSendWorkBefore(routed, 0, due, deadline)
}

func (e *Engine) addActivity(work *engineWork) error {
	if work == nil || work.kind != engineWorkSend {
		return errEngineConfig
	}
	if !work.senderLoginBound && work.intent.Logical.Sender != "" {
		if loginOrdinal, ok := e.sessions.sendLoginOrdinalAt(work.intent.Logical.Sender, e.now); ok {
			work.senderLoginOrdinal = loginOrdinal
			work.senderLoginBound = true
		}
	}
	if work.eligibilityDeadline.IsZero() {
		deadline, err := e.newEligibilityDeadline(work.due)
		if err != nil {
			return err
		}
		work.eligibilityDeadline = deadline
	}
	if !work.eligibilityDeadline.After(work.due) {
		return errEngineConfig
	}
	if e.futureCount() >= e.workCapacity {
		return e.recordRuntimeFailure(RuntimeFailureEngineQueueSaturated, uint64(e.workCapacity))
	}
	work.order = e.nextOrder
	e.nextOrder++
	heap.Push(&e.activity, work)
	e.observeWorkPeak()
	return nil
}

func (e *Engine) newEligibilityDeadline(due time.Time) (time.Time, error) {
	if due.UnixNano() > math.MaxInt64-int64(e.activityEligibilityWindow) {
		return time.Time{}, errEngineConfig
	}
	deadline := due.Add(e.activityEligibilityWindow)
	if !deadline.After(due) {
		return time.Time{}, errEngineConfig
	}
	return deadline, nil
}

func (e *Engine) futureCount() int { return len(e.work) + len(e.activity) + e.admissionOutstanding }

func (e *Engine) observeWorkPeak() {
	if current := e.futureCount(); current > e.workPeak {
		e.workPeak = current
	}
}

func (e *Engine) drainCompletions() {
	e.drainCompletionBatch(completionFairnessQuantum)
}

// drainCompletionBatch gives completion work a fixed share of an owner turn.
// A busy producer cannot keep an already-admitted grant or SEND out forever.
func (e *Engine) drainCompletionBatch(limit int) uint64 {
	var count uint64
	for count < uint64(limit) {
		select {
		case completion := <-e.completions:
			e.observeCompletion(completion)
			count++
		default:
			return count
		}
	}
	return count
}

func (e *Engine) observeCompletion(completion engineCompletion) {
	switch {
	case completion.ack != nil:
		_ = e.observeSendack(completion.ack, completion.verificationErr)
	case completion.clientMsgNo != "":
		_ = e.verifier.ResolveAttemptErrorAt(completion.clientMsgNo, completion.clientSeq, completion.observedAt)
		inflight := e.inflight[completion.clientMsgNo]
		if inflight != nil && inflight.currentClientSeq == completion.clientSeq {
			_ = e.scheduleRetry(inflight, e.clock.Now(), retryExhaustedTransportError)
		}
	}
}

func (e *Engine) processWork(ctx context.Context, work *engineWork, now time.Time) error {
	switch work.kind {
	case engineWorkSend:
		var dispatchFailure FailureCode
		if !work.dispatchDeadline.IsZero() {
			// Keep the original strict deadline and short-circuit clock reads.
			if now.After(work.dispatchDeadline) {
				dispatchFailure = FailureCodeOfferedDispatchSampledDeadline
			} else {
				fresh := e.clock.Now()
				if fresh.After(work.dispatchDeadline) {
					dispatchFailure = FailureCodeOfferedDispatchFreshDeadline
					e.recordDriverMiss(work, now, fresh)
				}
			}
		}
		if dispatchFailure != 0 {
			e.recordDriverCPUDeadlineMiss(dispatchFailure)
			e.activityUnderDelivered++
			e.releaseMetaCreateCandidate(work.intent)
			return errors.Join(
				e.recordUnderDelivery(dispatchFailure, 1),
				e.settleLifecycleInitialActivity(work.intent),
				e.releaseUnstartedSendLease(work.intent),
			)
		}
		return e.queueAttempt(work.intent, work.attempt, now, work.dispatchDeadline,
			e.newDriverSDKAdmissionTrace(work.due, now, work.dispatchDeadline))
	case engineWorkTimeout:
		inflight := e.inflight[work.intent.Logical.ClientMsgNo]
		if inflight == nil || inflight.attempt != work.attempt || inflight.currentClientSeq != work.clientSeq {
			return nil
		}
		inflight.timeout = nil
		return e.scheduleRetry(inflight, now, retryExhaustedAttemptTimeout)
	case engineWorkLifecycle:
		if work.schedule.Class != LifecycleRevisit {
			return e.completeLifecycleTimer(work, now)
		}
		if work.lifecycleLeaseInvalidated {
			return errors.Join(e.completeLifecycleTimer(work, now), &RuntimeError{code: RuntimeFailureLifecycleLeaseInvalidated})
		}
		if work.lifecycleFenceExhausted {
			return errors.Join(e.completeLifecycleTimer(work, now), &RuntimeError{code: RuntimeFailureLifecycleFenceExhausted})
		}
		if work.schedule.RequiresColdRuntimeEvidence && !work.coldConfirmed {
			return e.completeLifecycleTimer(work, now)
		}
		if work.eligibilityDeadline.IsZero() {
			return errEngineConfig
		}
		if !work.eligibilityDeadline.After(now) {
			return e.expireLifecycleWork(work, now)
		}
		sender := work.requiredSender
		if sender != "" {
			if !e.sessions.IsOnline(sender) {
				return e.deferLifecycleWork(work, now)
			}
		} else {
			ownerOnline := e.sessions.IsOnline(work.edge.OwnerUID)
			peerOnline := e.sessions.IsOnline(work.edge.PeerUID)
			switch {
			case !ownerOnline && !peerOnline:
				return e.deferLifecycleWork(work, now)
			case ownerOnline && !peerOnline:
				sender = work.edge.OwnerUID
			case !ownerOnline && peerOnline:
				sender = work.edge.PeerUID
			}
		}
		if err := e.completeLifecycleTimer(work, now); err != nil {
			return err
		}
		return e.scheduleRelationshipMessagesFrom(
			work.edge, work.relationshipOrdinal, 8, work.schedule.RevisitMessages,
			work.due, work.schedule.InitialBurst.Window, sender, 0,
		)
	case engineWorkGroupRoute:
		return e.retryDeferredGroupRoute(work, now)
	default:
		return errEngineConfig
	}
}

func (e *Engine) deferLifecycleWork(work *engineWork, now time.Time) error {
	if work == nil || work.eligibilityDeadline.IsZero() {
		return errEngineConfig
	}
	if !work.eligibilityDeadline.After(now) {
		return e.expireLifecycleWork(work, now)
	}
	deferred := now.Add(activityRouteDeferral)
	if !deferred.After(now) {
		return errEngineConfig
	}
	if !deferred.Before(work.eligibilityDeadline) {
		return e.expireLifecycleWork(work, now)
	}
	work.due = deferred
	return e.addWork(work)
}

func (e *Engine) expireLifecycleWork(work *engineWork, now time.Time) error {
	canceledByChurn := false
	if work != nil {
		if work.requiredSender != "" {
			canceledByChurn = !e.sessions.sendEligibleAt(work.requiredSender, now)
		} else {
			canceledByChurn = !e.sessions.sendEligibleAt(work.edge.OwnerUID, now) &&
				!e.sessions.sendEligibleAt(work.edge.PeerUID, now)
		}
	}
	if err := e.completeLifecycleTimer(work, now); err != nil {
		return err
	}
	// A revisit belongs to the session generation that scheduled it. Natural
	// session churn may invalidate every eligible endpoint before the revisit
	// crosses SEND admission; that is a planned cancellation, not offered-load
	// loss. An eligible endpoint that remains blocked through the deadline still
	// fails closed below.
	if canceledByChurn {
		e.activityPlannedCanceled++
		return nil
	}
	e.activityUnderDelivered++
	return e.recordUnderDelivery(FailureCodeOfferedLifecycleEligibility, 1)
}

// installLifecycleTimer replaces only the current channel generation and
// removes any old generation from both candidate tiers before publication.
func (e *Engine) installLifecycleTimer(work *engineWork) {
	if work == nil || work.edge.PersonChannelID == "" {
		return
	}
	e.removeLifecycleApprovalReplayForChannel(work.edge.PersonChannelID, work.lifecycleTimerToken)
	if existing := e.lifecycleByChannel[work.edge.PersonChannelID]; existing != nil && existing != work {
		e.removeLifecycleCandidate(existing)
	}
	e.lifecycleByChannel[work.edge.PersonChannelID] = work
}

// settleLifecycleInitialActivity closes one exact scheduled initial SEND. A
// candidate is indexable only after every initial SEND for its timer either
// completed or was neutrally canceled before admission.
func (e *Engine) settleLifecycleInitialActivity(intent TrafficIntent) error {
	if intent.Domain != LogicalDomainLifecycle || intent.lifecycleTimerToken == 0 {
		return nil
	}
	work := e.lifecycleByChannel[intent.ChannelID]
	if work == nil || work.lifecycleTimerToken != intent.lifecycleTimerToken {
		return nil
	}
	if work.initialActivityPending <= 0 {
		return errEngineConfig
	}
	work.initialActivityPending--
	if work.initialActivityPending == 0 {
		e.offerLifecycleCandidate(work)
	}
	return nil
}

// retainCompletedLifecycleApprovalReplay atomically creates the bounded retry
// window before a confirmed live timer is removed. It prunes only under
// capacity pressure, so ordinary completion remains constant-time.
func (e *Engine) retainCompletedLifecycleApprovalReplay(work *engineWork, now time.Time) error {
	if work == nil || work.edge.PersonChannelID == "" || work.lifecycleTimerToken == 0 || work.activityVersion == 0 ||
		now.IsZero() || e.lifecycleApprovalReplays == nil || e.lifecycleApprovalReplayByChannel == nil {
		return errEngineConfig
	}
	digest := sha256.Sum256([]byte(work.edge.PersonChannelID))
	if replay, exists := e.lifecycleApprovalReplays[work.lifecycleTimerToken]; exists {
		if replay.channelDigest == digest && replay.activityVersion == work.activityVersion {
			replay.expiresAt = now.Add(lifecycleApprovalReplayRetention)
			e.lifecycleApprovalReplays[work.lifecycleTimerToken] = replay
			return nil
		}
		return e.recordRuntimeFailure(RuntimeFailureLifecycleReplaySaturated, uint64(len(e.lifecycleApprovalReplays)))
	}
	previousToken, replacesChannel := e.lifecycleApprovalReplayByChannel[digest]
	if !replacesChannel && len(e.lifecycleApprovalReplays) >= lifecycleApprovalReplayCapacity {
		e.pruneExpiredLifecycleApprovalReplays(now)
		if len(e.lifecycleApprovalReplays) >= lifecycleApprovalReplayCapacity {
			return e.recordRuntimeFailure(RuntimeFailureLifecycleReplaySaturated, uint64(lifecycleApprovalReplayCapacity))
		}
	}
	if replacesChannel {
		delete(e.lifecycleApprovalReplays, previousToken)
	}
	e.lifecycleApprovalReplays[work.lifecycleTimerToken] = engineLifecycleApprovalReplay{
		channelDigest: digest, activityVersion: work.activityVersion,
		expiresAt: now.Add(lifecycleApprovalReplayRetention),
	}
	e.lifecycleApprovalReplayByChannel[digest] = work.lifecycleTimerToken
	return nil
}

// removeLifecycleApprovalReplay removes only the exact timer tuple and keeps
// the token and digest indexes consistent when activity invalidates approval.
func (e *Engine) removeLifecycleApprovalReplay(work *engineWork) {
	if work == nil || work.edge.PersonChannelID == "" {
		return
	}
	digest := sha256.Sum256([]byte(work.edge.PersonChannelID))
	replay, exists := e.lifecycleApprovalReplays[work.lifecycleTimerToken]
	if !exists || replay.channelDigest != digest || replay.activityVersion != work.activityVersion {
		return
	}
	e.removeLifecycleApprovalReplayToken(work.lifecycleTimerToken, replay)
}

// removeLifecycleApprovalReplayForChannel rejects a completed same-channel
// ABA token while preserving an exact reinstall and dual-index consistency.
func (e *Engine) removeLifecycleApprovalReplayForChannel(personChannelID string, exceptToken uint64) {
	if personChannelID == "" {
		return
	}
	digest := sha256.Sum256([]byte(personChannelID))
	token, exists := e.lifecycleApprovalReplayByChannel[digest]
	if !exists || token == exceptToken {
		return
	}
	delete(e.lifecycleApprovalReplays, token)
	delete(e.lifecycleApprovalReplayByChannel, digest)
}

// removeLifecycleApprovalReplayToken deletes one known token record and the
// reverse digest entry only when it still points back to that exact token.
func (e *Engine) removeLifecycleApprovalReplayToken(token uint64, replay engineLifecycleApprovalReplay) {
	delete(e.lifecycleApprovalReplays, token)
	if indexedToken, indexed := e.lifecycleApprovalReplayByChannel[replay.channelDigest]; indexed && indexedToken == token {
		delete(e.lifecycleApprovalReplayByChannel, replay.channelDigest)
	}
}

// pruneExpiredLifecycleApprovalReplays performs one capacity-bounded scan and
// preserves both indexes while reclaiming completed retry windows.
func (e *Engine) pruneExpiredLifecycleApprovalReplays(now time.Time) {
	for token, replay := range e.lifecycleApprovalReplays {
		if e.lifecycleApprovalReplayPruneScanned < math.MaxUint64 {
			e.lifecycleApprovalReplayPruneScanned++
		}
		if now.Before(replay.expiresAt) {
			continue
		}
		e.removeLifecycleApprovalReplayToken(token, replay)
	}
}

// runtimeFailureTerminatesGeneration recognizes only failures after which
// continuing could orphan owner state or violate time ordering.
func runtimeFailureTerminatesGeneration(err error) bool {
	if err == nil {
		return false
	}
	if runtimeErr, ok := err.(*RuntimeError); ok {
		switch runtimeErr.Code() {
		case RuntimeFailureClockMovedBackwards, RuntimeFailureLifecycleReplaySaturated:
			return true
		default:
			return false
		}
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range joined.Unwrap() {
			if runtimeFailureTerminatesGeneration(child) {
				return true
			}
		}
		return false
	}
	if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return runtimeFailureTerminatesGeneration(wrapped.Unwrap())
	}
	return false
}

// offerLifecycleCandidate keeps every production-eligible live timer in the
// WorkCapacity-bounded primary-or-standby index. It never scans channel state.
func (e *Engine) offerLifecycleCandidate(work *engineWork) {
	slot, _, _, eligible := e.lifecycleCandidateSlotForAt(work, e.clock.Now())
	if !eligible {
		e.removeLifecycleCandidate(work)
		return
	}
	if work.lifecycleCandidateTier != engineLifecycleCandidateNone {
		e.removeLifecycleCandidate(work)
		if work.lifecycleCandidateTier != engineLifecycleCandidateNone {
			return
		}
	}
	// Production timers enter only after addWork, whose futureCount cannot
	// exceed WorkCapacity. This guard also bounds malformed direct test input.
	if e.lifecycleCandidateIndexed >= e.workCapacity {
		return
	}
	bucket := &e.lifecycleCandidates[slot]
	if int(bucket.count) == lifecyclePerSlot {
		worst := 0
		for position := 1; position < int(bucket.count); position++ {
			if lifecycleCandidateWorkLess(bucket.items[worst].work, bucket.items[position].work) {
				worst = position
			}
		}
		if lifecycleCandidateWorkLess(work, bucket.items[worst].work) {
			demoted := bucket.items[worst].work
			if e.detachLifecyclePrimary(demoted) {
				e.addLifecycleStandby(slot, demoted)
				e.addLifecyclePrimary(slot, work)
				return
			}
			e.addLifecycleStandby(slot, work)
			return
		}
		e.addLifecycleStandby(slot, work)
		return
	}
	e.addLifecyclePrimary(slot, work)
}

// lifecycleCandidateSlotFor validates one current live timer and returns its
// immutable logical Slot bucket without mutating either candidate tier.
func (e *Engine) lifecycleCandidateSlotFor(work *engineWork) (int, bool) {
	if work == nil || e.lifecycleByChannel[work.edge.PersonChannelID] != work || work.schedule.Class != LifecycleRevisit ||
		!work.schedule.RequiresColdRuntimeEvidence || work.lifecycleTimerToken == 0 || work.activityVersion == 0 ||
		work.initialActivityPending != 0 || work.initialSequence == 0 || work.lastActivityAt.IsZero() || !work.observedLoaded ||
		work.lifecycleLeaseInvalidated || work.lifecycleFenceExhausted || !validLifecyclePersonChannelID(work.edge.PersonChannelID) {
		return 0, false
	}
	quietNotBefore := work.lastActivityAt.Add(lifecycleNaturalQuiet + time.Nanosecond)
	quietDeadline := work.due.Add(-lifecycleReheatAdmissionReserve - time.Nanosecond)
	if quietDeadline.Sub(quietNotBefore) < lifecycleMinimumColdObservationWindow {
		return 0, false
	}
	hashSlot := lifecycleHashSlotForKey(work.edge.PersonChannelID, formalHashSlots)
	slotID, ok := e.lifecycleCandidateSlots.Lookup(hashSlot)
	if !ok || slotID == 0 || slotID > formalLogicalSlotGroups {
		return 0, false
	}
	return int(slotID) - 1, true
}

// lifecycleCandidateSlotForAt requires that one structurally current timer
// still has an unstarted natural-quiet interval at the explicit lease cut.
func (e *Engine) lifecycleCandidateSlotForAt(work *engineWork, now time.Time) (int, time.Time, time.Time, bool) {
	slot, eligible := e.lifecycleCandidateSlotFor(work)
	if !eligible || now.IsZero() {
		return 0, time.Time{}, time.Time{}, false
	}
	if work.schedule.RevisitMessages >= minimumRevisitMessages && work.schedule.RevisitMessages <= maximumRevisitMessages {
		// Leasing converts this otherwise neutral churn timer into a mandatory
		// five-second product proof. Never promise it when an endpoint that will
		// actually send this revisit cannot outlive the proof. A one-way target
		// is not a sender and therefore need not retain a worker-owned session;
		// the proof reads durable sequence advancement from every service node.
		proofDeadline := work.due.Add(lifecycleReheatDeadline)
		if !proofDeadline.After(work.due) ||
			!e.lifecycleReheatSendersEligibleAt(work, proofDeadline) {
			return 0, time.Time{}, time.Time{}, false
		}
	}
	quietNotBefore := work.lastActivityAt.Add(lifecycleNaturalQuiet + time.Nanosecond)
	quietDeadline := work.due.Add(-lifecycleReheatAdmissionReserve - time.Nanosecond)
	if !quietNotBefore.After(now) {
		return 0, time.Time{}, time.Time{}, false
	}
	return slot, quietNotBefore, quietDeadline, true
}

// lifecycleReheatSendersEligibleAt mirrors scheduleRelationshipMessagesFrom's
// sender selection without retaining identities or reserving a SEND lease.
// Required-sender returning work uses that one generation for the whole burst;
// ordinary one-way and alternating work checks each distinct planned sender.
func (e *Engine) lifecycleReheatSendersEligibleAt(work *engineWork, at time.Time) bool {
	if e == nil || work == nil || at.IsZero() {
		return false
	}
	if work.requiredSender != "" {
		return e.sessions.sendEligibleAt(work.requiredSender, at)
	}
	direction, err := e.traffic.DirectionFor(work.relationshipOrdinal)
	if err != nil {
		return false
	}
	var checked [2]string
	checkedCount := 0
	for messageIndex := 0; messageIndex < work.schedule.RevisitMessages; messageIndex++ {
		sender, senderErr := SenderFor(direction, uint64(messageIndex), work.edge.OwnerUID, work.edge.PeerUID)
		if senderErr != nil {
			return false
		}
		alreadyChecked := false
		for index := 0; index < checkedCount; index++ {
			alreadyChecked = alreadyChecked || checked[index] == sender
		}
		if alreadyChecked {
			continue
		}
		if checkedCount == len(checked) || !e.sessions.sendEligibleAt(sender, at) {
			return false
		}
		checked[checkedCount] = sender
		checkedCount++
	}
	return checkedCount > 0
}

// addLifecyclePrimary appends into one known-vacant fixed primary bucket and
// records the exact entry fences used by bounded lease reconstruction.
func (e *Engine) addLifecyclePrimary(slot int, work *engineWork) {
	if work == nil || slot < 0 || slot >= formalLogicalSlotGroups {
		return
	}
	bucket := &e.lifecycleCandidates[slot]
	position := int(bucket.count)
	bucket.items[position] = engineLifecycleCandidateEntry{work: work, timerToken: work.lifecycleTimerToken, activityVersion: work.activityVersion}
	bucket.count++
	work.lifecycleCandidateTier = engineLifecycleCandidatePrimary
	work.lifecycleCandidateSlot = uint8(slot + 1)
	work.lifecycleCandidatePosition = position
	e.lifecycleCandidateIndexed++
}

// addLifecycleStandby inserts one current timer into its Slot-local min-heap;
// the aggregate primary-plus-standby count remains WorkCapacity-bounded.
func (e *Engine) addLifecycleStandby(slot int, work *engineWork) {
	if work == nil || slot < 0 || slot >= formalLogicalSlotGroups {
		return
	}
	work.lifecycleCandidateTier = engineLifecycleCandidateStandby
	work.lifecycleCandidateSlot = uint8(slot + 1)
	heap.Push(&e.lifecycleCandidateStandbys[slot], work)
	e.lifecycleCandidateIndexed++
}

// removeLifecycleCandidate removes one exact work from either tier and fills a
// primary vacancy only from the same Slot's best current standby.
func (e *Engine) removeLifecycleCandidate(work *engineWork) {
	if work == nil {
		return
	}
	switch work.lifecycleCandidateTier {
	case engineLifecycleCandidatePrimary:
		slot := int(work.lifecycleCandidateSlot) - 1
		if e.detachLifecyclePrimary(work) {
			e.promoteLifecycleStandby(slot)
		}
	case engineLifecycleCandidateStandby:
		e.detachLifecycleStandby(work)
	}
}

// detachLifecyclePrimary swap-removes one exact primary pointer without
// promotion so callers can atomically choose demotion or refill behavior.
func (e *Engine) detachLifecyclePrimary(work *engineWork) bool {
	if work == nil || work.lifecycleCandidateTier != engineLifecycleCandidatePrimary {
		return false
	}
	slot := int(work.lifecycleCandidateSlot) - 1
	position := work.lifecycleCandidatePosition
	if slot < 0 || slot >= formalLogicalSlotGroups {
		return false
	}
	bucket := &e.lifecycleCandidates[slot]
	if position < 0 || position >= int(bucket.count) || bucket.items[position].work != work {
		return false
	}
	last := int(bucket.count) - 1
	if position != last {
		bucket.items[position] = bucket.items[last]
		moved := bucket.items[position].work
		moved.lifecycleCandidatePosition = position
	}
	bucket.items[last] = engineLifecycleCandidateEntry{}
	bucket.count--
	work.lifecycleCandidateTier = engineLifecycleCandidateNone
	work.lifecycleCandidateSlot = 0
	work.lifecycleCandidatePosition = 0
	e.lifecycleCandidateIndexed--
	return true
}

// detachLifecycleStandby removes one exact heap pointer in O(log WorkCapacity)
// and leaves mismatched location metadata untouched to fail closed.
func (e *Engine) detachLifecycleStandby(work *engineWork) bool {
	if work == nil || work.lifecycleCandidateTier != engineLifecycleCandidateStandby {
		return false
	}
	slot := int(work.lifecycleCandidateSlot) - 1
	position := work.lifecycleCandidatePosition
	if slot < 0 || slot >= formalLogicalSlotGroups || position < 0 || position >= len(e.lifecycleCandidateStandbys[slot]) ||
		e.lifecycleCandidateStandbys[slot][position] != work {
		return false
	}
	heap.Remove(&e.lifecycleCandidateStandbys[slot], position)
	work.lifecycleCandidateTier = engineLifecycleCandidateNone
	work.lifecycleCandidateSlot = 0
	work.lifecycleCandidatePosition = 0
	e.lifecycleCandidateIndexed--
	return true
}

// promoteLifecycleStandby moves only the best valid same-Slot standby into a
// primary vacancy; invalidated, exhausted, and ABA-stale work is discarded.
func (e *Engine) promoteLifecycleStandby(slot int) {
	e.promoteLifecycleStandbyAt(slot, e.clock.Now())
}

// promoteLifecycleStandbyAt discards expired heap entries and promotes only a
// replacement whose full quiet interval remains observable at the lease cut.
func (e *Engine) promoteLifecycleStandbyAt(slot int, now time.Time) {
	if slot < 0 || slot >= formalLogicalSlotGroups || int(e.lifecycleCandidates[slot].count) >= lifecyclePerSlot {
		return
	}
	standbys := &e.lifecycleCandidateStandbys[slot]
	for standbys.Len() > 0 {
		work := heap.Pop(standbys).(*engineWork)
		work.lifecycleCandidateTier = engineLifecycleCandidateNone
		work.lifecycleCandidateSlot = 0
		work.lifecycleCandidatePosition = 0
		e.lifecycleCandidateIndexed--
		currentSlot, _, _, eligible := e.lifecycleCandidateSlotForAt(work, now)
		if !eligible || currentSlot != slot {
			continue
		}
		e.addLifecyclePrimary(slot, work)
		return
	}
}

// lifecycleCandidateWorkLess is the stable primary/standby priority key:
// earliest due, then canonical channel ID, then generation-local timer token.
func lifecycleCandidateWorkLess(left, right *engineWork) bool {
	if left == nil {
		return right != nil
	}
	if right == nil {
		return false
	}
	if !left.due.Equal(right.due) {
		return left.due.Before(right.due)
	}
	if left.edge.PersonChannelID != right.edge.PersonChannelID {
		return left.edge.PersonChannelID < right.edge.PersonChannelID
	}
	return left.lifecycleTimerToken < right.lifecycleTimerToken
}

// completeLifecycleTimer atomically retains the completed approval retry
// window before deleting its live identity. A retention failure leaves the
// live timer intact so the real reheat cannot run without idempotent replay.
func (e *Engine) completeLifecycleTimer(work *engineWork, now time.Time) error {
	if e.lifecycleByChannel[work.edge.PersonChannelID] == work && work.schedule.Class == LifecycleRevisit &&
		work.schedule.RequiresColdRuntimeEvidence && work.coldConfirmed &&
		!work.lifecycleLeaseInvalidated && !work.lifecycleFenceExhausted {
		if err := e.retainCompletedLifecycleApprovalReplay(work, now); err != nil {
			return err
		}
	}
	e.removeLifecycleCandidate(work)
	if e.lifecycleByChannel[work.edge.PersonChannelID] == work {
		delete(e.lifecycleByChannel, work.edge.PersonChannelID)
	}
	removedActive := false
	if work.schedule.Class == LifecycleRotating || work.schedule.Class == LifecycleLong {
		removedActive = e.removeActiveChannel(work.edge.PersonChannelID)
		e.removePendingChannel(work.edge.PersonChannelID)
	}
	if e.activeLifecycleTimers > 0 {
		e.activeLifecycleTimers--
	}
	if removedActive {
		e.promotePendingChannels(now)
	}
	return nil
}

func (e *Engine) processAttempt(ctx context.Context, intent TrafficIntent, attempt uint8, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return e.queueAttempt(intent, attempt, now, time.Time{}, nil)
}

// startSDKAttempt runs on the owner only when an executor can call the SDK.
// Queued tickets have no verifier SEND or attempt clock before this transition.
func (e *Engine) startSDKAttempt(intent TrafficIntent, attempt uint8, now, dispatchDeadline time.Time, diagnostic *driverSDKAdmissionTrace) engineAdmissionStart {
	// The execution deadline and attempt registration share one fresh sample,
	// avoiding both an extra clock read and different admission origins.
	attemptAt := e.clock.Now()
	rawAttemptAt := attemptAt
	if attemptAt.Before(now) {
		attemptAt = now
	}
	if !dispatchDeadline.IsZero() && attemptAt.After(dispatchDeadline) {
		e.activityUnderDelivered++
		e.releaseMetaCreateCandidate(intent)
		err := errors.Join(
			e.recordUnderDelivery(FailureCodeOfferedDispatchFreshDeadline, 1),
			e.settleLifecycleInitialActivity(intent),
			e.releaseUnstartedSendLease(intent),
		)
		e.recordDriverSDKAdmissionMiss(diagnostic, rawAttemptAt, attemptAt, dispatchDeadline)
		return engineAdmissionStart{err: err}
	}
	logical := intent.Logical
	inflight := e.inflight[logical.ClientMsgNo]
	if attempt == 0 {
		if inflight != nil {
			return engineAdmissionStart{err: errors.Join(errEngineConfig, e.releaseUnstartedSendLease(intent))}
		}
		if len(e.inflight) >= e.inflightCapacity {
			return engineAdmissionStart{err: errors.Join(
				e.recordRuntimeFailure(RuntimeFailureInflightSaturated, uint64(e.inflightCapacity)),
				e.releaseUnstartedSendLease(intent))}
		}
		if err := e.verifier.RegisterSend(logical, attemptAt, sendLatencyClassForIntent(intent)); err != nil {
			return engineAdmissionStart{err: errors.Join(err, e.releaseUnstartedSendLease(intent))}
		}
		inflight = &engineInflight{intent: intent, senderLeaseUID: logical.Sender}
		e.inflight[logical.ClientMsgNo] = inflight
		if len(e.inflight) > e.inflightPeak {
			e.inflightPeak = len(e.inflight)
		}
	} else if inflight == nil {
		return engineAdmissionStart{}
	}
	inflight.retryScheduled = false
	attemptPlan, err := e.retry.Attempt(logical, attempt)
	if err != nil {
		return engineAdmissionStart{err: e.abortHarness(inflight, err)}
	}
	if intent.Packet == nil || e.nextClientSeq >= math.MaxUint32 {
		return engineAdmissionStart{err: e.abortHarness(inflight, errEngineConfig)}
	}
	e.nextClientSeq++
	clientSeq := e.nextClientSeq
	budget := e.attemptTimeoutFor(intent)
	if attempt == 0 && e.firstAttemptTimeout != 0 {
		budget = e.firstAttemptTimeout
	}
	deadline := attemptAt.Add(budget)
	registration := AttemptLinkRegistration{}
	if attempt == 0 && e.verifier.attemptLinkEnabled() {
		registration.ConnectFingerprint = e.sessions.sendConnectionFingerprint(logical.Sender)
	}
	completion, err := e.verifier.admitEngineAttemptWithDeadline(logical, attemptPlan, clientSeq, deadline, registration)
	if err != nil {
		return engineAdmissionStart{err: e.abortHarness(inflight, err)}
	}
	if completion != nil {
		return engineAdmissionStart{err: e.settleVerifiedSendCompletion(inflight, completion)}
	}
	if !inflight.registerClientSeq(clientSeq, attemptAt) {
		return engineAdmissionStart{err: e.abortHarness(inflight, errEngineConfig)}
	}
	inflight.attempt = attempt
	inflight.currentClientSeq = clientSeq
	if attempt > 0 {
		e.retryAttempts++
	}
	packet := *intent.Packet
	packet.ClientSeq = clientSeq
	return engineAdmissionStart{packet: &packet, inflight: inflight, attemptAt: attemptAt, deadline: deadline}
}

// finishSDKAttempt rejoins the owner. An ACK may already have settled the exact
// inflight object, so a delayed SDK return must not recreate a timeout or retry.
func (e *Engine) finishSDKAttempt(ctx context.Context, intent TrafficIntent, attempt uint8, started engineAdmissionStart, sendErr error) error {
	logical := intent.Logical
	inflight := started.inflight
	if e.inflight[logical.ClientMsgNo] != inflight {
		return nil
	}
	if err := sendErr; err != nil {
		if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			return e.cancelAttempt(inflight)
		}
		resolve := e.verifier.ResolveAttemptErrorAt
		cause := retryExhaustedTransportError
		if errors.Is(err, wkclient.ErrSendQueueFull) {
			resolve = e.verifier.ResolveAttemptLocalAdmissionErrorAt
			cause = retryExhaustedLocalAdmission
		}
		return errors.Join(resolve(logical.ClientMsgNo, started.packet.ClientSeq, e.clock.Now()), e.scheduleRetry(inflight, started.attemptAt, cause))
	}
	// The session drain may resolve a nonterminal transport error before this
	// call returns. Its retry already owns the next transition; do not recreate
	// the resolved attempt's timeout or consume another work credit.
	if inflight.retryScheduled {
		return nil
	}
	if started.deadline.Before(started.attemptAt) {
		return e.abortHarness(inflight, errEngineConfig)
	}
	timeout := &engineWork{due: started.deadline, kind: engineWorkTimeout, intent: intent, attempt: attempt, clientSeq: started.packet.ClientSeq}
	if err := e.addWork(timeout); err != nil {
		return e.abortHarness(inflight, err)
	}
	inflight.timeout = timeout
	return nil
}

func sendLatencyClassForIntent(intent TrafficIntent) SendLatencyClass {
	if intent.Domain == LogicalDomainRevisit {
		return SendLatencyLifecycleReheat
	}
	// The metadata-create candidate is unique, but every logical SEND routed
	// before a successful SENDACK proves the person channel warm shares the
	// same cold first-create path. Charging those followers to the hot
	// histogram makes the hot verdict depend on directory creation latency.
	if intent.MetaCreateCandidate || intent.ColdAttempt {
		return SendLatencyColdFirstCreate
	}
	return SendLatencyHot
}

// attemptTimeoutFor selects the bounded wait for each attempt from the
// intent's already-proven hot or cold lifecycle classification.
func (e *Engine) attemptTimeoutFor(intent TrafficIntent) time.Duration {
	if intent.ColdAttempt || intent.MetaCreateCandidate || intent.Domain == LogicalDomainRevisit {
		return e.coldAttemptTimeout
	}
	return e.attemptTimeout
}

func (e *Engine) cancelAttempt(inflight *engineInflight) error {
	if inflight == nil {
		return nil
	}
	logical := inflight.intent.Logical
	e.cancelAttemptTimeout(inflight)
	e.retries.cancel(logical.ClientMsgNo)
	e.releaseMetaCreateCandidate(inflight.intent)
	if err := e.verifier.abortSendHarness(logical); err != nil {
		return err
	}
	e.releaseCorrelationLease(inflight.intent)
	return e.removeInflight(inflight)
}

func (e *Engine) scheduleRetry(inflight *engineInflight, now time.Time, cause retryExhaustedCause) error {
	if inflight.retryScheduled {
		return nil
	}
	e.cancelAttemptTimeout(inflight)
	retry, err := e.retries.scheduleWithRetained(inflight.intent, inflight.attempt, now, e.admissionQueued-e.admissionInitialQueued)
	if err == nil {
		_ = retry
		inflight.retryScheduled = true
		return nil
	}
	if errors.Is(err, ErrRetryLimitReached) {
		if cause == retryExhaustedLocalAdmission {
			return e.abortHarness(inflight, e.recordRuntimeFailure(RuntimeFailureTransportAdmissionSaturated, 1))
		}
		logical := inflight.intent.Logical
		completion, terminalErr := e.verifier.completeEngineTerminalOrAcknowledged(logical, TerminalSendRetryExhausted, cause)
		if completion != nil {
			return e.settleVerifiedSendCompletion(inflight, completion)
		}
		e.releaseMetaCreateCandidate(inflight.intent)
		_ = e.verifier.ReleaseSendAt(logical, e.clock.Now())
		e.releaseCorrelationLease(inflight.intent)
		removeErr := e.removeInflight(inflight)
		e.finalFailures++
		return errors.Join(terminalErr, removeErr)
	}
	if runtimeErr := new(RuntimeError); errors.As(err, &runtimeErr) {
		e.recordRuntimeFailure(RuntimeFailureRetryQueueSaturated, uint64(e.retryCapacity))
		return e.abortHarness(inflight, err)
	}
	return e.abortHarness(inflight, err)
}

// settleVerifiedSendCompletion runs only owner bookkeeping for an ACK already
// verified on its transport clock. No verifier evidence is replayed, and the
// queued callback later observes that this exact inflight owner was released.
func (e *Engine) settleVerifiedSendCompletion(inflight *engineInflight, completion *verifiedSendCompletion) error {
	if inflight == nil || completion == nil || !inflight.hasClientSeq(completion.clientSeq) || completion.messageID <= 0 || completion.messageSeq == 0 {
		return e.abortHarness(inflight, errEngineConfig)
	}
	return e.observeSendack(&frame.SendackPacket{
		ClientSeq: completion.clientSeq, ClientMsgNo: inflight.intent.Logical.ClientMsgNo,
		MessageID: completion.messageID, MessageSeq: completion.messageSeq, ReasonCode: frame.ReasonSuccess,
	}, nil)
}

func (e *Engine) observeSendack(ack *frame.SendackPacket, verificationErr error) error {
	if ack == nil {
		return verificationErr
	}
	inflight := e.inflight[ack.ClientMsgNo]
	if inflight == nil {
		return verificationErr
	}
	if !inflight.hasClientSeq(ack.ClientSeq) {
		return verificationErr
	}
	var rejected *SendackRejectedError
	if errors.As(verificationErr, &rejected) {
		if ack.ClientSeq != inflight.currentClientSeq {
			return nil
		}
		if !retriableSendackReason(rejected.ReasonCode()) {
			logical := inflight.intent.Logical
			e.cancelAttemptTimeout(inflight)
			e.retries.cancel(ack.ClientMsgNo)
			completion, terminalErr := e.verifier.completeEngineTerminalOrAcknowledged(logical, TerminalSendNonRetriable, 0)
			if completion != nil {
				return e.settleVerifiedSendCompletion(inflight, completion)
			}
			e.releaseMetaCreateCandidate(inflight.intent)
			_ = e.verifier.ReleaseSendAt(logical, e.clock.Now())
			e.releaseCorrelationLease(inflight.intent)
			removeErr := e.removeInflight(inflight)
			e.finalFailures++
			return errors.Join(terminalErr, removeErr)
		}
		return e.scheduleRetry(inflight, e.clock.Now(), retryExhaustedRetriableSendack)
	}
	logical := inflight.intent.Logical
	if ack.ReasonCode == frame.ReasonSuccess && ack.MessageID > 0 && ack.MessageSeq > 0 {
		activityStartedAt, ok := inflight.startedAtForClientSeq(ack.ClientSeq)
		if !ok {
			return errors.Join(verificationErr, e.abortHarness(inflight, errEngineConfig))
		}
		var lifecycleErr error
		lifecycleErr = errors.Join(lifecycleErr, e.completeGroupMetaCreate(inflight.intent))
		if inflight.intent.MetaCreateCandidate {
			hashSlot := lifecycleHashSlotForKey(inflight.intent.ChannelID, formalHashSlots)
			if inflight.intent.Kind != TrafficPerson || inflight.intent.ChannelID == "" ||
				e.metaCreatePersonByHashSlot[hashSlot] == math.MaxUint64 {
				e.releaseMetaCreateCandidate(inflight.intent)
				e.harnessInvalid++
				lifecycleErr = errEngineConfig
			} else {
				e.metaCreatePersonByHashSlot[hashSlot]++
				e.markPersonChannelWarmed(inflight.intent.ChannelID, true)
			}
		} else if inflight.intent.Kind == TrafficPerson && inflight.intent.ColdAttempt {
			e.markPersonChannelWarmed(inflight.intent.ChannelID, false)
		}
		if lifecycle := e.lifecycleByChannel[inflight.intent.ChannelID]; lifecycle != nil &&
			(inflight.intent.lifecycleTimerToken == 0 || inflight.intent.lifecycleTimerToken == lifecycle.lifecycleTimerToken) {
			wasConfirmed := lifecycle.coldConfirmed
			lifecycle.coldConfirmed = false
			if wasConfirmed {
				e.removeLifecycleApprovalReplay(lifecycle)
				lifecycle.lifecycleLeaseInvalidated = true
				lifecycleErr = e.recordRuntimeFailure(RuntimeFailureLifecycleLeaseInvalidated, lifecycle.activityVersion)
			}
			if lifecycle.activityVersion == math.MaxUint64 {
				lifecycle.lifecycleFenceExhausted = true
				e.removeLifecycleCandidate(lifecycle)
				lifecycleErr = errors.Join(lifecycleErr, e.recordRuntimeFailure(RuntimeFailureLifecycleFenceExhausted, lifecycle.activityVersion))
			} else {
				lifecycle.activityVersion++
				if ack.MessageSeq > lifecycle.initialSequence {
					lifecycle.initialSequence = ack.MessageSeq
				}
				lifecycle.lastActivityAt = activityStartedAt
				lifecycle.observedLoaded = true
			}
			lifecycleErr = errors.Join(lifecycleErr, e.settleLifecycleInitialActivity(inflight.intent))
			e.offerLifecycleCandidate(lifecycle)
		}
		e.cancelAttemptTimeout(inflight)
		e.retries.cancel(ack.ClientMsgNo)
		removeErr := e.removeInflight(inflight)
		return errors.Join(verificationErr, lifecycleErr, e.verifier.ReleaseSendAt(logical, e.clock.Now()), removeErr)
	}
	if ack.ClientSeq != inflight.currentClientSeq {
		return verificationErr
	}
	e.cancelAttemptTimeout(inflight)
	e.retries.cancel(ack.ClientMsgNo)
	completion, terminalErr := e.verifier.completeEngineTerminalOrAcknowledged(logical, TerminalSendNonRetriable, 0)
	if completion != nil {
		return errors.Join(verificationErr, e.settleVerifiedSendCompletion(inflight, completion))
	}
	e.releaseMetaCreateCandidate(inflight.intent)
	releaseErr := e.verifier.ReleaseSendAt(logical, e.clock.Now())
	e.releaseCorrelationLease(inflight.intent)
	removeErr := e.removeInflight(inflight)
	e.finalFailures++
	return errors.Join(verificationErr, terminalErr, releaseErr, removeErr)
}

// completeGroupMetaCreate closes the expected runtime-metadata create only
// after the first successful SENDACK for one fixed-catalog group. Synthetic
// direct-test group IDs are outside the production catalog and are ignored.
func (e *Engine) completeGroupMetaCreate(intent TrafficIntent) error {
	if intent.Kind != TrafficGroup || intent.ChannelID == "" {
		return nil
	}
	groupIndex, ok := e.generator.catalog.IndexFromGroupID(intent.ChannelID)
	if !ok {
		return nil
	}
	owner, err := e.generator.catalog.GroupOwner(groupIndex)
	if err != nil || owner != e.workerID || intent.Logical.WorkerID != uint32(e.workerID) || groupIndex >= maxGroupCatalogCount {
		e.harnessInvalid++
		return errEngineConfig
	}
	if e.metaCreateGroupSeen[groupIndex] {
		return nil
	}
	hashSlot := lifecycleHashSlotForKey(intent.ChannelID, formalHashSlots)
	if e.metaCreateGroupByHashSlot[hashSlot] == math.MaxUint64 {
		e.harnessInvalid++
		return errEngineConfig
	}
	e.metaCreateGroupSeen[groupIndex] = true
	e.metaCreateGroupByHashSlot[hashSlot]++
	return nil
}

func retriableSendackReason(reason frame.ReasonCode) bool {
	switch reason {
	case frame.ReasonUnknown, frame.ReasonUserNotOnNode, frame.ReasonForwardSendPacketError,
		frame.ReasonSystemError, frame.ReasonNodeMatchError, frame.ReasonNodeNotMatch,
		frame.ReasonRateLimit, frame.ReasonSystemBusy:
		return true
	default:
		return false
	}
}

func (e *Engine) abortHarness(inflight *engineInflight, cause error) error {
	if inflight != nil {
		logical := inflight.intent.Logical
		e.cancelAttemptTimeout(inflight)
		e.retries.cancel(logical.ClientMsgNo)
		e.releaseMetaCreateCandidate(inflight.intent)
		_ = e.verifier.abortSendHarness(logical)
		e.releaseCorrelationLease(inflight.intent)
		cause = errors.Join(cause, e.removeInflight(inflight))
	}
	return cause
}

func (e *Engine) releaseUnstartedSendLease(intent TrafficIntent) error {
	var err error
	if !e.sessions.releaseSendLease(intent.Logical.Sender) {
		err = errEngineConfig
	}
	if intent.correlationRecipient != "" && !e.sessions.releaseCorrelationLease(intent.Logical.ClientMsgNo) {
		err = errors.Join(err, errEngineConfig)
	}
	return err
}

func (e *Engine) releaseCorrelationLease(intent TrafficIntent) {
	if intent.correlationRecipient != "" {
		e.sessions.releaseCorrelationLease(intent.Logical.ClientMsgNo)
	}
}

func (e *Engine) removeInflight(inflight *engineInflight) error {
	if inflight == nil || inflight.senderLeaseUID == "" || e.inflight[inflight.intent.Logical.ClientMsgNo] != inflight {
		return errEngineConfig
	}
	delete(e.inflight, inflight.intent.Logical.ClientMsgNo)
	if !e.sessions.releaseSendLease(inflight.senderLeaseUID) {
		return errEngineConfig
	}
	return nil
}

func (e *Engine) releaseMetaCreateCandidate(intent TrafficIntent) {
	if intent.Kind != TrafficPerson || !intent.MetaCreateCandidate || intent.ChannelID == "" {
		return
	}
	delete(e.warmingChannels, intent.ChannelID)
}

// markPersonChannelWarmed retains the active acknowledgement or an already
// counted pending create. A pending follower cannot release another SEND's
// candidate while that SEND is queued, inflight, or retrying.
func (e *Engine) markPersonChannelWarmed(channelID string, countedFirstCreate bool) {
	if position, active := e.activePosition[channelID]; active {
		e.activeChannels[position].warmed = true
	} else if position, pending := e.pendingPosition[channelID]; pending {
		if !countedFirstCreate {
			return
		}
		e.pendingChannels[position].active.warmed = true
	}
	delete(e.warmingChannels, channelID)
}

func (e *Engine) cancelAttemptTimeout(inflight *engineInflight) {
	if inflight == nil || inflight.timeout == nil {
		return
	}
	if inflight.timeout.index >= 0 {
		heap.Remove(&e.work, inflight.timeout.index)
	}
	inflight.timeout = nil
}

func (e *Engine) activateRelationship(edge RelationshipEdge, relationshipOrdinal uint64) (bool, error) {
	if !e.sessions.CanActivate(edge) {
		return false, nil
	}
	schedule, err := e.schedule.Channel(relationshipOrdinal, edge.OwnerIndex, edge.PeerIndex)
	if err != nil {
		return false, err
	}
	if schedule.Class == LifecycleRotating || schedule.Class == LifecycleLong {
		if _, active := e.activePosition[edge.PersonChannelID]; active {
			return false, nil
		}
		if _, pending := e.pendingPosition[edge.PersonChannelID]; pending {
			return false, nil
		}
	}
	needed := schedule.InitialBurst.MessageCount
	if schedule.Class != LifecycleOneShot {
		needed++
	}
	if needed > e.workCapacity-e.futureCount() {
		return false, e.recordRuntimeFailure(RuntimeFailureEngineQueueSaturated, uint64(e.workCapacity))
	}
	var lifecycleDue time.Time
	var lifecycleTimerToken uint64
	var active engineActiveChannel
	switch schedule.Class {
	case LifecycleRevisit:
		lifecycleDue = e.now.Add(schedule.RevisitAfter)
		var tokenErr error
		lifecycleTimerToken, tokenErr = e.allocateLifecycleTimerToken()
		if tokenErr != nil {
			return false, tokenErr
		}
	case LifecycleRotating, LifecycleLong:
		lifecycleDue = e.now.Add(schedule.ActiveFor)
		direction, directionErr := e.traffic.DirectionFor(relationshipOrdinal)
		if directionErr != nil {
			return false, directionErr
		}
		active = engineActiveChannel{edge: edge, direction: direction}
	}
	if err := e.scheduleRelationshipMessages(
		edge, relationshipOrdinal, 0, schedule.InitialBurst.MessageCount, e.now, schedule.InitialBurst.Window, lifecycleTimerToken,
	); err != nil {
		return false, err
	}
	if !lifecycleDue.IsZero() {
		work := &engineWork{
			due: lifecycleDue, kind: engineWorkLifecycle, edge: edge, schedule: schedule,
			relationshipOrdinal: relationshipOrdinal, lifecycleTimerToken: lifecycleTimerToken,
		}
		if schedule.Class == LifecycleRevisit {
			work.initialActivityPending = schedule.InitialBurst.MessageCount
			deadline, deadlineErr := e.newEligibilityDeadline(lifecycleDue)
			if deadlineErr != nil {
				return false, deadlineErr
			}
			work.eligibilityDeadline = deadline
		}
		if err := e.addWork(work); err != nil {
			return false, err
		}
		if schedule.RequiresColdRuntimeEvidence {
			e.installLifecycleTimer(work)
		}
		e.activeLifecycleTimers++
		if schedule.Class == LifecycleRotating || schedule.Class == LifecycleLong {
			if len(e.activeChannels) < e.generator.hotSet.PersonChannels {
				e.addActiveChannel(active)
			} else if !e.addPendingChannel(active, work) {
				return true, e.recordRuntimeFailure(RuntimeFailureEngineQueueSaturated, uint64(e.workCapacity))
			}
		}
	}
	return true, nil
}

// allocateLifecycleTimerToken returns the next nonzero generation-local timer
// identity. Exhaustion is a bounded harness failure rather than token reuse.
func (e *Engine) allocateLifecycleTimerToken() (uint64, error) {
	if e.nextLifecycleTimerToken == math.MaxUint64 {
		return 0, e.recordRuntimeFailure(RuntimeFailureLifecycleFenceExhausted, e.nextLifecycleTimerToken)
	}
	e.nextLifecycleTimerToken++
	return e.nextLifecycleTimerToken, nil
}

func (e *Engine) scheduleRelationshipMessages(edge RelationshipEdge, relationshipOrdinal, logicalOffset uint64, count int, start time.Time, window time.Duration, lifecycleTimerToken uint64) error {
	return e.scheduleRelationshipMessagesFrom(edge, relationshipOrdinal, logicalOffset, count, start, window, "", lifecycleTimerToken)
}

func (e *Engine) scheduleRelationshipMessagesFrom(edge RelationshipEdge, relationshipOrdinal, logicalOffset uint64, count int, start time.Time, window time.Duration, requiredSender string, lifecycleTimerToken uint64) error {
	direction, err := e.traffic.DirectionFor(relationshipOrdinal)
	if err != nil {
		return err
	}
	for messageIndex := 0; messageIndex < count; messageIndex++ {
		var offset time.Duration
		if count > 1 {
			offset = time.Duration((uint64(window) * uint64(messageIndex)) / uint64(count-1))
		}
		sender := requiredSender
		if sender == "" {
			sender, err = SenderFor(direction, uint64(messageIndex), edge.OwnerUID, edge.PeerUID)
			if err != nil {
				return err
			}
		} else if sender != edge.OwnerUID && sender != edge.PeerUID {
			return errEngineConfig
		}
		target := edge.OwnerUID
		if sender == edge.OwnerUID {
			target = edge.PeerUID
		}
		messageOffset := logicalOffset + uint64(messageIndex)
		if messageOffset >= 16 || relationshipOrdinal > (math.MaxUint64-relationshipLogicalBase-messageOffset)/16 {
			return errEngineConfig
		}
		domain := LogicalDomainLifecycle
		if logicalOffset >= 8 {
			domain = LogicalDomainRevisit
		}
		if lifecycleTimerToken != 0 && domain != LogicalDomainLifecycle {
			return errEngineConfig
		}
		intent := TrafficIntent{
			Logical: LogicalSend{Sender: sender, Target: target}, Kind: TrafficPerson,
			Direction: direction, ChannelID: edge.PersonChannelID, Domain: domain,
			MetaCreateCandidate: logicalOffset == 0 && messageIndex == 0,
			lifecycleTimerToken: lifecycleTimerToken,
		}
		bootstrapDelay := time.Duration(0)
		if e.scheduler.bootstrapping {
			if e.bootstrapActivityOrigin.IsZero() {
				e.bootstrapActivityOrigin = start
			}
			if start.Before(e.bootstrapActivityOrigin) {
				return errEngineConfig
			}
			bootstrapDelay = start.Sub(e.bootstrapActivityOrigin) + offset
			if bootstrapDelay < 0 {
				return errEngineConfig
			}
		}
		if err := e.addActivity(&engineWork{
			due: start.Add(offset), kind: engineWorkSend, intent: intent,
			bootstrapActivity: e.scheduler.bootstrapping, bootstrapDelay: bootstrapDelay,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) retargetPersonGrant(grant, activity TrafficIntent) (TrafficIntent, error) {
	logicalOrdinal := grant.Logical.LogicalSend
	domain := activity.Domain
	if domain == 0 {
		domain = LogicalDomainPrimary
	}
	if domain != LogicalDomainPrimary {
		var err error
		logicalOrdinal, err = scopedLogicalOrdinal(e.generation, domain, grant.Logical.LogicalSend&maxLogicalOrdinal)
		if err != nil {
			return TrafficIntent{}, err
		}
	}
	logical, err := e.traffic.NewLogicalSend(
		uint64(grant.Logical.WorkerID), logicalOrdinal, TrafficPerson,
		activity.Logical.Sender, activity.Logical.Target,
	)
	if err != nil {
		return TrafficIntent{}, err
	}
	payload, err := e.traffic.BuildPayload(logical, grant.PayloadBytes)
	if err != nil {
		return TrafficIntent{}, err
	}
	activity.Logical = logical
	activity.Packet = packetForTrafficIntent(logical, payload)
	activity.PayloadBytes = grant.PayloadBytes
	activity.Domain = domain
	return activity, nil
}

func (e *Engine) grantShouldCorrelate(grant TrafficIntent, domain LogicalDomain) (bool, error) {
	logicalOrdinal := grant.Logical.LogicalSend
	if domain != LogicalDomainPrimary {
		var err error
		logicalOrdinal, err = scopedLogicalOrdinal(e.generation, domain, grant.Logical.LogicalSend&maxLogicalOrdinal)
		if err != nil {
			return false, err
		}
	}
	return e.verifier.ShouldCorrelate(LogicalSend{LogicalSend: logicalOrdinal, WorkerID: grant.Logical.WorkerID})
}

type grantRouteAdmission func(TrafficIntent) bool

const maxGrantRouteAdmissionRetries = 16

func (e *Engine) routePersonGrant(grant TrafficIntent, now time.Time) (TrafficIntent, error) {
	return e.routePersonGrantWithAdmission(grant, now, nil)
}

func (e *Engine) routePersonGrantWithAdmission(grant TrafficIntent, now time.Time, admit grantRouteAdmission) (TrafficIntent, error) {
	for scans := 0; scans < maxActivityRouteScans && len(e.activity) > 0 && !e.activity[0].due.After(now); scans++ {
		activity := heap.Pop(&e.activity).(*engineWork)
		activity.offered = true
		if !activity.eligibilityDeadline.After(now) {
			if err := e.expireActivity(activity, now); err != nil {
				return TrafficIntent{}, err
			}
			continue
		}
		if activity.senderLoginBound && !e.sessions.sendEligibleLoginAt(
			activity.intent.Logical.Sender, activity.senderLoginOrdinal, now,
		) {
			e.activityPlannedCanceled++
			if err := e.settleLifecycleInitialActivity(activity.intent); err != nil {
				return TrafficIntent{}, err
			}
			continue
		}
		_, warming := e.warmingChannels[activity.intent.ChannelID]
		position, active := e.activePosition[activity.intent.ChannelID]
		warmed := active && e.activeChannels[position].warmed
		activity.intent.ColdAttempt = !warmed
		if activity.intent.MetaCreateCandidate && (warming || warmed) {
			activity.intent.MetaCreateCandidate = false
		}
		if !e.sessions.sendEligibleAt(activity.intent.Logical.Sender, now) {
			if err := e.deferActivity(activity, now); err != nil {
				return TrafficIntent{}, err
			}
			continue
		}
		if !e.grantSenderAvailable(activity.intent.Logical.Sender) {
			if err := e.deferActivity(activity, now); err != nil {
				return TrafficIntent{}, err
			}
			continue
		}
		correlate, err := e.grantShouldCorrelate(grant, activity.intent.Domain)
		if err != nil {
			return TrafficIntent{}, err
		}
		if correlate && !e.sessions.IsOnline(activity.intent.Logical.Target) {
			if err := e.deferActivity(activity, now); err != nil {
				return TrafficIntent{}, err
			}
			continue
		}
		routed, err := e.retargetPersonGrant(grant, activity.intent)
		if err != nil {
			return TrafficIntent{}, err
		}
		if correlate {
			routed.correlationRecipient = routed.Logical.Target
		}
		if admit != nil && !admit(routed) {
			if err := e.deferActivity(activity, now); err != nil {
				return TrafficIntent{}, err
			}
			continue
		}
		e.reserveGrantSender(routed.Logical.Sender)
		return routed, nil
	}
	correlate, err := e.grantShouldCorrelate(grant, LogicalDomainPrimary)
	if err != nil {
		return TrafficIntent{}, err
	}
	if routed, ok, routeErr := e.routeActivePersonGrant(grant, now, correlate, true, admit); routeErr != nil {
		return TrafficIntent{}, routeErr
	} else if ok {
		return routed, nil
	}
	// Small or deliberately sparse scenarios may expose fewer eligible senders
	// than the fixed grant. Preserve offered load only after exhausting every
	// distinct active sender; the formal 10,000-user gate proves this fallback is
	// not reached by the production workload.
	if e.grantRoutingActive {
		if routed, ok, routeErr := e.routeActivePersonGrant(grant, now, correlate, false, admit); routeErr != nil {
			return TrafficIntent{}, routeErr
		} else if ok {
			return routed, nil
		}
	}
	return TrafficIntent{}, e.recordUnderDelivery(FailureCodeOfferedPersonRouteUnavailable, uint64(len(e.activeChannels)))
}

func (e *Engine) routeActivePersonGrant(grant TrafficIntent, now time.Time, correlate, requireUnreserved bool, admit grantRouteAdmission) (TrafficIntent, bool, error) {
	for scan := 0; scan < len(e.activeChannels); scan++ {
		position := int((e.activeCursor + uint64(scan)) % uint64(len(e.activeChannels)))
		active := e.activeChannels[position]
		channelID := active.edge.PersonChannelID
		_, warming := e.warmingChannels[channelID]
		warmed := active.warmed
		sender, err := SenderFor(active.direction, grant.Logical.LogicalSend, active.edge.OwnerUID, active.edge.PeerUID)
		if err != nil {
			return TrafficIntent{}, false, err
		}
		// Alternating person traffic may use either channel endpoint. Prefer the
		// deterministic sender, but consume the other eligible endpoint before
		// reusing a sender already reserved by this coordinator grant. This keeps
		// one-second grants from manufacturing same-session head-of-line bursts.
		if requireUnreserved && !e.grantSenderAvailable(sender) && active.direction == DirectionAlternating {
			alternate := active.edge.OwnerUID
			if sender == alternate {
				alternate = active.edge.PeerUID
			}
			if e.sessions.sendEligibleAt(alternate, now) && e.grantSenderAvailable(alternate) {
				sender = alternate
			}
		}
		if !e.sessions.sendEligibleAt(sender, now) {
			continue
		}
		if requireUnreserved && !e.grantSenderAvailable(sender) {
			continue
		}
		target := active.edge.OwnerUID
		if sender == active.edge.OwnerUID {
			target = active.edge.PeerUID
		}
		if correlate && !e.sessions.IsOnline(target) {
			continue
		}
		template := TrafficIntent{
			Logical: LogicalSend{Sender: sender, Target: target}, Kind: TrafficPerson,
			Direction: active.direction, ChannelID: channelID, Domain: LogicalDomainPrimary,
			ColdAttempt: !warmed,
		}
		if !warmed && !warming {
			template.MetaCreateCandidate = true
		}
		routed, err := e.retargetPersonGrant(grant, template)
		if err != nil {
			return TrafficIntent{}, false, err
		}
		if correlate {
			routed.correlationRecipient = routed.Logical.Target
		}
		if admit != nil && !admit(routed) {
			continue
		}
		e.activeCursor = uint64(position + 1)
		e.reserveGrantSender(routed.Logical.Sender)
		return routed, true, nil
	}
	return TrafficIntent{}, false, nil
}

func (e *Engine) beginGrantRouting() {
	clear(e.grantSenders)
	e.grantRoutingActive = true
}

func (e *Engine) endGrantRouting() {
	e.firstGrantPersonSenders = nil
	clear(e.grantSenders)
	e.grantRoutingActive = false
}

func (e *Engine) grantSenderAvailable(uid string) bool {
	if !e.grantRoutingActive {
		return true
	}
	_, reserved := e.grantSenders[uid]
	return !reserved
}

func (e *Engine) reserveGrantSender(uid string) {
	if e.grantRoutingActive && uid != "" {
		e.grantSenders[uid] = struct{}{}
	}
}

func (e *Engine) deferActivity(activity *engineWork, now time.Time) error {
	if activity == nil || activity.eligibilityDeadline.IsZero() {
		return errEngineConfig
	}
	if !activity.eligibilityDeadline.After(now) {
		return e.expireActivity(activity, now)
	}
	deferred := now.Add(activityRouteDeferral)
	if !deferred.After(now) {
		return errEngineConfig
	}
	if !deferred.Before(activity.eligibilityDeadline) {
		return e.expireActivity(activity, now)
	}
	activity.due = deferred
	return e.addActivity(activity)
}

func (e *Engine) expireActivity(activity *engineWork, now time.Time) error {
	if activity == nil || activity.intent.Logical.Sender == "" {
		return errEngineConfig
	}
	// Work that never crossed admission cannot outlive the session generation
	// that planned it. Churn cancellation is neutral; a still-eligible sender
	// that could not be admitted for the full window remains harness-invalid.
	if activity.senderLoginBound && !e.sessions.sendEligibleLoginAt(
		activity.intent.Logical.Sender, activity.senderLoginOrdinal, now,
	) {
		e.activityPlannedCanceled++
		return e.settleLifecycleInitialActivity(activity.intent)
	}
	if !e.sessions.sendEligibleAt(activity.intent.Logical.Sender, now) {
		e.activityPlannedCanceled++
		return e.settleLifecycleInitialActivity(activity.intent)
	}
	e.activityUnderDelivered++
	return errors.Join(e.settleLifecycleInitialActivity(activity.intent), e.recordUnderDelivery(FailureCodeOfferedActivityEligibility, 1))
}

func (e *Engine) addActiveChannel(channel engineActiveChannel) {
	if _, exists := e.activePosition[channel.edge.PersonChannelID]; exists {
		return
	}
	e.activePosition[channel.edge.PersonChannelID] = len(e.activeChannels)
	e.activeChannels = append(e.activeChannels, channel)
}

func (e *Engine) removeActiveChannel(channelID string) bool {
	position, ok := e.activePosition[channelID]
	if !ok {
		return false
	}
	last := len(e.activeChannels) - 1
	if position != last {
		moved := e.activeChannels[last]
		e.activeChannels[position] = moved
		e.activePosition[moved.edge.PersonChannelID] = position
	}
	e.activeChannels[last] = engineActiveChannel{}
	e.activeChannels = e.activeChannels[:last]
	delete(e.activePosition, channelID)
	delete(e.warmingChannels, channelID)
	if len(e.activeChannels) == 0 {
		e.activeCursor = 0
	} else {
		e.activeCursor %= uint64(len(e.activeChannels))
	}
	return true
}

func (e *Engine) addPendingChannel(active engineActiveChannel, lifecycle *engineWork) bool {
	channelID := active.edge.PersonChannelID
	if channelID == "" || lifecycle == nil || len(e.pendingChannels) >= e.workCapacity {
		return false
	}
	if _, exists := e.pendingPosition[channelID]; exists {
		return false
	}
	e.pendingPosition[channelID] = len(e.pendingChannels)
	e.pendingChannels = append(e.pendingChannels, enginePendingChannel{active: active, lifecycle: lifecycle})
	return true
}

func (e *Engine) removePendingChannel(channelID string) bool {
	position, ok := e.pendingPosition[channelID]
	if !ok {
		return false
	}
	last := len(e.pendingChannels) - 1
	if position != last {
		moved := e.pendingChannels[last]
		e.pendingChannels[position] = moved
		e.pendingPosition[moved.active.edge.PersonChannelID] = position
	}
	e.pendingChannels[last] = enginePendingChannel{}
	e.pendingChannels = e.pendingChannels[:last]
	delete(e.pendingPosition, channelID)
	return true
}

func (e *Engine) promotePendingChannels(now time.Time) {
	for len(e.activeChannels) < e.generator.hotSet.PersonChannels && len(e.pendingChannels) > 0 {
		pending := e.pendingChannels[len(e.pendingChannels)-1]
		e.removePendingChannel(pending.active.edge.PersonChannelID)
		if pending.lifecycle == nil || !pending.lifecycle.due.After(now) {
			continue
		}
		e.addActiveChannel(pending.active)
	}
}

func (e *Engine) routeGroupGrant(grant TrafficIntent, now time.Time) (TrafficIntent, error) {
	return e.routeGroupGrantWithAdmission(grant, now, nil)
}

func (e *Engine) routeGroupGrantWithAdmission(grant TrafficIntent, now time.Time, admit grantRouteAdmission) (TrafficIntent, error) {
	routed, available, err := e.tryRouteGroupGrantWithAdmission(grant, now, admit)
	if err != nil {
		return TrafficIntent{}, err
	}
	if !available {
		return TrafficIntent{}, e.recordGroupUnderDelivery(grant, FailureCodeOfferedGroupRouteUnavailable)
	}
	return routed, nil
}

func (e *Engine) tryRouteGroupGrantWithAdmission(grant TrafficIntent, now time.Time, admit grantRouteAdmission) (TrafficIntent, bool, error) {
	for attempt := 0; attempt < maxGrantRouteAdmissionRetries; attempt++ {
		routed, err := e.routeGroupGrantCandidate(grant, now)
		if errors.Is(err, errGroupRouteUnavailable) {
			return TrafficIntent{}, false, nil
		}
		if err != nil {
			return TrafficIntent{}, false, err
		}
		if admit == nil || admit(routed) {
			e.reserveGrantSender(routed.Logical.Sender)
			return routed, true, nil
		}
	}
	return TrafficIntent{}, false, nil
}

func (e *Engine) routeGroupGrantCandidate(grant TrafficIntent, now time.Time) (TrafficIntent, error) {
	groupIndex, ok := e.generator.catalog.IndexFromGroupID(grant.ChannelID)
	if !ok {
		return TrafficIntent{}, errEngineConfig
	}
	group, err := e.generator.catalog.Group(groupIndex)
	if err != nil {
		return TrafficIntent{}, err
	}
	groupOwner, err := e.generator.catalog.GroupOwner(groupIndex)
	if err != nil || groupOwner != e.workerID || grant.Logical.WorkerID != uint32(e.workerID) {
		return TrafficIntent{}, errEngineConfig
	}
	correlate, err := e.verifier.ShouldCorrelate(grant.Logical)
	if err != nil {
		return TrafficIntent{}, err
	}
	var sender SessionLogin
	preferOutsidePerson := len(e.firstGrantPersonSenders) != 0
	for {
		excluded := func(uid string) bool {
			_, neededByPerson := e.firstGrantPersonSenders[uid]
			return !e.grantSenderAvailable(uid) || (preferOutsidePerson && neededByPerson)
		}
		sender, ok = e.sessions.onlineGroupMemberExcluding(group, grant.Logical.LogicalSend, correlate, now, excluded)
		if !ok && group.Category != GroupVeryLarge {
			var routedIndex uint64
			sender, routedIndex, ok = e.sessions.onlineGroupMemberInCategoryExcluding(
				group.Category, grant.Logical.LogicalSend, correlate, e.workerID, now, excluded,
			)
			if ok {
				group, err = e.generator.catalog.Group(routedIndex)
				if err != nil {
					return TrafficIntent{}, err
				}
			}
		}
		if ok || !preferOutsidePerson {
			break
		}
		preferOutsidePerson = false
	}
	if !ok && e.grantRoutingActive {
		sender, ok = e.sessions.onlineGroupMemberExcluding(group, grant.Logical.LogicalSend, correlate, now, nil)
		if !ok && group.Category != GroupVeryLarge {
			var routedIndex uint64
			sender, routedIndex, ok = e.sessions.onlineGroupMemberInCategoryExcluding(
				group.Category, grant.Logical.LogicalSend, correlate, e.workerID, now, nil,
			)
			if ok {
				group, err = e.generator.catalog.Group(routedIndex)
				if err != nil {
					return TrafficIntent{}, err
				}
			}
		}
	}
	if !ok {
		return TrafficIntent{}, errGroupRouteUnavailable
	}
	logical, err := e.traffic.NewLogicalSend(
		uint64(grant.Logical.WorkerID), grant.Logical.LogicalSend, TrafficGroup, sender.UID, group.ID,
	)
	if err != nil {
		return TrafficIntent{}, err
	}
	payload, err := e.traffic.BuildPayload(logical, grant.PayloadBytes)
	if err != nil {
		return TrafficIntent{}, err
	}
	grant.Logical = logical
	grant.Packet = packetForTrafficIntent(logical, payload)
	grant.ChannelID = group.ID
	if correlate {
		recipient, recipientOK := e.sessions.onlineGroupCorrelationRecipient(group, sender.UID, grant.Logical.LogicalSend, now)
		if !recipientOK {
			return TrafficIntent{}, errGroupRouteUnavailable
		}
		grant.correlationRecipient = recipient
	}
	return grant, nil
}

func (e *Engine) admitDueCanary(now time.Time, admit grantRouteAdmission) error {
	canary, due, err := e.generator.NextCanary(now)
	if err != nil || !due {
		return err
	}
	routed, available, err := e.tryRouteGroupGrantWithAdmission(canary, now, admit)
	if err != nil {
		return err
	}
	if !available {
		if e.canaryUnavailableSince.IsZero() {
			e.canaryUnavailableSince = now
			return nil
		}
		if now.Before(e.canaryUnavailableSince) {
			return errEngineConfig
		}
		if now.Sub(e.canaryUnavailableSince) < e.activityEligibilityWindow {
			return nil
		}
		return e.recordGroupUnderDelivery(canary, FailureCodeOfferedCanaryEligibility)
	}
	if err := e.addLeasedSendWorkAt(routed, 0, now); err != nil {
		return err
	}
	e.canaryUnavailableSince = time.Time{}
	return e.generator.commitCanary()
}

func (e *Engine) recordGroupUnderDelivery(intent TrafficIntent, code FailureCode) error {
	groupIndex, ok := e.generator.catalog.IndexFromGroupID(intent.ChannelID)
	if !ok {
		return errEngineConfig
	}
	group, err := e.generator.catalog.Group(groupIndex)
	if err != nil {
		return errEngineConfig
	}
	return e.recordUnderDelivery(code, uint64(group.MemberCount))
}

// cleanupInflight runs after Stop joined all session drains and drained owner
// callbacks, so strict session-closed completion cannot race a new ACK here.
func (e *Engine) cleanupInflight() {
	for _, inflight := range e.inflight {
		logical := inflight.intent.Logical
		e.releaseMetaCreateCandidate(inflight.intent)
		terminalErr := e.verifier.CompleteTerminal(logical, TerminalSendSessionClosed)
		// The strict verifier returns this exact product error after recording
		// the terminal result. Other errors prove no successful state change.
		recorded, ok := terminalErr.(*VerificationError)
		if ok && recorded.Classification() == SyncClassificationProductFailure && recorded.Code() == FailureCodeTerminalSend {
			_ = e.verifier.ReleaseSendAt(logical, e.clock.Now())
		} else {
			_ = e.verifier.abortSendHarness(logical)
		}
		e.releaseCorrelationLease(inflight.intent)
		_ = e.removeInflight(inflight)
	}
}

// cleanupQueuedSendLeases releases admission leases for initial SEND work
// that was accepted by this generation but never became inflight before stop.
func (e *Engine) cleanupQueuedSendLeases() {
	deferredGroupRoutes := uint64(0)
	for _, work := range e.work {
		if work == nil {
			continue
		}
		switch work.kind {
		case engineWorkSend:
			if work.attempt == 0 {
				_ = e.sessions.releaseSendLease(work.intent.Logical.Sender)
				e.releaseCorrelationLease(work.intent)
			}
		case engineWorkGroupRoute:
			deferredGroupRoutes++
		}
	}
	e.deferredGroupRoutes = 0
	if deferredGroupRoutes > 0 {
		e.activityUnderDelivered += deferredGroupRoutes
		_ = e.recordUnderDelivery(FailureCodeOfferedCleanupDeferredGroup, deferredGroupRoutes)
	}
}

func (e *Engine) cleanupPendingActivities() {
	if len(e.activity) == 0 {
		return
	}
	if e.plannedShutdown {
		e.activityPlannedCanceled += uint64(len(e.activity))
		return
	}
	var underDelivered, futureCanceled uint64
	for _, activity := range e.activity {
		if activity.offered || !activity.due.After(e.now) {
			underDelivered++
			continue
		}
		futureCanceled++
	}
	e.activityFutureCanceled += futureCanceled
	if underDelivered > 0 {
		e.activityUnderDelivered += underDelivered
		_ = e.recordUnderDelivery(FailureCodeOfferedCleanupPendingActivity, underDelivered)
	}
}

// recordUnderDelivery identifies the source branch without changing aggregate
// harness classification or the branch's original count/member-count units.
func (e *Engine) recordUnderDelivery(code FailureCode, value uint64) error {
	e.harnessInvalid++
	_ = e.evidence.Record(EvidenceEvent{Class: FailureClassHarness, Stage: EvidenceStageCapacity, Code: code, Value: value})
	return &RuntimeError{code: RuntimeFailureUnderDelivery}
}

func (e *Engine) recordRuntimeFailure(code RuntimeFailureCode, value uint64) error {
	e.harnessInvalid++
	failureCode := FailureCodeEngineQueueSaturated
	switch code {
	case RuntimeFailureEngineCPUSaturated:
		failureCode = FailureCodeEngineCPUSaturated
	case RuntimeFailureInflightSaturated:
		failureCode = FailureCodeEngineInflightSaturated
	case RuntimeFailureRetryQueueSaturated:
		failureCode = FailureCodeEngineRetrySaturated
	case RuntimeFailureUnderDelivery:
		failureCode = FailureCodeOfferedLoadUnderDelivery
	case RuntimeFailureSchedulerCPUSaturated:
		failureCode = FailureCodeSessionSchedulerCPUSaturated
	case RuntimeFailureLifecycleFenceExhausted:
		failureCode = FailureCodeLifecycleFenceExhausted
	case RuntimeFailureLifecycleLeaseInvalidated:
		failureCode = FailureCodeLifecycleLeaseInvalidated
	case RuntimeFailureLifecycleReplaySaturated:
		failureCode = FailureCodeLifecycleReplaySaturated
	case RuntimeFailureTransportAdmissionSaturated:
		failureCode = FailureCodeTransportAdmissionSaturated
	}
	_ = e.evidence.Record(EvidenceEvent{Class: FailureClassHarness, Stage: EvidenceStageCapacity, Code: failureCode, Value: value})
	return &RuntimeError{code: code}
}

func (e *Engine) recordRuntimeFailureSync(code RuntimeFailureCode, value uint64) error {
	response := make(chan error, 1)
	if err := e.enqueue(engineCommand{run: func() { response <- e.recordRuntimeFailure(code, value) }}); err != nil {
		return err
	}
	return <-response
}

func (e *Engine) buildSnapshot(running bool) EngineSnapshot {
	snapshot, _ := e.buildSnapshotContext(context.Background(), running)
	return snapshot
}

func (e *Engine) buildSnapshotContext(ctx context.Context, running bool) (EngineSnapshot, error) {
	sessions, err := e.sessions.SnapshotContext(ctx)
	if err != nil {
		return EngineSnapshot{}, err
	}
	return e.snapshotFromSessions(sessions, running), nil
}

// snapshotFromSessions reads only owner state and an already captured pool view.
func (e *Engine) snapshotFromSessions(sessions SessionPoolSnapshot, running bool) EngineSnapshot {
	retries := RetrySchedulerSnapshot{}
	if e.retries != nil {
		retries = e.retries.Snapshot()
	}
	snapshot := EngineSnapshot{
		Running: running, Generation: e.generation, WorkerID: e.workerID, WorkerCount: e.workers,
		OnlineTarget: e.onlineTarget, ActiveLoops: int(e.activeLoops.Load()), ActiveSteps: int(e.activeSteps.Load()),
		Online: sessions.Online, LoginStarting: sessions.Starting, Closing: sessions.Closing, TrafficReady: sessions.TrafficReady,
		FactoryFailed: sessions.FactoryFailed, FactoryCanceled: sessions.FactoryCanceled,
		ConnectStarted: sessions.ConnectStarted, ConnectCompleted: sessions.ConnectCompleted,
		ConnectFailed: sessions.ConnectFailed, ConnectCanceled: sessions.ConnectCanceled,
		SyncStarted: sessions.SyncStarted, SyncCompleted: sessions.SyncCompleted,
		SyncFailed: sessions.SyncFailed, SyncCanceled: sessions.SyncCanceled,
		GatewayConnectLatency: sessions.GatewayConnectLatency, ConversationSyncLatency: sessions.ConversationSyncLatency,
		ConversationSyncThresholds: sessions.ConversationSyncThresholds,
		SendPendingToWriteLatency:  sessions.SendPendingToWriteLatency,
		SendWriteToAckLatency:      sessions.SendWriteToAckLatency,
		MetaCreatePersonByHashSlot: e.metaCreatePersonByHashSlot,
		MetaCreateGroupByHashSlot:  e.metaCreateGroupByHashSlot,
		QueueCurrent:               e.queuedSends + e.deferredGroupRoutes + e.admissionInitialQueued, FutureCurrent: e.futureCount(),
		ActivityCurrent: len(e.activity), DeferredGroupRoutes: e.deferredGroupRoutes,
		ActivityUnderDelivered:  e.activityUnderDelivered,
		ActivityFutureCanceled:  e.activityFutureCanceled,
		ActivityPlannedCanceled: e.activityPlannedCanceled,
		QueuePeak:               e.workPeak, QueueCapacity: e.workCapacity,
		RetryQueueDepth: retries.Depth + e.admissionQueued - e.admissionInitialQueued,
		RetryQueuePeak:  retries.Peak, RetryQueueCapacity: e.retryCapacity,
		InflightCurrent: len(e.inflight), InflightPeak: e.inflightPeak, InflightCapacity: e.inflightCapacity,
		AdmissionPending:    e.admissionOutstanding,
		TransportQueueDepth: sessions.QueueDepth, TransportQueueCapacity: sessions.QueueCapacity,
		TransportInflight: sessions.TransportInflight, TransportAdmissionRejected: sessions.TransportAdmissionRejected,
		RelationshipLookback:  MaxForwardRelationships,
		ActiveLifecycleTimers: e.activeLifecycleTimers, ColdEvidencePending: len(e.lifecycleByChannel),
		LifecycleApprovalRejections: e.lifecycleApprovalRejections,
		ActiveHotChannels:           len(e.activeChannels), PendingHotChannels: len(e.pendingChannels),
		LoginPlannedNew: e.schedulerMetrics.plannedNew.Load(), LoginPlannedReturning: e.schedulerMetrics.plannedReturning.Load(),
		LoginAdmittedNew: e.schedulerMetrics.admittedNew.Load(), LoginAdmittedReturning: e.schedulerMetrics.admittedReturning.Load(),
		LoginCompletedNew: e.schedulerMetrics.completedNew.Load(), LoginCompletedReturning: e.schedulerMetrics.completedReturning.Load(),
		LoginSkipped: e.schedulerMetrics.skipped.Load(), LoginReplacements: e.schedulerMetrics.replacements.Load(),
		SessionsExpired: e.schedulerMetrics.expired.Load(), SessionCloseReasons: sessions.CloseReasons,
		RetryAttempts: e.retryAttempts,
		FinalFailures: e.finalFailures, HarnessInvalid: e.harnessInvalid + e.commandSaturation.Load(),
		CommandSaturation: e.commandSaturation.Load(), Classification: e.evidence.Snapshot().Classification,
		CompletionQueueDepth: len(e.completions), CompletionQueueCapacity: cap(e.completions),
	}
	if len(e.work) > 0 {
		snapshot.NextFutureAt = e.work[0].due
	}
	if len(e.activity) > 0 && (snapshot.NextFutureAt.IsZero() || e.activity[0].due.Before(snapshot.NextFutureAt)) {
		snapshot.NextFutureAt = e.activity[0].due
	}
	if e.retries != nil && len(e.retries.entries) > 0 {
		snapshot.NextRetryAt = e.retries.entries[0].Due
	}
	return snapshot
}

func (e *Engine) emptySnapshot(running bool) EngineSnapshot {
	return EngineSnapshot{
		Running: running, Generation: e.generation, WorkerID: e.workerID, WorkerCount: e.workers,
		OnlineTarget: e.onlineTarget, ActiveLoops: int(e.activeLoops.Load()), ActiveSteps: int(e.activeSteps.Load()),
		QueueCapacity: e.workCapacity, RetryQueueCapacity: e.retryCapacity,
		InflightCapacity: e.inflightCapacity, CompletionQueueCapacity: e.commandCapacity,
		RelationshipLookback:  MaxForwardRelationships,
		Classification:        e.evidence.Snapshot().Classification,
		GatewayConnectLatency: newWorkerHistogramSnapshot(), ConversationSyncLatency: newWorkerHistogramSnapshot(),
		SendPendingToWriteLatency: newWorkerHistogramSnapshot(), SendWriteToAckLatency: newWorkerHistogramSnapshot(),
	}
}

// sessionAsyncSendErrorWithEvidence keeps the original single Engine clock
// observation; only the immutable connection scope is new.
func (e *Engine) sessionAsyncSendErrorWithEvidence(_ string, seq uint64, message string, scope [16]byte) {
	observedAt := e.clock.Now()
	e.verifier.ObserveAttemptErrorWithEvidenceAt(message, seq, observedAt, AttemptLinkResultEvidence{Kind: "transport_error", ConnectFingerprint: scope})
	e.enqueueSessionCompletion(engineCompletion{clientSeq: seq, clientMsgNo: message, observedAt: observedAt})
}
