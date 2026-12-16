package chatlifecycle

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestGroupReturningCategoryScheduleContract verifies that the interleaved
// returning-group schedule preserves the exact 80/15/4/1 category shares over
// every 100-slot cycle while keeping Small, Medium, and Large slots paired.
func TestGroupReturningCategoryScheduleContract(t *testing.T) {
	var counts [4]int
	for i, cat := range groupReturningCategorySchedule {
		if cat < 0 || cat >= len(counts) {
			t.Fatalf("slot %d has invalid category %d", i, cat)
		}
		counts[cat]++
	}
	want := [4]int{80, 15, 4, 1}
	if counts != want {
		t.Fatalf("schedule counts = %v, want %v", counts, want)
	}
	for pair := 0; pair < 49; pair++ {
		left := groupReturningCategorySchedule[pair*2]
		right := groupReturningCategorySchedule[pair*2+1]
		if left != right {
			t.Fatalf("pair %d (%d,%d) splits categories %d vs %d", pair, pair*2, pair*2+1, left, right)
		}
	}
}

// TestSessionSchedulerPreAgedReturningMixFeedsEveryFixedGroupCategory verifies
// that while frontier <= new_users_per_day (the first 24 hours of a fresh soak,
// when HistoryOlder is still empty), returning logins whose PreferredBucket is
// HistoryOlder still replenish worker-local fixed-group member pairs from the
// HistoryRecent window without altering bucket accounting or ownership fences.
func TestSessionSchedulerPreAgedReturningMixFeedsEveryFixedGroupCategory(t *testing.T) {
	t.Run("single-worker-preaged", func(t *testing.T) {
		fixture := newEngineTestFixture(t, engineTestLimits{Formal: true})
		scheduler := fixture.engine.scheduler
		// Well past bootstrap (small groups max userIndex <= 9,918) yet strictly
		// below new_users_per_day (250,000), so older.available == false.
		scheduler.nextNewIndex = 24_000
		scheduler.bootstrapping = false

		preferred := map[HistoryBucket]int{}
		actual := map[HistoryBucket]int{}
		categories := map[GroupCategory]int{}
		catalog := fixture.engine.generator.catalog

		for ordinal := uint64(0); ordinal < 1_000; ordinal++ {
			login, actualKind, candidate, available, err := scheduler.planLogin(
				fixture.pool, fixture.graph, fixture.schedule, catalog, ordinal, LoginReturning,
			)
			if err != nil || !available || actualKind != LoginReturning {
				t.Fatalf("planLogin(%d) = %+v kind=%d candidate=%+v available=%v err=%v", ordinal, login, actualKind, candidate, available, err)
			}
			preferred[candidate.PreferredBucket]++
			actual[candidate.ActualBucket]++
			if candidate.PreferredBucket != HistoryOlder {
				continue
			}
			if candidate.ActualBucket != HistoryRecent || !candidate.Fallback {
				t.Fatalf("pre-aged older-preferred candidate %d must fall back to HistoryRecent: %+v", ordinal, candidate)
			}
			group, _, member, err := catalog.GroupForMemberIndex(candidate.UserIndex)
			if err != nil || !member || !group.ContainsIndex(candidate.UserIndex) {
				t.Fatalf("pre-aged older-preferred candidate %d is not in a fixed group roster: %+v group=%+v member=%v err=%v", ordinal, candidate, group, member, err)
			}
			categories[group.Category]++
		}
		if preferred[HistoryRecent] != 800 || preferred[HistoryOlder] != 200 {
			t.Fatalf("pre-aged preferred returning mix = %v, want 800/200", preferred)
		}
		if actual[HistoryRecent] != 1_000 || actual[HistoryOlder] != 0 {
			t.Fatalf("pre-aged actual returning buckets = %v, want 1000 recent / 0 older", actual)
		}
		for _, category := range []GroupCategory{GroupSmall, GroupMedium, GroupLarge, GroupVeryLarge} {
			if categories[category] == 0 {
				t.Fatalf("pre-aged roster category %d was not fed: %v", category, categories)
			}
		}
	})

	t.Run("three-worker-preaged-worker-local-pairs", func(t *testing.T) {
		const workerCount = uint64(3)
		for workerID := uint64(0); workerID < workerCount; workerID++ {
			workerID := workerID
			t.Run(fmt.Sprintf("worker-%d", workerID), func(t *testing.T) {
				fixture := newEngineTestFixture(t, engineTestLimits{
					Formal: true, WorkerID: workerID, WorkerCount: workerCount,
				})
				scheduler := fixture.engine.scheduler
				// Local nextNewIndex = 8,000 => global frontier = 24,000 (< 250,000).
				scheduler.nextNewIndex = 8_000
				scheduler.bootstrapping = false

				catalog := fixture.engine.generator.catalog
				categories := map[GroupCategory]int{}
				olderPreferred := 0
				var prevSmallGroup uint64
				smallPairs := 0
				hasPrevSmall := false

				for ordinal := uint64(0); ordinal < 1_000; ordinal++ {
					login, actualKind, candidate, available, err := scheduler.planLogin(
						fixture.pool, fixture.graph, fixture.schedule, catalog, ordinal, LoginReturning,
					)
					if err != nil || !available || actualKind != LoginReturning {
						t.Fatalf("worker %d planLogin(%d) = %+v kind=%d candidate=%+v available=%v err=%v", workerID, ordinal, login, actualKind, candidate, available, err)
					}
					owner, _ := fixture.identity.Owner(candidate.UserIndex)
					if owner != workerID {
						t.Fatalf("worker %d received foreign user %d owned by %d", workerID, candidate.UserIndex, owner)
					}
					if candidate.PreferredBucket != HistoryOlder {
						continue
					}
					olderPreferred++
					if candidate.ActualBucket != HistoryRecent || !candidate.Fallback {
						t.Fatalf("worker %d pre-aged candidate %d bucket mismatch: %+v", workerID, ordinal, candidate)
					}
					group, _, member, err := catalog.GroupForMemberIndex(candidate.UserIndex)
					if err != nil || !member {
						t.Fatalf("worker %d pre-aged candidate %d not a fixed group member: %+v err=%v", workerID, ordinal, candidate, err)
					}
					groupOwner, err := catalog.GroupOwner(group.Index)
					if err != nil || groupOwner != workerID {
						t.Fatalf("worker %d group %d owned by %d (err=%v)", workerID, group.Index, groupOwner, err)
					}
					categories[group.Category]++
					if group.Category == GroupSmall {
						if hasPrevSmall {
							if prevSmallGroup == group.Index {
								smallPairs++
							}
							hasPrevSmall = false
						} else {
							prevSmallGroup = group.Index
							hasPrevSmall = true
						}
					}
				}
				if olderPreferred != 200 {
					t.Fatalf("worker %d olderPreferred = %d, want 200", workerID, olderPreferred)
				}
				for _, category := range []GroupCategory{GroupSmall, GroupMedium, GroupLarge} {
					if categories[category] == 0 {
						t.Fatalf("worker %d pre-aged category %d not fed: %v", workerID, category, categories)
					}
				}
				if smallPairs == 0 {
					t.Fatalf("worker %d produced 0 consecutive same-group small pairs", workerID)
				}
			})
		}
	})
}

