package cluster

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	clusterpkg "github.com/WuKongIM/WuKongIM/pkg/cluster"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	slotproxy "github.com/WuKongIM/WuKongIM/pkg/slot/proxy"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

// ChannelMetadataNode exposes cluster Slot metadata operations used by the channel usecase.
type ChannelMetadataNode interface {
	GetChannelMetadata(context.Context, string, int64) (metadb.Channel, error)
	UpsertChannelMetadata(context.Context, metadb.Channel) error
	DeleteChannelMetadata(context.Context, string, int64) error
	AddChannelSubscribers(context.Context, string, int64, []string, uint64) error
	RemoveChannelSubscribers(context.Context, string, int64, []string, uint64) error
	ListChannelSubscribersPage(context.Context, string, int64, string, int) ([]string, string, bool, error)
}

type authoritativeChannelMetadataNode interface {
	GetChannelMetadataAuthoritative(context.Context, string, int64) (metadb.Channel, error)
	ListChannelSubscribersAuthoritative(context.Context, string, int64, string, int) ([]string, string, bool, error)
	ContainsChannelSubscriberAuthoritative(context.Context, string, int64, string) (bool, error)
	HasChannelSubscribersAuthoritative(context.Context, string, int64) (bool, error)
}

// AuthoritativePermissionBatchNode exposes Slot-grouped permission fact reads.
type AuthoritativePermissionBatchNode interface {
	ReadPermissionMetadataBatchAuthoritative(context.Context, []slotproxy.PermissionMetadataRead) []slotproxy.PermissionMetadataReadResult
}

type countedChannelSubscriberMutationNode interface {
	AddChannelSubscribersCounted(context.Context, string, int64, []string, uint64) (metadb.SubscriberMutationResult, error)
	RemoveChannelSubscribersCounted(context.Context, string, int64, []string, uint64) (metadb.SubscriberMutationResult, error)
}

type conditionalChannelMetadataNode interface {
	CreateChannelMetadataStrict(context.Context, metadb.Channel) error
	PatchChannelBusinessFlags(context.Context, string, int64, metadb.ChannelBusinessFlags) error
}

type restoreChannelSubscriberNode interface {
	ListRestoreChannelSubscribersPage(context.Context, string, int64, string, int) ([]string, string, bool, error)
}

// ChannelMembershipNode exposes UID-owned reverse membership projection operations.
type ChannelMembershipNode interface {
	UpsertUserChannelMemberships(context.Context, string, int64, []string, uint64, uint64, int64) error
	TombstoneUserChannelMemberships(context.Context, string, int64, []string, uint64, int64) error
}

type committedChannelTailNode interface {
	CommittedChannelTail(context.Context, string, int64) (uint64, error)
}

// PersonDirectoryNode exposes cluster mutations needed to establish canonical
// person-channel discovery before the first persistent ordinary append.
type PersonDirectoryNode interface {
	GetChannelMetadataAuthoritative(context.Context, string, int64) (metadb.Channel, error)
	CommittedChannelTail(context.Context, string, int64) (uint64, error)
	AdmitPersonDirectoryTasks(context.Context, []metadb.PersonDirectoryTask) []error
}

// ChannelMetadataStore adapts cluster Slot metadata to the entry-agnostic channel usecase.
type ChannelMetadataStore struct {
	node                ChannelMetadataNode
	membershipNode      ChannelMembershipNode
	appendMetadataCache *ChannelAppendMetadataCache
	personDirectories   *personDirectoryBatcher
}

// NewChannelMetadataStore creates a cluster-backed channel metadata store.
func NewChannelMetadataStore(node ChannelMetadataNode, appendMetadataCache *ChannelAppendMetadataCache, goroutines *goruntimeregistry.Registry) *ChannelMetadataStore {
	membershipNode, _ := node.(ChannelMembershipNode)
	store := &ChannelMetadataStore{node: node, membershipNode: membershipNode, appendMetadataCache: appendMetadataCache}
	if personNode, ok := node.(personDirectoryBatchNode); ok {
		store.personDirectories = newPersonDirectoryBatcher(personNode, goroutines)
	}
	return store
}

// Stop seals and joins the store's durable person-directory admission owner.
func (s *ChannelMetadataStore) Stop(ctx context.Context) error {
	if s == nil || s.personDirectories == nil {
		return nil
	}
	return s.personDirectories.Stop(ctx)
}

