package tasks

import "sync"

// Event types published on the task event stream.
const (
	EventSnapshot = "snapshot"
	EventTask     = "task"
	EventStep     = "step"
	EventLog      = "log"
)

// Event is one SSE event. IDs are monotonically increasing across the broker
// so Last-Event-ID can be used for resumption.
type Event struct {
	ID     int64  `json:"id"`
	Type   string `json:"type"`
	TaskID string `json:"taskId"`
	Data   any    `json:"data"`
}

// Subscription is one live task event stream.
type Subscription struct {
	C      <-chan Event
	cancel func()
}

// Close releases the subscription.
func (s *Subscription) Close() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

type subscriber struct {
	id int64
	ch chan Event
}

type broker struct {
	mu      sync.Mutex
	nextID  int64
	nextSub int64
	subs    map[string]map[int64]*subscriber
	history map[string][]Event
	limit   int
}

func newBroker(historyLimit int) *broker {
	if historyLimit <= 0 {
		historyLimit = 256
	}
	return &broker{
		subs:    map[string]map[int64]*subscriber{},
		history: map[string][]Event{},
		limit:   historyLimit,
	}
}

// NextID reserves a new event id.
func (b *broker) NextID() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	return b.nextID
}

func (b *broker) publish(event Event) Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	if event.ID == 0 {
		b.nextID++
		event.ID = b.nextID
	}
	history := append(b.history[event.TaskID], event)
	if len(history) > b.limit {
		history = history[len(history)-b.limit:]
	}
	b.history[event.TaskID] = history
	for _, sub := range b.subs[event.TaskID] {
		select {
		case sub.ch <- event:
		default:
			// Slow consumer: drop this event rather than blocking the task
			// engine. The next snapshot/reconnect fills the gap.
		}
	}
	return event
}

func (b *broker) subscribe(taskID string, after int64) ([]Event, *Subscription) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := make(chan Event, 256)
	b.nextSub++
	id := b.nextSub
	if b.subs[taskID] == nil {
		b.subs[taskID] = map[int64]*subscriber{}
	}
	b.subs[taskID][id] = &subscriber{id: id, ch: ch}

	var replay []Event
	for _, event := range b.history[taskID] {
		if event.ID > after {
			replay = append(replay, event)
		}
	}
	sub := &Subscription{C: ch}
	sub.cancel = func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if subscribers, ok := b.subs[taskID]; ok {
			if current, ok := subscribers[id]; ok {
				delete(subscribers, id)
				close(current.ch)
			}
			if len(subscribers) == 0 {
				delete(b.subs, taskID)
			}
		}
	}
	return replay, sub
}

// historyAfter returns buffered events newer than id.
func (b *broker) historyAfter(taskID string, id int64) []Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	var replay []Event
	for _, event := range b.history[taskID] {
		if event.ID > id {
			replay = append(replay, event)
		}
	}
	return replay
}