// TestSessionSchedulerPreAgedEarlyFrontierGracefulFallback verifies that when
// the recent history window is still too narrow to hold a two-member group pair,
// planLogin degrades cleanly to an ordinary valid HistoryRecent candidate.
func TestSessionSchedulerPreAgedEarlyFrontierGracefulFallback(t *testing.T) {
	for _, workers := range []uint64{1, 3} {
		fixture := newEngineTestFixture(t, engineTestLimits{
			Formal: true, WorkerID: 0, WorkerCount: workers,
		})
		scheduler := fixture.engine.scheduler
		// Just past 2*MaxForwardRelationships so recent is available, but far too
		// small for memberStride (500/501) to contain two members of any group.
		scheduler.nextNewIndex = 40
		scheduler.bootstrapping = false

		for ordinal := uint64(0); ordinal < 100; ordinal++ {
			login, actualKind, candidate, available, err := scheduler.planLogin(
				fixture.pool, fixture.graph, fixture.schedule, fixture.engine.generator.catalog, ordinal, LoginReturning,
			)
			if err != nil || !available || actualKind != LoginReturning {
				t.Fatalf("workers=%d early frontier planLogin(%d) = %+v kind=%d candidate=%+v available=%v err=%v", workers, ordinal, login, actualKind, candidate, available, err)
			}
			if candidate.ActualBucket != HistoryRecent {
				t.Fatalf("workers=%d early frontier bucket = %v, want HistoryRecent", workers, candidate.ActualBucket)
			}
			owner, _ := fixture.identity.Owner(candidate.UserIndex)
			if owner != 0 {
				t.Fatalf("workers=%d early frontier foreign owner %d", workers, owner)
			}
		}
	}
}