// GetChannel reads channel metadata from the authoritative Slot leader.
func (s *ChannelMetadataStore) GetChannel(ctx context.Context, channelID string, channelType int64) (metadb.Channel, error) {
	if s == nil || s.node == nil {
		return metadb.Channel{}, clusterpkg.ErrRouteNotReady
	}
	node, ok := s.node.(authoritativeChannelMetadataNode)
	if !ok {
		return metadb.Channel{}, clusterpkg.ErrRouteNotReady
	}
	return node.GetChannelMetadataAuthoritative(ctx, channelID, channelType)
}

// GetChannelForPermission reads channel metadata for send authorization.
func (s *ChannelMetadataStore) GetChannelForPermission(ctx context.Context, channelID string, channelType int64) (metadb.Channel, error) {
	channel, err := s.GetChannel(ctx, channelID, channelType)
	return channel, mapChannelPermissionReadError(err)
}

// GetChannelForMessagePull reads terminal channel state without the send
// permission cache so disband takes effect on the authoritative path.
func (s *ChannelMetadataStore) GetChannelForMessagePull(ctx context.Context, channelID string, channelType int64) (metadb.Channel, error) {
	return s.GetChannel(ctx, channelID, channelType)
}

// UpsertChannel persists channel metadata through Slot ownership.
func (s *ChannelMetadataStore) UpsertChannel(ctx context.Context, ch metadb.Channel) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	if err := s.node.UpsertChannelMetadata(ctx, ch); err != nil {
		return err
	}
	s.appendMetadataCache.storeChannel(ch)
	return nil
}

// CreateChannelStrict creates channel metadata exactly once at the Slot leader.
func (s *ChannelMetadataStore) CreateChannelStrict(ctx context.Context, ch metadb.Channel) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	node, ok := s.node.(conditionalChannelMetadataNode)
	if !ok {
		return metadb.ErrInvalidArgument
	}
	if err := node.CreateChannelMetadataStrict(ctx, ch); err != nil {
		return err
	}
	s.appendMetadataCache.storeChannel(ch)
	return nil
}

// PatchChannelBusinessFlags atomically patches only Manager-editable flags.
func (s *ChannelMetadataStore) PatchChannelBusinessFlags(ctx context.Context, channelID string, channelType int64, flags metadb.ChannelBusinessFlags) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	node, ok := s.node.(conditionalChannelMetadataNode)
	if !ok {
		return metadb.ErrInvalidArgument
	}
	if err := node.PatchChannelBusinessFlags(ctx, channelID, channelType, flags); err != nil {
		return err
	}
	s.appendMetadataCache.Delete(channelappend.ChannelID{ID: channelID, Type: uint8(channelType)})
	return nil
}

// DeleteChannel removes channel metadata through Slot ownership.
func (s *ChannelMetadataStore) DeleteChannel(ctx context.Context, channelID string, channelType int64) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	if err := s.node.DeleteChannelMetadata(ctx, channelID, channelType); err != nil {
		return err
	}
	s.appendMetadataCache.Delete(channelappend.ChannelID{ID: channelID, Type: uint8(channelType)})
	return nil
}

// AddChannelSubscribers appends channel subscribers through Slot ownership.
func (s *ChannelMetadataStore) AddChannelSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion ...uint64) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	return s.node.AddChannelSubscribers(ctx, channelID, channelType, append([]string(nil), uids...), firstSubscriberMutationVersion(subscriberMutationVersion))
}

// RemoveChannelSubscribers removes channel subscribers through Slot ownership.
func (s *ChannelMetadataStore) RemoveChannelSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion ...uint64) error {
	if s == nil || s.node == nil {
		return metadb.ErrNotFound
	}
	return s.node.RemoveChannelSubscribers(ctx, channelID, channelType, append([]string(nil), uids...), firstSubscriberMutationVersion(subscriberMutationVersion))
}

// AddChannelSubscribersCounted adds subscribers and returns the exact durable set changes.
func (s *ChannelMetadataStore) AddChannelSubscribersCounted(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion ...uint64) (metadb.SubscriberMutationResult, error) {
	if s == nil || s.node == nil {
		return metadb.SubscriberMutationResult{}, metadb.ErrNotFound
	}
	node, ok := s.node.(countedChannelSubscriberMutationNode)
	if !ok {
		return metadb.SubscriberMutationResult{}, metadb.ErrInvalidArgument
	}
	return node.AddChannelSubscribersCounted(ctx, channelID, channelType, append([]string(nil), uids...), firstSubscriberMutationVersion(subscriberMutationVersion))
}

