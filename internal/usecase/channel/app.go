package channel

import (
	"context"
	"errors"
	"github.com/WuKongIM/WuKongIM/internal/contracts/sendbanaudit"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// ErrStoreRequired indicates that the channel usecase has no storage backend.
var ErrStoreRequired = errors.New("internal/usecase/channel: store required")

const (
	channelTypeThread                    uint8 = 13
	defaultSubscriberPageLimit                 = 1000
	defaultLargeGroupSubscriberThreshold       = 500
)

func rejectThreadChannel(channelType uint8) error {
	if channelType == channelTypeThread {
		return metadb.ErrInvalidArgument
	}
	return nil
}

// Store persists channel metadata and member-like channel lists through the
// cluster-authoritative slot store.
type Store interface {
	GetChannel(ctx context.Context, channelID string, channelType int64) (metadb.Channel, error)
	UpsertChannel(ctx context.Context, ch metadb.Channel) error
	AddChannelSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion ...uint64) error
	RemoveChannelSubscribers(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion ...uint64) error
	ListChannelSubscribers(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) ([]string, string, bool, error)
}

type countedSubscriberStore interface {
	AddChannelSubscribersCounted(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion ...uint64) (metadb.SubscriberMutationResult, error)
	RemoveChannelSubscribersCounted(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion ...uint64) (metadb.SubscriberMutationResult, error)
}

type subscriberLookupStore interface {
	ContainsChannelSubscriber(ctx context.Context, channelID string, channelType int64, uid string) (bool, error)
	HasChannelSubscribers(ctx context.Context, channelID string, channelType int64) (bool, error)
}

type conditionalChannelStore interface {
	CreateChannelStrict(context.Context, metadb.Channel) error
	PatchChannelBusinessFlags(context.Context, string, int64, metadb.ChannelBusinessFlags) error
}

// MembershipIndex maintains the UID-owned reverse channel membership index.
type MembershipIndex interface {
	// UpsertChannelMemberships records that uids belong to a normal channel.
	UpsertChannelMemberships(ctx context.Context, channelID string, channelType int64, uids []string, committedTail, sourceVersion uint64, updatedAt int64) error
	// TombstoneChannelMemberships records normal channel removals for uids.
	TombstoneChannelMemberships(ctx context.Context, channelID string, channelType int64, uids []string, sourceVersion uint64, updatedAt int64) error
}

// CommittedTailReader captures one committed channel tail for a logical bulk add.
type CommittedTailReader interface {
	CommittedChannelTail(ctx context.Context, channelID string, channelType int64) (uint64, error)
}

// PersonDirectory prepares both UID Memberships and the canonical person
// Channel through the existing generation-fenced, create-if-absent workflow.
type PersonDirectory interface {
	AdmitPersonChannelDirectory(context.Context, string, int64) error
}

// MembershipActivation changes only the whitelist owner's activation priority.
type MembershipActivation interface {
	ActivateUserChannelMembership(context.Context, string, string, int64, int64, int64) error
}

// Options contains dependencies for the channel usecase.
type Options struct {
	// SendBanAudit receives explicit policy attempts with atomic old/new state.
	SendBanAudit sendbanaudit.Observer
	// CommandChannelSuffix reserves derived command identities from management.
	CommandChannelSuffix string
	Store                Store
	// AgentGroupStore optionally provides atomic AgentGroup (12) operations; falls back to Store when nil.
	AgentGroupStore AgentGroupStore
	// MembershipIndex receives ordinary subscriber membership projections.
	MembershipIndex MembershipIndex
	// PersonDirectory ensures both person Memberships after a personal allowlist add.
	PersonDirectory PersonDirectory
	// MembershipActivation refreshes the allowlist owner's priority after preparation.
	MembershipActivation MembershipActivation
	// CommittedTail supplies the join visibility boundary for ordinary membership writes.
	CommittedTail CommittedTailReader
	// SubscriberPageLimit bounds internal subscriber pages and mutation chunks.
	SubscriberPageLimit int
	// LargeGroupSubscriberThreshold marks ordinary channels large when subscriber count exceeds it.
	LargeGroupSubscriberThreshold int
	// SubscriberMutationObserver receives successful ordinary subscriber-list mutations.
	SubscriberMutationObserver SubscriberMutationObserver
	// Now supplies wall-clock time for deterministic membership projection tests.
	Now func() time.Time
}

// App coordinates legacy channel management actions without depending on an
// entry protocol.
type App struct {
	// sendBanAudit records management policy changes, never message payloads.
	sendBanAudit                  sendbanaudit.Observer
	commandChannels               channelid.CommandCodec
	store                         Store
	agentGroupStore               AgentGroupStore
	membershipIndex               MembershipIndex
	personDirectory               PersonDirectory
	membershipActivation          MembershipActivation
	committedTail                 CommittedTailReader
	subscriberMutationObserver    SubscriberMutationObserver
	subscriberPageLimit           int
	largeGroupSubscriberThreshold int
	now                           func() time.Time
}

