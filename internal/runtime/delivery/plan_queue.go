package delivery

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
)

const (
	noPlanQueueNode      = -1
	minPlanQueueSlabInit = 32
)

// orderedPlanQueue preserves one FIFO per exact Channel, with at most one
// executing plan per Channel. Idle workers take ready Channels in round-robin
// order, so an unrelated Channel never waits behind a hash collision.
type orderedPlanQueue struct {
	capacity int
	ready    chan struct{}

	// mu protects Channel ownership, lazy node slabs, admission credits, and runnable FIFO.
	mu sync.Mutex
	// nodes grows lazily in power-of-2 steps up to capacity.
	nodes []orderedPlanNode
	// used tracks currently queued (not yet popped) plans against capacity.
	used      int
	spaceWait chan struct{}
	// channels retains only queued or executing Channels: at most capacity
	// plus the bounded worker count, independent of historical Channel count.
	channels             map[planChannelKey]*orderedPlanChannel
	readyHead, readyTail *orderedPlanChannel
	readyChannels        int
	activeChannels       int
	freeChannels         *orderedPlanChannel
	freeChannelCount     int
	maxFreeChannels      int
	freeHead             int
	depth                atomic.Int64
}

type planChannelKey struct {
	id   string
	kind uint8
}

type orderedPlanChannel struct {
	key        planChannelKey
	head, tail int
	active     bool
	nextReady  *orderedPlanChannel
}

type orderedPlanNode struct {
	plan onlinedelivery.RecipientDeliveryPlan
	next int
}

func planChannel(plan onlinedelivery.RecipientDeliveryPlan) planChannelKey {
	return planChannelKey{id: plan.Event.ChannelID, kind: plan.Event.ChannelType}
}

// newOrderedPlanQueue constructs a bounded per-Channel plan queue whose backing
// node array scales lazily on demand up to capacity. Channel state is released
// as soon as its final executing plan completes.
func newOrderedPlanQueue(capacity int) *orderedPlanQueue {
	if capacity <= 0 {
		return nil
	}
	return &orderedPlanQueue{
		capacity:        capacity,
		ready:           make(chan struct{}, 1),
		channels:        make(map[planChannelKey]*orderedPlanChannel),
		maxFreeChannels: max(capacity, 64),
		freeHead:        noPlanQueueNode,
	}
}

func (q *orderedPlanQueue) allocNodeLocked() int {
	if q.freeHead == noPlanQueueNode {
		oldLen := len(q.nodes)
		nextCap := oldLen * 2
		if nextCap < minPlanQueueSlabInit {
			nextCap = minPlanQueueSlabInit
		}
		if nextCap > q.capacity {
			nextCap = q.capacity
		}
		if nextCap > cap(q.nodes) {
			grown := make([]orderedPlanNode, nextCap)
			copy(grown, q.nodes)
			q.nodes = grown
		} else {
			q.nodes = q.nodes[:nextCap]
		}
		for i := oldLen; i < nextCap-1; i++ {
			q.nodes[i].next = i + 1
		}
		q.nodes[nextCap-1].next = noPlanQueueNode
		q.freeHead = oldLen
	}
	idx := q.freeHead
	q.freeHead = q.nodes[idx].next
	return idx
}

func (q *orderedPlanQueue) spaceWaitLocked() <-chan struct{} {
	if q.spaceWait == nil {
		q.spaceWait = make(chan struct{})
	}
	return q.spaceWait
}

func (q *orderedPlanQueue) notifySpaceLocked() {
	if q.spaceWait != nil {
		close(q.spaceWait)
		q.spaceWait = nil
	}
}