// RemoveChannelSubscribersCounted removes subscribers and returns the exact durable set changes.
func (s *ChannelMetadataStore) RemoveChannelSubscribersCounted(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion ...uint64) (metadb.SubscriberMutationResult, error) {
	if s == nil || s.node == nil {
		return metadb.SubscriberMutationResult{}, metadb.ErrNotFound
	}
	node, ok := s.node.(countedChannelSubscriberMutationNode)
	if !ok {
		return metadb.SubscriberMutationResult{}, metadb.ErrInvalidArgument
	}
	return node.RemoveChannelSubscribersCounted(ctx, channelID, channelType, append([]string(nil), uids...), firstSubscriberMutationVersion(subscriberMutationVersion))
}

// ListChannelSubscribers reads one channel subscriber page from the authoritative Slot leader.
func (s *ChannelMetadataStore) ListChannelSubscribers(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) ([]string, string, bool, error) {
	if s == nil || s.node == nil {
		return nil, "", false, clusterpkg.ErrRouteNotReady
	}
	node, ok := s.node.(authoritativeChannelMetadataNode)
	if !ok {
		return nil, "", false, clusterpkg.ErrRouteNotReady
	}
	return node.ListChannelSubscribersAuthoritative(ctx, channelID, channelType, afterUID, limit)
}

// ListChannelSubscribersForRestore reads the restored local Slot metadata
// while Controller maintenance still rejects ordinary metadata requests.
func (s *ChannelMetadataStore) ListChannelSubscribersForRestore(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) ([]string, string, bool, error) {
	if s == nil || s.node == nil {
		return nil, "", true, nil
	}
	node, ok := s.node.(restoreChannelSubscriberNode)
	if !ok {
		return s.node.ListChannelSubscribersPage(
			ctx, channelID, channelType, afterUID, limit,
		)
	}
	return node.ListRestoreChannelSubscribersPage(
		ctx, channelID, channelType, afterUID, limit,
	)
}

// ContainsChannelSubscriber performs a subscriber point lookup for send authorization.
func (s *ChannelMetadataStore) ContainsChannelSubscriber(ctx context.Context, channelID string, channelType int64, uid string) (bool, error) {
	if uid == "" {
		return false, nil
	}
	if s == nil || s.node == nil {
		return false, mapChannelPermissionReadError(clusterpkg.ErrRouteNotReady)
	}
	node, ok := s.node.(authoritativeChannelMetadataNode)
	if !ok {
		return false, mapChannelPermissionReadError(clusterpkg.ErrRouteNotReady)
	}
	contains, err := node.ContainsChannelSubscriberAuthoritative(
		ctx, channelID, channelType, uid,
	)
	return contains, mapChannelPermissionReadError(err)
}

// HasChannelSubscribers reports whether the channel has at least one subscriber row.
func (s *ChannelMetadataStore) HasChannelSubscribers(ctx context.Context, channelID string, channelType int64) (bool, error) {
	if s == nil || s.node == nil {
		return false, mapChannelPermissionReadError(clusterpkg.ErrRouteNotReady)
	}
	node, ok := s.node.(authoritativeChannelMetadataNode)
	if !ok {
		return false, mapChannelPermissionReadError(clusterpkg.ErrRouteNotReady)
	}
	hasSubscribers, err := node.HasChannelSubscribersAuthoritative(
		ctx, channelID, channelType,
	)
	return hasSubscribers, mapChannelPermissionReadError(err)
}

const maxPooledPermBatchScratchCap = 64

type permissionBatchScratch struct {
	proxyReads   []slotproxy.PermissionMetadataRead
	proxyResults []slotproxy.PermissionMetadataReadResult
}

var permissionBatchScratchPool = sync.Pool{
	New: func() any {
		return &permissionBatchScratch{
			proxyReads:   make([]slotproxy.PermissionMetadataRead, 0, 8),
			proxyResults: make([]slotproxy.PermissionMetadataReadResult, 0, 8),
		}
	},
}

func borrowPermissionBatchScratch() *permissionBatchScratch {
	return permissionBatchScratchPool.Get().(*permissionBatchScratch)
}