// New creates a channel management usecase.
func New(opts Options) *App {
	limit := opts.SubscriberPageLimit
	if limit <= 0 {
		limit = defaultSubscriberPageLimit
	}
	largeGroupThreshold := opts.LargeGroupSubscriberThreshold
	if largeGroupThreshold <= 0 {
		largeGroupThreshold = defaultLargeGroupSubscriberThreshold
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &App{
		sendBanAudit:                  opts.SendBanAudit,
		commandChannels:               channelid.CommandCodec{Suffix: opts.CommandChannelSuffix},
		store:                         opts.Store,
		agentGroupStore:               opts.AgentGroupStore,
		membershipIndex:               opts.MembershipIndex,
		personDirectory:               opts.PersonDirectory,
		membershipActivation:          opts.MembershipActivation,
		committedTail:                 opts.CommittedTail,
		subscriberMutationObserver:    opts.SubscriberMutationObserver,
		subscriberPageLimit:           limit,
		largeGroupSubscriberThreshold: largeGroupThreshold,
		now:                           now,
	}
}

// Upsert updates channel metadata and optionally replaces subscribers.
func (a *App) Upsert(ctx context.Context, cmd UpsertCommand) error {
	if err := rejectThreadChannel(cmd.Info.ChannelType); err != nil {
		return err
	}
	if cmd.Info.ChannelType != ChannelTypeAgentGroup && (cmd.Info.AgentGroupPolicy != nil || len(cmd.MemberSpecs) > 0) {
		return metadb.ErrInvalidArgument
	}
	if err := a.requireStore(); err != nil {
		return err
	}
	if cmd.Info.ChannelType == ChannelTypeAgentGroup {
		return a.upsertAgentGroup(ctx, cmd)
	}
	if err := a.UpdateInfo(ctx, cmd.Info); err != nil {
		return err
	}
	mutationVersion, err := a.subscriberMutationVersionFor(ctx, cmd.Info.ChannelID, int64(cmd.Info.ChannelType))
	if err != nil {
		return err
	}
	if cmd.Reset {
		if err := a.removeAllOrdinarySubscribersFor(ctx, cmd.Info.ChannelID, int64(cmd.Info.ChannelType), mutationVersion); err != nil {
			return err
		}
	}
	if len(cmd.Subscribers) > 0 {
		if err := a.addOrdinarySubscribersChunked(ctx, cmd.Info.ChannelID, int64(cmd.Info.ChannelType), cmd.Subscribers, mutationVersion); err != nil {
			return err
		}
	}
	if cmd.Reset || len(cmd.Subscribers) > 0 {
		channel, err := a.refreshLargeGroupFlag(ctx, cmd.Info.ChannelID, int64(cmd.Info.ChannelType))
		if err != nil {
			return err
		}
		a.notifySubscriberMutation(ctx, channel, cmd.Reset, cmd.Subscribers, nil)
	}
	return nil
}

// UpdateInfo upserts the persisted channel flags supported by the slot store.
func (a *App) UpdateInfo(ctx context.Context, info Info) error {
	if err := rejectThreadChannel(info.ChannelType); err != nil {
		return err
	}
	if info.ChannelType != ChannelTypeAgentGroup && info.AgentGroupPolicy != nil {
		return metadb.ErrInvalidArgument
	}
	if err := a.requireStore(); err != nil {
		return err
	}
	if info.ChannelType == ChannelTypeAgentGroup {
		return a.updateAgentGroupInfo(ctx, info)
	}
	if store, ok := a.store.(channelInfoStore); ok {
		q := metadb.ChannelInfoMutation{ChannelID: info.ChannelID, ChannelType: int64(info.ChannelType), Ban: boolToInt64(info.Ban), Disband: boolToInt64(info.Disband), AllowStranger: boolToInt64(info.AllowStranger), Large: boolToInt64(info.Large)}
		if info.SendBanSet || info.SendBan {
			if err := a.validateSendBanKey(ChannelKey{ChannelID: info.ChannelID, ChannelType: info.ChannelType}); err != nil {
				return err
			}
			v := boolToInt64(info.SendBan)
			q.SendBan = &v
		}
		result, err := store.UpdateChannelInfo(ctx, q)
		if q.SendBan != nil {
			sendbanaudit.RecordMutation(ctx, a.sendBanAudit, metadb.SendBanMutation{ChannelID: q.ChannelID, ChannelType: q.ChannelType, SendBan: *q.SendBan}, result, err)
		}
		return channelInfoResult(result, err)
	}

	channel := metadb.Channel{
		ChannelID:     info.ChannelID,
		ChannelType:   int64(info.ChannelType),
		Ban:           boolToInt64(info.Ban),
		Disband:       boolToInt64(info.Disband),
		SendBan:       boolToInt64(info.SendBan),
		AllowStranger: boolToInt64(info.AllowStranger),
		Large:         boolToInt64(info.Large),
	}
	existing, err := a.store.GetChannel(ctx, info.ChannelID, int64(info.ChannelType))
	if err != nil && !errors.Is(err, metadb.ErrNotFound) {
		return err
	}
	if err == nil {
		if existing.Disband != 0 {
			channel.Disband = 1
		}
		channel.SubscriberMutationVersion = existing.SubscriberMutationVersion
		channel.SubscriberCount = existing.SubscriberCount
		channel.DirectoryProjectionState = existing.DirectoryProjectionState
	}
	return a.store.UpsertChannel(ctx, channel)
}

// GetMetadata returns one authoritative channel metadata row.
func (a *App) GetMetadata(ctx context.Context, key ChannelKey) (metadb.Channel, error) {
	if err := a.requireStore(); err != nil {
		return metadb.Channel{}, err
	}
	return a.store.GetChannel(ctx, key.ChannelID, int64(key.ChannelType))
}

// CreateMetadata creates a channel and fails when it already exists.
func (a *App) CreateMetadata(ctx context.Context, info Info) (err error) {
	defer func() {
		result := metadb.SendBanResult{}
		if err == nil {
			result = metadb.SendBanResult{Status: "ok", SendBan: boolToInt64(info.SendBan), Previous: &metadb.SendBanPolicy{}}
			if info.SendBan {
				result.Version = 1
			}
		}
		sendbanaudit.RecordMutation(ctx, a.sendBanAudit, metadb.SendBanMutation{ChannelID: info.ChannelID, ChannelType: int64(info.ChannelType), SendBan: boolToInt64(info.SendBan)}, result, err)
	}()
	if err := rejectThreadChannel(info.ChannelType); err != nil {
		return err
	}
	if info.ChannelType != ChannelTypeAgentGroup && info.AgentGroupPolicy != nil {
		return metadb.ErrInvalidArgument
	}
	if info.ChannelType == ChannelTypeAgentGroup && info.Large {
		return ErrAgentGroupLargeUnsupported
	}
	if err := a.requireStore(); err != nil {
		return err
	}
	channel := metadb.Channel{
		ChannelID:   info.ChannelID,
		ChannelType: int64(info.ChannelType),
		Ban:         boolToInt64(info.Ban),
		Disband:     boolToInt64(info.Disband),
		SendBan:     boolToInt64(info.SendBan),
	}
	if info.SendBan {
		if err := a.validateSendBanKey(ChannelKey{ChannelID: info.ChannelID, ChannelType: info.ChannelType}); err != nil {
			return err
		}
		channel.SendBanVersion = 1
	}

	store, ok := a.store.(conditionalChannelStore)
	if !ok {
		return ErrStoreRequired
	}
	if err := store.CreateChannelStrict(ctx, channel); err != nil {
		return err
	}
	if info.ChannelType == ChannelTypeAgentGroup {
		return a.initAgentGroupDefaultPolicy(ctx, info)
	}
	return nil
}

// PatchMetadataFlags updates only the three Manager-editable flags.
func (a *App) PatchMetadataFlags(ctx context.Context, key ChannelKey, flags BusinessFlags) error {
	if err := rejectThreadChannel(key.ChannelType); err != nil {
		return err
	}
	if err := a.requireStore(); err != nil {
		return err
	}
	if store, ok := a.store.(channelInfoStore); ok {
		q := metadb.ChannelInfoMutation{ChannelID: key.ChannelID, ChannelType: int64(key.ChannelType), Ban: boolToInt64(flags.Ban), Disband: boolToInt64(flags.Disband), ExistingOnly: true, FlagsOnly: true}
		if flags.SendBanSet || flags.SendBan {
			if err := a.validateSendBanKey(key); err != nil {
				return err
			}
			v := boolToInt64(flags.SendBan)
			q.SendBan = &v
		}
		result, err := store.UpdateChannelInfo(ctx, q)
		if q.SendBan != nil {
			sendbanaudit.RecordMutation(ctx, a.sendBanAudit, metadb.SendBanMutation{ChannelID: q.ChannelID, ChannelType: q.ChannelType, SendBan: *q.SendBan}, result, err)
		}
		return channelInfoResult(result, err)
	}

	store, ok := a.store.(conditionalChannelStore)
	if !ok {
		return ErrStoreRequired
	}
	existing, err := a.store.GetChannel(ctx, key.ChannelID, int64(key.ChannelType))
	if err != nil {
		return err
	}
	if existing.Disband != 0 {
		flags.Disband = true
	}
	return store.PatchChannelBusinessFlags(
		ctx,
		key.ChannelID,
		int64(key.ChannelType),
		metadb.ChannelBusinessFlags{
			Ban:     boolToInt64(flags.Ban),
			Disband: boolToInt64(flags.Disband),
			SendBan: boolToInt64(flags.SendBan),
		},
	)
}

// Delete terminally disbands a channel while retaining its durable identity.
func (a *App) Delete(ctx context.Context, key ChannelKey) error {
	if err := rejectThreadChannel(key.ChannelType); err != nil {
		return err
	}
	if err := a.requireStore(); err != nil {
		return err
	}
	channel, err := a.store.GetChannel(ctx, key.ChannelID, int64(key.ChannelType))
	if err != nil {
		return err
	}
	store, ok := a.store.(conditionalChannelStore)
	if !ok {
		return ErrStoreRequired
	}
	return store.PatchChannelBusinessFlags(ctx, key.ChannelID, int64(key.ChannelType), metadb.ChannelBusinessFlags{
		Ban:     channel.Ban,
		Disband: 1,
		SendBan: channel.SendBan, PreserveSendBan: true,
	})
}

// AddSubscribers appends subscribers to a channel, replacing existing members
// when Reset is set.
func (a *App) AddSubscribers(ctx context.Context, cmd SubscriberCommand) error {
	if err := rejectThreadChannel(cmd.ChannelType); err != nil {
		return err
	}
	if cmd.ChannelType != ChannelTypeAgentGroup && len(cmd.MemberSpecs) > 0 {
		return metadb.ErrInvalidArgument
	}
	if err := a.requireStore(); err != nil {
		return err
	}
	if cmd.ChannelType == ChannelTypeAgentGroup {
		return a.addAgentGroupSubscribers(ctx, cmd)
	}
	if err := a.ensureChannelExists(ctx, cmd.ChannelID, int64(cmd.ChannelType)); err != nil {
		return err
	}
	mutationVersion, err := a.subscriberMutationVersionFor(ctx, cmd.ChannelID, int64(cmd.ChannelType))
	if err != nil {
		return err
	}
	if cmd.Reset {
		if err := a.removeAllOrdinarySubscribersFor(ctx, cmd.ChannelID, int64(cmd.ChannelType), mutationVersion); err != nil {
			return err
		}
	}
	if len(cmd.Subscribers) == 0 {
		if cmd.Reset {
			channel, err := a.refreshLargeGroupFlag(ctx, cmd.ChannelID, int64(cmd.ChannelType))
			if err != nil {
				return err
			}
			a.notifySubscriberMutation(ctx, channel, true, nil, nil)
		}
		return nil
	}
	if err := a.addOrdinarySubscribersChunked(ctx, cmd.ChannelID, int64(cmd.ChannelType), cmd.Subscribers, mutationVersion); err != nil {
		return err
	}
	channel, err := a.refreshLargeGroupFlag(ctx, cmd.ChannelID, int64(cmd.ChannelType))
	if err != nil {
		return err
	}
	a.notifySubscriberMutation(ctx, channel, cmd.Reset, cmd.Subscribers, nil)
	return nil
}

// RemoveSubscribers removes selected channel subscribers.
func (a *App) RemoveSubscribers(ctx context.Context, cmd SubscriberCommand) error {
	if err := rejectThreadChannel(cmd.ChannelType); err != nil {
		return err
	}
	if err := a.requireStore(); err != nil {
		return err
	}
	if cmd.ChannelType == ChannelTypeAgentGroup {
		return a.removeAgentGroupSubscribers(ctx, cmd)
	}
	if len(cmd.Subscribers) == 0 {
		return nil
	}
	mutationVersion, err := a.subscriberMutationVersionFor(ctx, cmd.ChannelID, int64(cmd.ChannelType))
	if err != nil {
		return err
	}
	if err := a.removeOrdinarySubscribersChunked(ctx, cmd.ChannelID, int64(cmd.ChannelType), cmd.Subscribers, mutationVersion); err != nil {
		return err
	}
	channel, err := a.refreshLargeGroupFlag(ctx, cmd.ChannelID, int64(cmd.ChannelType))
	if err != nil {
		return err
	}
	a.notifySubscriberMutation(ctx, channel, false, nil, cmd.Subscribers)
	return nil
}

// MutateSubscribersCounted applies one bounded ordinary subscriber-set mutation.
func (a *App) MutateSubscribersCounted(ctx context.Context, cmd SubscriberCommand, add bool) (metadb.SubscriberMutationResult, error) {
	if err := rejectThreadChannel(cmd.ChannelType); err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	if cmd.ChannelType != ChannelTypeAgentGroup && len(cmd.MemberSpecs) > 0 {
		return metadb.SubscriberMutationResult{}, metadb.ErrInvalidArgument
	}
	if cmd.ChannelType == ChannelTypeAgentGroup {
		return a.mutateAgentGroupSubscribersCounted(ctx, cmd, add)
	}
	if err := a.ensureChannelExistsWithoutCreate(ctx, cmd.ChannelID, int64(cmd.ChannelType)); err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	store, ok := a.store.(countedSubscriberStore)
	if !ok {
		return metadb.SubscriberMutationResult{}, ErrStoreRequired
	}
	version, err := a.subscriberMutationVersionFor(ctx, cmd.ChannelID, int64(cmd.ChannelType))
	if err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	var committedTail uint64
	if add && a.membershipIndex != nil {
		committedTail, err = a.readCommittedTail(ctx, cmd.ChannelID, int64(cmd.ChannelType))
		if err != nil {
			return metadb.SubscriberMutationResult{}, err
		}
	}
	var result metadb.SubscriberMutationResult
	if add {
		result, err = store.AddChannelSubscribersCounted(ctx, cmd.ChannelID, int64(cmd.ChannelType), cmd.Subscribers, version)
	} else {
		result, err = store.RemoveChannelSubscribersCounted(ctx, cmd.ChannelID, int64(cmd.ChannelType), cmd.Subscribers, version)
	}
	if err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	if a.membershipIndex != nil {
		if add {
			err = a.membershipIndex.UpsertChannelMemberships(ctx, cmd.ChannelID, int64(cmd.ChannelType), cmd.Subscribers, committedTail, version, a.now().UnixNano())
		} else {
			err = a.membershipIndex.TombstoneChannelMemberships(ctx, cmd.ChannelID, int64(cmd.ChannelType), cmd.Subscribers, version, a.now().UnixNano())
		}
		if err != nil {
			return result, err
		}
	}
	channel, err := a.refreshLargeGroupFlag(ctx, cmd.ChannelID, int64(cmd.ChannelType))
	if err != nil {
		return result, err
	}
	if add {
		a.notifySubscriberMutation(ctx, channel, false, cmd.Subscribers, nil)
	} else {
		a.notifySubscriberMutation(ctx, channel, false, nil, cmd.Subscribers)
	}
	return result, nil
}

// RemoveAllSubscribers removes every ordinary subscriber for the channel.
func (a *App) RemoveAllSubscribers(ctx context.Context, key ChannelKey) error {
	if err := rejectThreadChannel(key.ChannelType); err != nil {
		return err
	}
	if err := a.requireStore(); err != nil {
		return err
	}
	if key.ChannelType == ChannelTypeAgentGroup {
		return a.removeAllAgentGroupSubscribers(ctx, key)
	}
	mutationVersion, err := a.subscriberMutationVersionFor(ctx, key.ChannelID, int64(key.ChannelType))
	if err != nil {
		return err
	}
	if err := a.removeAllOrdinarySubscribersFor(ctx, key.ChannelID, int64(key.ChannelType), mutationVersion); err != nil {
		return err
	}
	channel, err := a.refreshLargeGroupFlag(ctx, key.ChannelID, int64(key.ChannelType))
	if err != nil {
		return err
	}
	a.notifySubscriberMutation(ctx, channel, true, nil, nil)
	return nil
}

// SetTempSubscribers replaces the internal temporary subscriber list.
func (a *App) SetTempSubscribers(ctx context.Context, cmd TempSubscriberCommand) error {
	return a.setMemberList(ctx, tempListKind, ChannelKey{ChannelID: cmd.ChannelID, ChannelType: tempChannelType}, cmd.UIDs)
}

// AddDenylist appends members to the denylist.
func (a *App) AddDenylist(ctx context.Context, cmd MemberCommand) error {
	return a.addMemberList(ctx, denyListKind, cmd.ChannelKey, cmd.UIDs)
}

// SetDenylist replaces every member in the denylist.
func (a *App) SetDenylist(ctx context.Context, cmd MemberCommand) error {
	return a.setMemberList(ctx, denyListKind, cmd.ChannelKey, cmd.UIDs)
}

// RemoveDenylist removes selected members from the denylist.
func (a *App) RemoveDenylist(ctx context.Context, cmd MemberCommand) error {
	return a.removeMemberList(ctx, denyListKind, cmd.ChannelKey, cmd.UIDs)
}

// RemoveAllDenylist removes every denylist member.
func (a *App) RemoveAllDenylist(ctx context.Context, key ChannelKey) error {
	return a.removeAllMemberList(ctx, denyListKind, key)
}

// AddAllowlist appends allowlist members, then prepares personal Memberships
// and activates only the allowlist owner. Partial failures require caller retry.
func (a *App) AddAllowlist(ctx context.Context, cmd MemberCommand) error {
	if err := rejectThreadChannel(cmd.ChannelType); err != nil {
		return err
	}
	if err := a.validatePersonalAllowlist(ctx, cmd); err != nil {
		return err
	}
	if err := a.addMemberList(ctx, allowListKind, cmd.ChannelKey, cmd.UIDs); err != nil {
		return err
	}
	return a.preparePersonalAllowlist(ctx, cmd)
}

// SetAllowlist replaces every member in the allowlist.
func (a *App) SetAllowlist(ctx context.Context, cmd MemberCommand) error {
	return a.setMemberList(ctx, allowListKind, cmd.ChannelKey, cmd.UIDs)
}

// RemoveAllowlist removes selected members from the allowlist.
func (a *App) RemoveAllowlist(ctx context.Context, cmd MemberCommand) error {
	return a.removeMemberList(ctx, allowListKind, cmd.ChannelKey, cmd.UIDs)
}

// RemoveAllAllowlist removes every allowlist member.
func (a *App) RemoveAllAllowlist(ctx context.Context, key ChannelKey) error {
	return a.removeAllMemberList(ctx, allowListKind, key)
}

// ListAllowlist returns allowlist members in the legacy member response shape.
func (a *App) ListAllowlist(ctx context.Context, key ChannelKey) (MemberListResult, error) {
	uids, err := a.listMemberList(ctx, allowListKind, key)
	if err != nil {
		return MemberListResult{}, err
	}
	members := make([]Member, 0, len(uids))
	for _, uid := range uids {
		members = append(members, Member{UID: uid})
	}
	return MemberListResult{Members: members}, nil
}

// ListSubscribersPage returns one ordinary subscriber page.
func (a *App) ListSubscribersPage(ctx context.Context, req MemberListPageRequest) (MemberListPageResult, error) {
	return a.listMemberListPage(ctx, req.ChannelID, int64(req.ChannelType), req.AfterUID, req.Limit)
}

// ListAllowlistPage returns one allowlist page.
func (a *App) ListAllowlistPage(ctx context.Context, req MemberListPageRequest) (MemberListPageResult, error) {
	return a.listMemberListPage(ctx, namespacedListChannelID(allowListKind, req.ChannelKey), int64(req.ChannelType), req.AfterUID, req.Limit)
}

// ListDenylistPage returns one denylist page.
func (a *App) ListDenylistPage(ctx context.Context, req MemberListPageRequest) (MemberListPageResult, error) {
	return a.listMemberListPage(ctx, namespacedListChannelID(denyListKind, req.ChannelKey), int64(req.ChannelType), req.AfterUID, req.Limit)
}

// MutateAllowlistCounted applies one bounded allowlist set mutation.
func (a *App) MutateAllowlistCounted(ctx context.Context, cmd MemberCommand, add bool) (metadb.SubscriberMutationResult, error) {
	return a.mutateMemberListCounted(ctx, allowListKind, cmd, add)
}

// MutateDenylistCounted applies one bounded denylist set mutation.
func (a *App) MutateDenylistCounted(ctx context.Context, cmd MemberCommand, add bool) (metadb.SubscriberMutationResult, error) {
	return a.mutateMemberListCounted(ctx, denyListKind, cmd, add)
}

// ContainsSubscriber reports exact ordinary subscriber membership.
func (a *App) ContainsSubscriber(ctx context.Context, key ChannelKey, uid string) (bool, error) {
	if err := a.ensureChannelExistsWithoutCreate(ctx, key.ChannelID, int64(key.ChannelType)); err != nil {
		return false, err
	}
	return a.containsSubscriberFor(ctx, key.ChannelID, int64(key.ChannelType), uid)
}

// ContainsAllowlistMember reports exact allowlist membership.
func (a *App) ContainsAllowlistMember(ctx context.Context, key ChannelKey, uid string) (bool, error) {
	return a.containsMemberList(ctx, allowListKind, key, uid)
}

// ContainsDenylistMember reports exact denylist membership.
func (a *App) ContainsDenylistMember(ctx context.Context, key ChannelKey, uid string) (bool, error) {
	return a.containsMemberList(ctx, denyListKind, key, uid)
}

// HasSubscribers reports whether the ordinary subscriber set is non-empty.
func (a *App) HasSubscribers(ctx context.Context, key ChannelKey) (bool, error) {
	if err := a.ensureChannelExistsWithoutCreate(ctx, key.ChannelID, int64(key.ChannelType)); err != nil {
		return false, err
	}
	return a.hasSubscribersFor(ctx, key.ChannelID, int64(key.ChannelType))
}

// HasAllowlist reports whether the allowlist is non-empty.
func (a *App) HasAllowlist(ctx context.Context, key ChannelKey) (bool, error) {
	return a.hasMemberList(ctx, allowListKind, key)
}

// HasDenylist reports whether the denylist is non-empty.
func (a *App) HasDenylist(ctx context.Context, key ChannelKey) (bool, error) {
	return a.hasMemberList(ctx, denyListKind, key)
}

func (a *App) mutateMemberListCounted(ctx context.Context, kind memberListKind, cmd MemberCommand, add bool) (metadb.SubscriberMutationResult, error) {
	if err := rejectThreadChannel(cmd.ChannelType); err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	if err := a.ensureChannelExistsWithoutCreate(ctx, cmd.ChannelID, int64(cmd.ChannelType)); err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	store, ok := a.store.(countedSubscriberStore)
	if !ok {
		return metadb.SubscriberMutationResult{}, ErrStoreRequired
	}
	listChannelID := namespacedListChannelID(kind, cmd.ChannelKey)
	if add {
		if err := a.ensureChannelExistsStrict(ctx, listChannelID, int64(cmd.ChannelType)); err != nil {
			return metadb.SubscriberMutationResult{}, err
		}
	} else if _, err := a.store.GetChannel(ctx, listChannelID, int64(cmd.ChannelType)); err != nil {
		if errors.Is(err, metadb.ErrNotFound) {
			return metadb.SubscriberMutationResult{RequestedCount: len(cmd.UIDs)}, nil
		}
		return metadb.SubscriberMutationResult{}, err
	}
	version, err := a.subscriberMutationVersionFor(ctx, listChannelID, int64(cmd.ChannelType))
	if err != nil {
		return metadb.SubscriberMutationResult{}, err
	}
	if add {
		return store.AddChannelSubscribersCounted(ctx, listChannelID, int64(cmd.ChannelType), cmd.UIDs, version)
	}
	return store.RemoveChannelSubscribersCounted(ctx, listChannelID, int64(cmd.ChannelType), cmd.UIDs, version)
}

func (a *App) containsMemberList(ctx context.Context, kind memberListKind, key ChannelKey, uid string) (bool, error) {
	if err := a.ensureChannelExistsWithoutCreate(ctx, key.ChannelID, int64(key.ChannelType)); err != nil {
		return false, err
	}
	listChannelID := namespacedListChannelID(kind, key)
	if _, err := a.store.GetChannel(ctx, listChannelID, int64(key.ChannelType)); err != nil {
		if errors.Is(err, metadb.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return a.containsSubscriberFor(ctx, listChannelID, int64(key.ChannelType), uid)
}

func (a *App) hasMemberList(ctx context.Context, kind memberListKind, key ChannelKey) (bool, error) {
	if err := a.ensureChannelExistsWithoutCreate(ctx, key.ChannelID, int64(key.ChannelType)); err != nil {
		return false, err
	}
	listChannelID := namespacedListChannelID(kind, key)
	if _, err := a.store.GetChannel(ctx, listChannelID, int64(key.ChannelType)); err != nil {
		if errors.Is(err, metadb.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return a.hasSubscribersFor(ctx, listChannelID, int64(key.ChannelType))
}

func (a *App) containsSubscriberFor(ctx context.Context, channelID string, channelType int64, uid string) (bool, error) {
	lookup, ok := a.store.(subscriberLookupStore)
	if !ok {
		return false, ErrStoreRequired
	}
	return lookup.ContainsChannelSubscriber(ctx, channelID, channelType, uid)
}

func (a *App) hasSubscribersFor(ctx context.Context, channelID string, channelType int64) (bool, error) {
	lookup, ok := a.store.(subscriberLookupStore)
	if !ok {
		return false, ErrStoreRequired
	}
	return lookup.HasChannelSubscribers(ctx, channelID, channelType)
}

func (a *App) addMemberList(ctx context.Context, kind memberListKind, key ChannelKey, uids []string) error {
	if err := rejectThreadChannel(key.ChannelType); err != nil {
		return err
	}
	if err := a.requireStore(); err != nil {
		return err
	}
	if len(uids) == 0 {
		return nil
	}
	return a.addSubscribersChunked(ctx, namespacedListChannelID(kind, key), int64(key.ChannelType), uids, 1)
}

func (a *App) setMemberList(ctx context.Context, kind memberListKind, key ChannelKey, uids []string) error {
	if err := rejectThreadChannel(key.ChannelType); err != nil {
		return err
	}
	if err := a.removeAllMemberList(ctx, kind, key); err != nil {
		return err
	}
	return a.addMemberList(ctx, kind, key, uids)
}

func (a *App) removeMemberList(ctx context.Context, kind memberListKind, key ChannelKey, uids []string) error {
	if err := rejectThreadChannel(key.ChannelType); err != nil {
		return err
	}
	if err := a.requireStore(); err != nil {
		return err
	}
	if len(uids) == 0 {
		return nil
	}
	return a.removeSubscribersChunked(ctx, namespacedListChannelID(kind, key), int64(key.ChannelType), uids, 1)
}

func (a *App) removeAllMemberList(ctx context.Context, kind memberListKind, key ChannelKey) error {
	if err := rejectThreadChannel(key.ChannelType); err != nil {
		return err
	}
	return a.removeAllSubscribersFor(ctx, namespacedListChannelID(kind, key), int64(key.ChannelType), 1)
}

func (a *App) listMemberList(ctx context.Context, kind memberListKind, key ChannelKey) ([]string, error) {
	if err := a.requireStore(); err != nil {
		return nil, err
	}
	return a.listSubscribers(ctx, namespacedListChannelID(kind, key), int64(key.ChannelType))
}

func (a *App) listMemberListPage(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) (MemberListPageResult, error) {
	if err := a.requireStore(); err != nil {
		return MemberListPageResult{}, err
	}
	if limit <= 0 {
		return MemberListPageResult{}, metadb.ErrInvalidArgument
	}
	uids, nextCursor, done, err := a.store.ListChannelSubscribers(ctx, channelID, channelType, afterUID, limit)
	if err != nil {
		return MemberListPageResult{}, err
	}
	members := make([]Member, 0, len(uids))
	for _, uid := range uids {
		members = append(members, Member{UID: uid})
	}
	return MemberListPageResult{
		Members:    members,
		NextCursor: nextCursor,
		HasMore:    !done,
	}, nil
}

func (a *App) removeAllSubscribersFor(ctx context.Context, channelID string, channelType int64, subscriberMutationVersion uint64) error {
	if err := a.requireStore(); err != nil {
		return err
	}
	cursor := ""
	for {
		uids, nextCursor, done, err := a.store.ListChannelSubscribers(ctx, channelID, channelType, cursor, a.subscriberPageLimit)
		if err != nil {
			return err
		}
		if len(uids) > 0 {
			if err := a.removeSubscribersChunked(ctx, channelID, channelType, uids, subscriberMutationVersion); err != nil {
				return err
			}
		}
		if done {
			return nil
		}
		if nextCursor == "" || nextCursor == cursor {
			return nil
		}
		cursor = nextCursor
	}
}

func (a *App) removeAllOrdinarySubscribersFor(ctx context.Context, channelID string, channelType int64, subscriberMutationVersion uint64) error {
	if err := a.requireStore(); err != nil {
		return err
	}
	cursor := ""
	for {
		uids, nextCursor, done, err := a.store.ListChannelSubscribers(ctx, channelID, channelType, cursor, a.subscriberPageLimit)
		if err != nil {
			return err
		}
		if len(uids) > 0 {
			if err := a.removeOrdinarySubscribersChunked(ctx, channelID, channelType, uids, subscriberMutationVersion); err != nil {
				return err
			}
		}
		if done {
			return nil
		}
		if nextCursor == "" || nextCursor == cursor {
			return nil
		}
		cursor = nextCursor
	}
}

func (a *App) addOrdinarySubscribersChunked(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion uint64) error {
	committedTail, err := a.readCommittedTail(ctx, channelID, channelType)
	if err != nil {
		return err
	}
	return a.forEachSubscriberChunk(uids, func(chunk []string) error {
		if err := a.store.AddChannelSubscribers(ctx, channelID, channelType, chunk, subscriberMutationVersion); err != nil {
			return err
		}
		if a.membershipIndex == nil {
			return nil
		}
		return a.membershipIndex.UpsertChannelMemberships(ctx, channelID, channelType, chunk, committedTail, subscriberMutationVersion, a.now().UnixNano())
	})
}

func (a *App) addSubscribersChunked(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion uint64) error {
	return a.forEachSubscriberChunk(uids, func(chunk []string) error {
		return a.store.AddChannelSubscribers(ctx, channelID, channelType, chunk, subscriberMutationVersion)
	})
}

func (a *App) removeOrdinarySubscribersChunked(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion uint64) error {
	return a.forEachSubscriberChunk(uids, func(chunk []string) error {
		if err := a.store.RemoveChannelSubscribers(ctx, channelID, channelType, chunk, subscriberMutationVersion); err != nil {
			return err
		}
		if a.membershipIndex == nil {
			return nil
		}
		return a.membershipIndex.TombstoneChannelMemberships(ctx, channelID, channelType, chunk, subscriberMutationVersion, a.now().UnixNano())
	})
}

func (a *App) readCommittedTail(ctx context.Context, channelID string, channelType int64) (uint64, error) {
	if a.committedTail == nil {
		return 0, nil
	}
	return a.committedTail.CommittedChannelTail(ctx, channelID, channelType)
}

func (a *App) removeSubscribersChunked(ctx context.Context, channelID string, channelType int64, uids []string, subscriberMutationVersion uint64) error {
	return a.forEachSubscriberChunk(uids, func(chunk []string) error {
		return a.store.RemoveChannelSubscribers(ctx, channelID, channelType, chunk, subscriberMutationVersion)
	})
}

func (a *App) forEachSubscriberChunk(uids []string, fn func([]string) error) error {
	if len(uids) == 0 {
		return nil
	}
	limit := a.subscriberPageLimit
	if limit <= 0 {
		limit = defaultSubscriberPageLimit
	}
	for start := 0; start < len(uids); start += limit {
		end := start + limit
		if end > len(uids) {
			end = len(uids)
		}
		if err := fn(uids[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) listSubscribers(ctx context.Context, channelID string, channelType int64) ([]string, error) {
	var out []string
	cursor := ""
	for {
		uids, nextCursor, done, err := a.store.ListChannelSubscribers(ctx, channelID, channelType, cursor, a.subscriberPageLimit)
		if err != nil {
			return nil, err
		}
		out = append(out, uids...)
		if done {
			return out, nil
		}
		if nextCursor == "" || nextCursor == cursor {
			return out, nil
		}
		cursor = nextCursor
	}
}

func (a *App) requireStore() error {
	if a == nil || a.store == nil {
		return ErrStoreRequired
	}
	return nil
}

func (a *App) ensureChannelExists(ctx context.Context, channelID string, channelType int64) error {
	_, err := a.store.GetChannel(ctx, channelID, channelType)
	if err == nil {
		return nil
	}
	if !errors.Is(err, metadb.ErrNotFound) {
		return err
	}
	return a.store.UpsertChannel(ctx, metadb.Channel{ChannelID: channelID, ChannelType: channelType})
}

func (a *App) ensureChannelExistsStrict(ctx context.Context, channelID string, channelType int64) error {
	store, ok := a.store.(conditionalChannelStore)
	if !ok {
		return ErrStoreRequired
	}
	err := store.CreateChannelStrict(ctx, metadb.Channel{ChannelID: channelID, ChannelType: channelType})
	if errors.Is(err, metadb.ErrAlreadyExists) {
		return nil
	}
	return err
}

func (a *App) ensureChannelExistsWithoutCreate(ctx context.Context, channelID string, channelType int64) error {
	if err := a.requireStore(); err != nil {
		return err
	}
	_, err := a.store.GetChannel(ctx, channelID, channelType)
	return err
}

func (a *App) subscriberMutationVersionFor(ctx context.Context, channelID string, channelType int64) (uint64, error) {
	if err := a.requireStore(); err != nil {
		return 0, err
	}
	channel, err := a.store.GetChannel(ctx, channelID, channelType)
	if err != nil {
		if errors.Is(err, metadb.ErrNotFound) {
			return 1, nil
		}
		return 0, err
	}
	if channel.SubscriberMutationVersion == 0 {
		return 1, nil
	}
	return channel.SubscriberMutationVersion + 1, nil
}

func (a *App) refreshLargeGroupFlag(ctx context.Context, channelID string, channelType int64) (metadb.Channel, error) {
	channel, err := a.store.GetChannel(ctx, channelID, channelType)
	if err != nil {
		return metadb.Channel{}, err
	}
	if channelType == metadb.ChannelTypeAgentGroup {
		return channel, nil
	}
	large := int64(0)
	if channel.SubscriberCount > uint64(a.largeGroupSubscriberThreshold) {
		large = 1
	}
	if channel.Large == large {
		return channel, nil
	}
	channel.Large = large
	if err := a.store.UpsertChannel(ctx, channel); err != nil {
		return metadb.Channel{}, err
	}
	return channel, nil
}

func (a *App) notifySubscriberMutation(ctx context.Context, channel metadb.Channel, reset bool, added []string, removed []string) {
	if a == nil || a.subscriberMutationObserver == nil {
		return
	}
	a.subscriberMutationObserver.ObserveSubscriberMutation(ctx, SubscriberMutationEvent{
		ChannelKey: ChannelKey{
			ChannelID:   channel.ChannelID,
			ChannelType: uint8(channel.ChannelType),
		},
		Large:                     channel.Large != 0,
		SubscriberMutationVersion: channel.SubscriberMutationVersion,
		Reset:                     reset,
		AddedUIDs:                 append([]string(nil), added...),
		RemovedUIDs:               append([]string(nil), removed...),
	})
}

func boolToInt64(value bool) int64 {
	if value {
		return 1
	}
	return 0
}