// TestEnginePreAgedPostSixHourTurnoverRoutesCorrelatedGroupGrants simulates a
// 3-worker local soak after all initial 6-hour bootstrap sessions have expired
// (frontier = 24,000 < new_users_per_day = 250,000, OnlineUsers = 2,500) and
// verifies every worker can still route correlated (sender + distinct online
// recipient) small, medium, and large group grants without starving on code 43.
func TestEnginePreAgedPostSixHourTurnoverRoutesCorrelatedGroupGrants(t *testing.T) {
	const workerCount = uint64(3)
	for workerID := uint64(0); workerID < workerCount; workerID++ {
		workerID := workerID
		t.Run(fmt.Sprintf("worker-%d", workerID), func(t *testing.T) {
			fixture := newEngineTestFixture(t, engineTestLimits{
				OnlineUsers:       2_500,
				NewUsersPerDay:    250_000,
				WorkerID:          workerID,
				WorkerCount:       workerCount,
				WorkCapacity:      8_192,
				InflightCapacity:  512,
				MaxWorkPerAdvance: 8_192,
				HotSet:            HotSetConfig{PersonChannels: 2_000, GroupChannels: 500},
				Groups: GroupCatalogConfig{
					Small:              400,
					Medium:             75,
					Large:              24,
					VeryLarge:          1,
					VeryLargeMembers:   100_000,
					FixedMembership:    true,
					VeryLargeSendEvery: time.Minute,
				},
			})
			if err := fixture.engine.Start(context.Background()); err != nil {
				t.Fatalf("Start: %v", err)
			}
			defer fixture.engine.Stop()

			scheduler := fixture.engine.scheduler
			// Simulate post-6h steady state: zero bootstrap users remain online,
			// global frontier is ~24,000 (well beyond all small-group members <= 9,918
			// and well below new_users_per_day = 250,000).
			scheduler.nextNewIndex = 8_000
			scheduler.bootstrapping = false

			onlineTarget := fixture.engine.onlineTarget
			for ordinal := uint64(0); ordinal < uint64(onlineTarget); ordinal++ {
				loginSchedule, err := fixture.schedule.Login(ordinal)
				if err != nil {
					t.Fatalf("Login schedule(%d): %v", ordinal, err)
				}
				login, actualKind, _, available, err := scheduler.planLogin(
					fixture.pool, fixture.graph, fixture.schedule, fixture.engine.generator.catalog, ordinal, loginSchedule.Identity,
				)
				if err != nil || !available {
					t.Fatalf("worker %d planLogin(%d) = %+v available=%v err=%v", workerID, ordinal, login, available, err)
				}
				if _, err := fixture.engine.Login(context.Background(), login); err != nil {
					t.Fatalf("worker %d Login(%d): %v", workerID, ordinal, err)
				}
				if actualKind == LoginNew {
					scheduler.nextNewIndex++
				}
			}

			// Every primary category (Small, Medium, Large) must have at least one
			// worker-owned group with >= 2 online members so correlated group grants
			// never starve into FailureCodeOfferedDeferredGroupEligibility.
			for _, category := range []GroupCategory{GroupSmall, GroupMedium, GroupLarge} {
				_, groupIdx, ok := fixture.pool.onlineGroupMemberInCategoryExcluding(
					category, 0, true, workerID, fixture.clock.Now(), nil,
				)
				if !ok {
					t.Fatalf("worker %d has no online >=2-member pair in category %d at post-6h frontier (small/medium/large starvation reproduces code 43)", workerID, category)
				}
				groupOwner, err := fixture.engine.generator.catalog.GroupOwner(groupIdx)
				if err != nil || groupOwner != workerID {
					t.Fatalf("worker %d routed category %d to foreign group %d (owner=%d err=%v)", workerID, category, groupIdx, groupOwner, err)
				}
			}
		})
	}
}