func releasePermissionBatchScratch(s *permissionBatchScratch) {
	if s == nil {
		return
	}
	clear(s.proxyReads)
	if cap(s.proxyReads) <= maxPooledPermBatchScratchCap {
		s.proxyReads = s.proxyReads[:0]
	} else {
		s.proxyReads = make([]slotproxy.PermissionMetadataRead, 0, 8)
	}
	clear(s.proxyResults)
	if cap(s.proxyResults) <= maxPooledPermBatchScratchCap {
		s.proxyResults = s.proxyResults[:0]
	} else {
		s.proxyResults = make([]slotproxy.PermissionMetadataReadResult, 0, 8)
	}
	permissionBatchScratchPool.Put(s)
}

type sendPermissionBatchIntoNode interface {
	ReadSendPermissionMetadataBatchInto(context.Context, []slotproxy.PermissionMetadataRead, []slotproxy.PermissionMetadataReadResult) []slotproxy.PermissionMetadataReadResult
}

type sendPermissionBatchNode interface {
	ReadSendPermissionMetadataBatch(context.Context, []slotproxy.PermissionMetadataRead) []slotproxy.PermissionMetadataReadResult
}

// ReadPermissionsBatch adapts one usecase-owned raw permission fact batch to
// Slot-grouped authoritative metadata reads without moving policy into infra.
func (s *ChannelMetadataStore) ReadPermissionsBatch(ctx context.Context, reads []messageusecase.PermissionRead) []messageusecase.PermissionReadResult {
	return s.ReadPermissionsBatchInto(ctx, reads, nil)
}

// ReadPermissionsBatchInto is identical to ReadPermissionsBatch, reusing dst
// when it has sufficient capacity and pooling proxy request/result scratch.
func (s *ChannelMetadataStore) ReadPermissionsBatchInto(ctx context.Context, reads []messageusecase.PermissionRead, dst []messageusecase.PermissionReadResult) []messageusecase.PermissionReadResult {
	var results []messageusecase.PermissionReadResult
	if cap(dst) >= len(reads) {
		results = dst[:len(reads)]
		clear(results)
	} else {
		results = make([]messageusecase.PermissionReadResult, len(reads))
	}
	if len(reads) == 0 {
		return results
	}
	if s == nil || s.node == nil {
		return permissionBatchErrorResults(results, clusterpkg.ErrRouteNotReady)
	}
	node, ok := s.node.(AuthoritativePermissionBatchNode)
	if !ok {
		return permissionBatchErrorResults(results, clusterpkg.ErrRouteNotReady)
	}
	scratch := borrowPermissionBatchScratch()
	defer releasePermissionBatchScratch(scratch)
	proxyReads := scratch.proxyReads[:0]
	if cap(proxyReads) < len(reads) {
		proxyReads = make([]slotproxy.PermissionMetadataRead, 0, len(reads))
	}
	var resultIndexes []int
	for i, read := range reads {
		kind, ok := permissionReadKindToProxy(read.Kind)
		if !ok {
			results[i].Err = metadb.ErrInvalidArgument
			if resultIndexes == nil {
				resultIndexes = make([]int, len(proxyReads), len(reads)-1)
				for proxyIndex := range resultIndexes {
					resultIndexes[proxyIndex] = proxyIndex
				}
			}
			continue
		}
		proxyReads = append(proxyReads, slotproxy.PermissionMetadataRead{
			Kind: kind, ChannelID: read.ChannelID, ChannelType: read.ChannelType, UID: read.UID,
		})
		if resultIndexes != nil {
			resultIndexes = append(resultIndexes, i)
		}
	}
	scratch.proxyReads = proxyReads
	if len(proxyReads) == 0 {
		return results
	}
	var proxyResults []slotproxy.PermissionMetadataReadResult
	if freshInto, ok := s.node.(sendPermissionBatchIntoNode); ok {
		proxyResults = freshInto.ReadSendPermissionMetadataBatchInto(ctx, proxyReads, scratch.proxyResults[:0])
		scratch.proxyResults = proxyResults
	} else if fresh, ok := s.node.(sendPermissionBatchNode); ok {
		proxyResults = fresh.ReadSendPermissionMetadataBatch(ctx, proxyReads)
	} else {
		proxyResults = node.ReadPermissionMetadataBatchAuthoritative(ctx, proxyReads)
	}
	if len(proxyResults) != len(proxyReads) {
		err := mapChannelPermissionReadError(fmt.Errorf("permission metadata batch returned %d results for %d reads", len(proxyResults), len(proxyReads)))
		for proxyIndex := range proxyReads {
			resultIndex := proxyIndex
			if resultIndexes != nil {
				resultIndex = resultIndexes[proxyIndex]
			}
			results[resultIndex].Err = err
		}
		return results
	}
	for proxyIndex, result := range proxyResults {
		resultIndex := proxyIndex
		if resultIndexes != nil {
			resultIndex = resultIndexes[proxyIndex]
		}
		results[resultIndex] = messageusecase.PermissionReadResult{
			Channel:              result.Channel,
			PersonDirectoryFence: result.PersonDirectoryFence,
			UserPolicy:           result.UserPolicy,
			AgentMember:          result.AgentMember,
			Found:                result.Found,
			Value:                result.Value,
			Err:                  mapChannelPermissionReadError(result.Err),
		}
	}
	return results
}

