package proxy

import (
	"sync"

	"github.com/0xMoonrise/http-history/internal/history"
)

// Event is what the proxy reports to the UI.
type Event struct {
	Entry *history.Entry
	Err   string
}

// Queue is an unbounded event queue: the proxy must keep serving while the UI
// is suspended by an external editor.
type Queue struct {
	mu    sync.Mutex
	items []Event
	ready chan struct{}
}

// NewQueue returns an empty queue.
func NewQueue() *Queue { return &Queue{ready: make(chan struct{}, 1)} }

func (q *Queue) push(ev Event) {
	q.mu.Lock()
	q.items = append(q.items, ev)
	q.mu.Unlock()
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// Take blocks until there are events.
func (q *Queue) Take() []Event {
	<-q.ready
	return q.Drain()
}

// Drain returns the queued events without blocking.
func (q *Queue) Drain() []Event {
	q.mu.Lock()
	defer q.mu.Unlock()
	items := q.items
	q.items = nil
	return items
}
