// Package events queues frame events for the server, keeping them on disk while offline.
package events

import (
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/nathancoleman/frames/agent/internal/store"
)

// Event is one entry of POST /frame/v1/events.
type Event struct {
	Kind    string `json:"kind"`
	At      string `json:"at"`
	Detail  string `json:"detail,omitempty"`
	PhotoID string `json:"photoId,omitempty"`
}

func New(kind, detail, photoID string, at time.Time) Event {
	return Event{Kind: kind, At: at.UTC().Format(time.RFC3339), Detail: detail, PhotoID: photoID}
}

// Queue holds at most Cap events, dropping the oldest.
type Queue struct {
	Cap   int
	Batch int
	path  string

	mu     sync.Mutex
	events []Event
	notify chan struct{}
}

// Open loads any events left on disk at path.
func Open(path string, cap int) *Queue {
	q := &Queue{Cap: cap, Batch: 50, path: path, notify: make(chan struct{}, 1)}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &q.events)
		q.trimLocked()
	}
	return q
}

func (q *Queue) trimLocked() {
	if over := len(q.events) - q.Cap; over > 0 {
		q.events = append([]Event(nil), q.events[over:]...)
	}
}

// Notify fires when an event is added.
func (q *Queue) Notify() <-chan struct{} { return q.notify }

func (q *Queue) Add(e Event) {
	q.mu.Lock()
	q.events = append(q.events, e)
	q.trimLocked()
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.events)
}

// Snapshot returns a copy of the queue.
func (q *Queue) Snapshot() []Event {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]Event(nil), q.events...)
}

// Flush sends batches with post until the queue is empty or post fails. On failure the
// remainder is saved to disk; on success the file is removed.
func (q *Queue) Flush(post func([]Event) error) error {
	for {
		q.mu.Lock()
		n := min(len(q.events), q.Batch)
		batch := append([]Event(nil), q.events[:n]...)
		q.mu.Unlock()
		if n == 0 {
			return q.Save()
		}
		if err := post(batch); err != nil {
			q.Save()
			return err
		}
		q.mu.Lock()
		// Drop what was sent. If the cap pushed some out meanwhile, drop only what's left of it.
		drop := 0
		for drop < n && drop < len(q.events) && q.events[drop] == batch[drop] {
			drop++
		}
		q.events = append([]Event(nil), q.events[drop:]...)
		q.mu.Unlock()
	}
}

// Save writes the queue to disk, or removes the file when empty.
func (q *Queue) Save() error {
	q.mu.Lock()
	evs := append([]Event(nil), q.events...)
	q.mu.Unlock()
	if len(evs) == 0 {
		err := os.Remove(q.path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	b, err := json.Marshal(evs)
	if err != nil {
		return err
	}
	return store.WriteAtomic(q.path, b, 0o600)
}