func permissionReadKindToProxy(kind messageusecase.PermissionReadKind) (slotproxy.PermissionMetadataReadKind, bool) {
	switch kind {
	case messageusecase.PermissionReadUserSendPolicy:
		return slotproxy.PermissionMetadataReadUserSendPolicy, true
	case messageusecase.PermissionReadChannel:
		return slotproxy.PermissionMetadataReadChannel, true
	case messageusecase.PermissionReadSubscriberContains:
		return slotproxy.PermissionMetadataReadSubscriberContains, true
	case messageusecase.PermissionReadSubscriberHasAny:
		return slotproxy.PermissionMetadataReadSubscriberHasAny, true
	case messageusecase.PermissionReadAgentGroupMember:
		return slotproxy.PermissionMetadataReadAgentGroupMember, true
	default:
		return 0, false
	}
}

func permissionBatchErrorResults(results []messageusecase.PermissionReadResult, err error) []messageusecase.PermissionReadResult {
	mapped := mapChannelPermissionReadError(err)
	for i := range results {
		results[i].Err = mapped
	}
	return results
}

// UpsertChannelMemberships projects normal channel subscribers into UID-owned memberships.
func (s *ChannelMetadataStore) UpsertChannelMemberships(ctx context.Context, channelID string, channelType int64, uids []string, committedTail, sourceVersion uint64, updatedAt int64) error {
	if s == nil || s.membershipNode == nil {
		return metadb.ErrNotFound
	}
	return s.membershipNode.UpsertUserChannelMemberships(ctx, channelID, channelType, append([]string(nil), uids...), committedTail, sourceVersion, updatedAt)
}

// TombstoneChannelMemberships records UID-owned removals for normal subscribers.
func (s *ChannelMetadataStore) TombstoneChannelMemberships(ctx context.Context, channelID string, channelType int64, uids []string, sourceVersion uint64, updatedAt int64) error {
	if s == nil || s.membershipNode == nil {
		return metadb.ErrNotFound
	}
	return s.membershipNode.TombstoneUserChannelMemberships(ctx, channelID, channelType, append([]string(nil), uids...), sourceVersion, updatedAt)
}

// CommittedChannelTail captures the channel boundary used to initialize a
// logical membership add.
func (s *ChannelMetadataStore) CommittedChannelTail(ctx context.Context, channelID string, channelType int64) (uint64, error) {
	if s == nil || s.node == nil {
		return 0, metadb.ErrNotFound
	}
	node, ok := s.node.(committedChannelTailNode)
	if !ok {
		return 0, metadb.ErrInvalidArgument
	}
	return node.CommittedChannelTail(ctx, channelID, channelType)
}

// AdmitPersonChannelDirectory waits for both UID memberships and the source
// generation's durable Ready proof before ordinary persistent person append.
func (s *ChannelMetadataStore) AdmitPersonChannelDirectory(ctx context.Context, channelID string, channelType int64) error {
	results := s.AdmitPersonChannelDirectories([]messageusecase.PersonDirectoryAdmission{{
		Context: ctx, ChannelID: channelID, ChannelType: channelType,
	}})
	if len(results) != 1 {
		return metadb.ErrInvalidArgument
	}
	return results[0]
}

// AdmitPersonChannelDirectories admits one bounded wave without caller-owned
// goroutines. Authoritative channel reads and source-Slot proposal results both
// preserve exact input alignment.
func (s *ChannelMetadataStore) AdmitPersonChannelDirectories(admissions []messageusecase.PersonDirectoryAdmission) []error {
	results := make([]error, len(admissions))
	s.AdmitPersonChannelDirectoryWaves(admissions, func(wave []messageusecase.PersonDirectoryAdmissionOutcome) {
		for _, outcome := range wave {
			if outcome.Index >= 0 && outcome.Index < len(results) {
				results[outcome.Index] = outcome.Err
			}
		}
	})
	return results
}