func (q *orderedPlanQueue) availableSlots() int {
	if q == nil {
		return 0
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.capacity - q.used
}

// enqueue transfers immutable plan ownership after acquiring global capacity.
func (q *orderedPlanQueue) enqueue(ctx context.Context, acceptDone <-chan struct{}, plan onlinedelivery.RecipientDeliveryPlan) error {
	_, err := q.enqueueWithNeededWorkers(ctx, acceptDone, plan)
	return err
}

func (q *orderedPlanQueue) enqueueWithNeededWorkers(ctx context.Context, acceptDone <-chan struct{}, plan onlinedelivery.RecipientDeliveryPlan) (int, error) {
	if q == nil {
		return 0, ErrRuntimeClosed
	}
	select {
	case <-acceptDone:
		return 0, ErrRuntimeClosed
	default:
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	key := planChannel(plan)
	for {
		q.mu.Lock()
		select {
		case <-acceptDone:
			q.mu.Unlock()
			return 0, ErrRuntimeClosed
		default:
		}
		if err := ctx.Err(); err != nil {
			q.mu.Unlock()
			return 0, err
		}
		if q.used < q.capacity {
			q.used++
			nodeIndex := q.allocNodeLocked()
			node := &q.nodes[nodeIndex]
			node.plan, node.next = plan, noPlanQueueNode
			channel := q.channels[key]
			if channel == nil {
				if q.freeChannels != nil {
					channel = q.freeChannels
					q.freeChannels = channel.nextReady
					q.freeChannelCount--
					channel.key = key
					channel.head = noPlanQueueNode
					channel.tail = noPlanQueueNode
					channel.active = false
					channel.nextReady = nil
				} else {
					channel = &orderedPlanChannel{key: key, head: noPlanQueueNode, tail: noPlanQueueNode}
				}
				q.channels[key] = channel
			}
			wasEmpty := channel.head == noPlanQueueNode
			if wasEmpty {
				channel.head = nodeIndex
			} else {
				q.nodes[channel.tail].next = nodeIndex
			}
			channel.tail = nodeIndex
			q.depth.Add(1)
			if wasEmpty && !channel.active {
				q.appendReady(channel)
			}
			neededWorkers := q.activeChannels + q.readyChannels
			q.mu.Unlock()
			return neededWorkers, nil
		}
		waitCh := q.spaceWaitLocked()
		q.mu.Unlock()
		select {
		case <-waitCh:
		case <-acceptDone:
			return 0, ErrRuntimeClosed
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

// appendReady is called under mu only for a nonempty, inactive Channel that
// is not already runnable. Completing a page rotates its Channel to the tail.
func (q *orderedPlanQueue) appendReady(channel *orderedPlanChannel) {
	if q.readyTail == nil {
		q.readyHead = channel
	} else {
		q.readyTail.nextReady = channel
	}
	q.readyTail = channel
	q.readyChannels++
	q.signalReady()
}

func (q *orderedPlanQueue) signalReady() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// dequeue drains runnable ownership after admission closes. When only active
// Channels remain, their owning workers complete and drain their queued tails.
func (q *orderedPlanQueue) dequeue(stopReady <-chan struct{}) (onlinedelivery.RecipientDeliveryPlan, bool) {
	for {
		if plan, ok := q.pop(); ok {
			return plan, true
		}
		select {
		case <-q.ready:
		case <-stopReady:
			return q.pop()
		}
	}
}

func (q *orderedPlanQueue) pop() (onlinedelivery.RecipientDeliveryPlan, bool) {
	q.mu.Lock()
	channel := q.readyHead
	if channel == nil {
		q.mu.Unlock()
		return onlinedelivery.RecipientDeliveryPlan{}, false
	}
	q.readyHead = channel.nextReady
	channel.nextReady = nil
	q.readyChannels--
	if q.readyHead == nil {
		q.readyTail = nil
	} else {
		q.signalReady()
	}
	channel.active = true
	q.activeChannels++
	nodeIndex := channel.head
	node := &q.nodes[nodeIndex]
	plan := node.plan
	channel.head = node.next
	if channel.head == noPlanQueueNode {
		channel.tail = noPlanQueueNode
	}
	node.plan = onlinedelivery.RecipientDeliveryPlan{}
	node.next = q.freeHead
	q.freeHead = nodeIndex
	q.used--
	q.depth.Add(-1)
	q.notifySpaceLocked()
	q.mu.Unlock()
	return plan, true
}

// complete releases exact Channel execution ownership even after a plan
// failed or panicked, preserving FIFO without stranding its later pages.
func (q *orderedPlanQueue) complete(plan onlinedelivery.RecipientDeliveryPlan) {
	_ = q.completeWithNeededWorkers(plan)
}

func (q *orderedPlanQueue) completeWithNeededWorkers(plan onlinedelivery.RecipientDeliveryPlan) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	key := planChannel(plan)
	channel := q.channels[key]
	channel.active = false
	q.activeChannels--
	if channel.head == noPlanQueueNode {
		delete(q.channels, key)
		if q.freeChannelCount < q.maxFreeChannels {
			channel.key = planChannelKey{}
			channel.nextReady = q.freeChannels
			q.freeChannels = channel
			q.freeChannelCount++
		}
	} else {
		q.appendReady(channel)
	}
	return q.activeChannels + q.readyChannels
}

func (q *orderedPlanQueue) Depth() int {
	if q == nil {
		return 0
	}
	return int(q.depth.Load())
}

func (q *orderedPlanQueue) Capacity() int {
	if q == nil {
		return 0
	}
	return q.capacity
}