var _ messageusecase.PersonDirectorySingleEnsurer = (*ChannelMetadataStore)(nil)

// AdmitSinglePersonChannelDirectory admits one person channel without batch
// slice, callback closure, context.WithTimeout (when hasFact is true), or
// reflect.Select allocations while preserving exact AdmitPersonChannelDirectoryWaves
// validation, ready-fence fast path, and cache semantics.
func (s *ChannelMetadataStore) AdmitSinglePersonChannelDirectory(
	ctx context.Context,
	channelID string,
	channelType int64,
	hasFact bool,
	fact messageusecase.PersonDirectoryChannelFact,
) (metadb.PersonDirectoryAppendFence, error) {
	if s == nil || s.node == nil || s.personDirectories == nil {
		return metadb.PersonDirectoryAppendFence{}, metadb.ErrInvalidArgument
	}
	node, ok := s.node.(PersonDirectoryNode)
	if !ok {
		return metadb.PersonDirectoryAppendFence{}, metadb.ErrInvalidArgument
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return metadb.PersonDirectoryAppendFence{}, err
	}
	if channelType != 1 {
		return metadb.PersonDirectoryAppendFence{}, metadb.ErrInvalidArgument
	}
	if _, _, err := runtimechannelid.DecodePersonChannel(channelID); err != nil {
		return metadb.PersonDirectoryAppendFence{}, err
	}

	var readResult messageusecase.PermissionReadResult
	if hasFact {
		if fact.Found && (fact.Channel.ChannelID != channelID || fact.Channel.ChannelType != channelType) {
			return metadb.PersonDirectoryAppendFence{}, metadb.ErrInvalidArgument
		}
		readResult = messageusecase.PermissionReadResult{
			Found:                fact.Found,
			Channel:              fact.Channel,
			PersonDirectoryFence: fact.PersonDirectoryFence,
		}
	} else {
		readResult = s.readSingleChannelForDirectory(channelID, channelType)
	}
	if readResult.Err != nil {
		return metadb.PersonDirectoryAppendFence{}, readResult.Err
	}
	if readResult.Found && readResult.Channel.DirectoryProjectionState == metadb.DirectoryProjectionReady && readResult.PersonDirectoryFence.Valid() {
		s.appendMetadataCache.storeChannel(readResult.Channel)
		return readResult.PersonDirectoryFence, nil
	}
	var tail uint64
	if readResult.Found && readResult.Channel.DirectoryProjectionState == metadb.DirectoryProjectionNone {
		var err error
		tail, err = node.CommittedChannelTail(ctx, channelID, channelType)
		if err != nil {
			return metadb.PersonDirectoryAppendFence{}, err
		}
	}
	var generation uint64
	if readResult.Found && (readResult.Channel.DirectoryProjectionState == metadb.DirectoryProjectionPending || readResult.Channel.DirectoryProjectionState == metadb.DirectoryProjectionReady) {
		generation = readResult.Channel.DirectoryProjectionGeneration
	}
	channel := readResult.Channel
	channel.ChannelID = channelID
	channel.ChannelType = channelType
	channel.DirectoryProjectionState = metadb.DirectoryProjectionPending
	fence, err := s.personDirectories.ensureOne(ctx, personDirectoryMutation{task: metadb.PersonDirectoryTask{
		ChannelID:     channelID,
		ChannelType:   channelType,
		CommittedTail: tail,
		CreatedAt:     time.Now().UnixNano(),
		Generation:    generation,
	}})
	if err == nil {
		s.appendMetadataCache.storeChannel(channel)
	}
	return fence, err
}

// readSingleChannelForDirectory runs out-of-line so hasFact == true callers do
// not hoist slice or timeout allocations onto the ready-fact fast path.
//
//go:noinline
func (s *ChannelMetadataStore) readSingleChannelForDirectory(channelID string, channelType int64) messageusecase.PermissionReadResult {
	batchCtx, cancel := context.WithTimeout(context.Background(), personDirectoryBatchTimeout)
	readResults := s.ReadPermissionsBatch(batchCtx, []messageusecase.PermissionRead{{
		Kind:        messageusecase.PermissionReadChannel,
		ChannelID:   channelID,
		ChannelType: channelType,
	}})
	cancel()
	if len(readResults) != 1 {
		return messageusecase.PermissionReadResult{Err: metadb.ErrInvalidArgument}
	}
	return readResults[0]
}

// AdmitPersonChannelDirectoryWaves emits each independently sealed durable
// batch as it finishes so a fast source Slot is not held behind a slow sibling.
func (s *ChannelMetadataStore) AdmitPersonChannelDirectoryWaves(admissions []messageusecase.PersonDirectoryAdmission, emit func([]messageusecase.PersonDirectoryAdmissionOutcome)) {
	if len(admissions) == 0 {
		return
	}
	if s == nil || s.node == nil || s.personDirectories == nil {
		wave := make([]messageusecase.PersonDirectoryAdmissionOutcome, len(admissions))
		for i := range wave {
			wave[i] = messageusecase.PersonDirectoryAdmissionOutcome{Index: i, Err: metadb.ErrInvalidArgument}
		}
		emitPersonDirectoryWave(emit, wave)
		return
	}
	node, ok := s.node.(PersonDirectoryNode)
	if !ok {
		wave := make([]messageusecase.PersonDirectoryAdmissionOutcome, len(admissions))
		for i := range wave {
			wave[i] = messageusecase.PersonDirectoryAdmissionOutcome{Index: i, Err: metadb.ErrInvalidArgument}
		}
		emitPersonDirectoryWave(emit, wave)
		return
	}

	results := make([]error, len(admissions))
	reads := make([]messageusecase.PermissionRead, 0, len(admissions))
	readIndexes := make([]int, 0, len(admissions))
	channelFacts := make([]messageusecase.PermissionReadResult, len(admissions))
	needsAdmission := make([]bool, len(admissions))
	for i, admission := range admissions {
		ctx := admission.Context
		if ctx == nil {
			ctx = context.Background()
		}
		admissions[i].Context = ctx
		if err := ctx.Err(); err != nil {
			results[i] = err
			continue
		}
		if admission.ChannelType != 1 {
			results[i] = metadb.ErrInvalidArgument
			continue
		}
		if _, _, err := runtimechannelid.DecodePersonChannel(admission.ChannelID); err != nil {
			results[i] = err
			continue
		}
		needsAdmission[i] = true
		if fact := admission.ChannelFact; fact != nil {
			if fact.Found && (fact.Channel.ChannelID != admission.ChannelID || fact.Channel.ChannelType != admission.ChannelType) {
				results[i] = metadb.ErrInvalidArgument
				needsAdmission[i] = false
				continue
			}
			channelFacts[i] = messageusecase.PermissionReadResult{Found: fact.Found, Channel: fact.Channel, PersonDirectoryFence: fact.PersonDirectoryFence}
			continue
		}
		reads = append(reads, messageusecase.PermissionRead{
			Kind: messageusecase.PermissionReadChannel, ChannelID: admission.ChannelID, ChannelType: admission.ChannelType,
		})
		readIndexes = append(readIndexes, i)
	}

	var readResults []messageusecase.PermissionReadResult
	if len(reads) > 0 {
		batchCtx, cancel := context.WithTimeout(context.Background(), personDirectoryBatchTimeout)
		readResults = s.ReadPermissionsBatch(batchCtx, reads)
		cancel()
		if len(readResults) != len(reads) {
			readResults = make([]messageusecase.PermissionReadResult, len(reads))
			for i := range readResults {
				readResults[i].Err = metadb.ErrInvalidArgument
			}
		}
	}
	pending := make([]personDirectoryBatchAdmission, 0, len(reads))
	pendingIndexes := make([]int, 0, len(reads))
	pendingChannels := make([]metadb.Channel, 0, len(reads))
	isPending := make([]bool, len(admissions))
	for readIndex, readResult := range readResults {
		channelFacts[readIndexes[readIndex]] = readResult
	}
	for index, admission := range admissions {
		if !needsAdmission[index] {
			continue
		}
		readResult := channelFacts[index]
		if readResult.Err != nil {
			results[index] = readResult.Err
			continue
		}
		if readResult.Found && readResult.Channel.DirectoryProjectionState == metadb.DirectoryProjectionReady && readResult.PersonDirectoryFence.Valid() {
			s.appendMetadataCache.storeChannel(readResult.Channel)
			continue
		}
		var tail uint64
		if readResult.Found && readResult.Channel.DirectoryProjectionState == metadb.DirectoryProjectionNone {
			var err error
			tail, err = node.CommittedChannelTail(admission.Context, admission.ChannelID, admission.ChannelType)
			if err != nil {
				results[index] = err
				continue
			}
		}
		var generation uint64
		if readResult.Found && (readResult.Channel.DirectoryProjectionState == metadb.DirectoryProjectionPending || readResult.Channel.DirectoryProjectionState == metadb.DirectoryProjectionReady) {
			generation = readResult.Channel.DirectoryProjectionGeneration
		}
		channel := readResult.Channel
		channel.ChannelID = admission.ChannelID
		channel.ChannelType = admission.ChannelType
		channel.DirectoryProjectionState = metadb.DirectoryProjectionPending
		pending = append(pending, personDirectoryBatchAdmission{
			ctx: admission.Context,
			mutation: personDirectoryMutation{task: metadb.PersonDirectoryTask{
				ChannelID: admission.ChannelID, ChannelType: admission.ChannelType, CommittedTail: tail, CreatedAt: time.Now().UnixNano(),
				Generation: generation,
			}},
		})
		pendingIndexes = append(pendingIndexes, index)
		pendingChannels = append(pendingChannels, channel)
		isPending[index] = true
	}
	immediate := make([]messageusecase.PersonDirectoryAdmissionOutcome, 0, len(admissions)-len(pending))
	for index := range admissions {
		if !isPending[index] {
			immediate = append(immediate, messageusecase.PersonDirectoryAdmissionOutcome{Index: index, Err: results[index], PersonDirectoryFence: channelFacts[index].PersonDirectoryFence})
		}
	}
	emitPersonDirectoryWave(emit, immediate)

	s.personDirectories.ensureBatchWaves(pending, func(batchWave []personDirectoryBatchOutcome) {
		wave := make([]messageusecase.PersonDirectoryAdmissionOutcome, 0, len(batchWave))
		for _, outcome := range batchWave {
			if outcome.index < 0 || outcome.index >= len(pendingIndexes) {
				continue
			}
			index := pendingIndexes[outcome.index]
			if outcome.err == nil {
				s.appendMetadataCache.storeChannel(pendingChannels[outcome.index])
			}
			wave = append(wave, messageusecase.PersonDirectoryAdmissionOutcome{Index: index, Err: outcome.err, PersonDirectoryFence: outcome.fence})
		}
		emitPersonDirectoryWave(emit, wave)
	})
}

func emitPersonDirectoryWave(emit func([]messageusecase.PersonDirectoryAdmissionOutcome), wave []messageusecase.PersonDirectoryAdmissionOutcome) {
	if emit != nil && len(wave) > 0 {
		emit(wave)
	}
}

func firstSubscriberMutationVersion(values []uint64) uint64 {
	if len(values) == 0 {
		return 1
	}
	return values[0]
}

func mapChannelPermissionReadError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, slotproxy.ErrPermissionBusy):
		// Keep the retryable route classification and mark it as admission pressure.
		mapped := fmt.Errorf("%w: %w: %w", channelappend.ErrRouteNotReady, channelappend.ErrBackpressured, err)
		if snapshot, ok := slotproxy.PermissionAdmissionRejectionFromError(err); ok {
			return messageusecase.WithPermissionAdmissionRejection(mapped, messageusecase.PermissionAdmissionRejection{
				Reasons: snapshot.Reasons, ActiveCohorts: snapshot.ActiveCohorts,
				OwnedCalls: snapshot.OwnedCalls, OwnedBytes: snapshot.OwnedBytes,
				RequestBytes: snapshot.RequestBytes,
			})
		}
		return mapped
	case errors.Is(err, clusterpkg.ErrRouteNotReady),
		errors.Is(err, slotproxy.ErrReadStaleRoute),
		errors.Is(err, slotproxy.ErrNoLeader),
		errors.Is(err, clusterpkg.ErrNoSlotLeader),
		errors.Is(err, clusterpkg.ErrNotStarted),
		errors.Is(err, clusterpkg.ErrStopping),
		errors.Is(err, transport.ErrDialFailed),
		errors.Is(err, transport.ErrNodeNotFound),
		errors.Is(err, transport.ErrStopped):
		return fmt.Errorf("%w: %w", channelappend.ErrRouteNotReady, err)
	default:
		return err
	}
}
