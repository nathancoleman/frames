package events

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCapAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.json")
	q := Open(path, 200)
	at := time.Unix(1700000000, 0)
	for i := 0; i < 250; i++ {
		q.Add(New("touched", "next", fmt.Sprint(i), at))
	}
	if q.Len() != 200 || q.Snapshot()[0].PhotoID != "50" {
		t.Fatalf("len %d first %s", q.Len(), q.Snapshot()[0].PhotoID)
	}
	// Offline: the flush fails and the queue lands on disk.
	if err := q.Flush(func([]Event) error { return errors.New("offline") }); err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("not saved", err)
	}
	// After a reboot the events are still there, still capped.
	q2 := Open(path, 100)
	if q2.Len() != 100 || q2.Snapshot()[0].PhotoID != "150" {
		t.Fatalf("reloaded len %d", q2.Len())
	}
	if q2.Snapshot()[0].At != "2023-11-14T22:13:20Z" {
		t.Fatal(q2.Snapshot()[0].At)
	}
	// Online: batches of 50, file removed.
	var batches []int
	if err := q2.Flush(func(b []Event) error { batches = append(batches, len(b)); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 || batches[0] != 50 || q2.Len() != 0 {
		t.Fatalf("batches %v len %d", batches, q2.Len())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file left after flush")
	}
}

func TestPartialFailure(t *testing.T) {
	q := Open(filepath.Join(t.TempDir(), "e.json"), 200)
	q.Batch = 2
	for i := 0; i < 5; i++ {
		q.Add(New("moved", "", "", time.Now()))
	}
	calls := 0
	err := q.Flush(func(b []Event) error {
		calls++
		if calls == 2 {
			return errors.New("dropped")
		}
		return nil
	})
	if err == nil || q.Len() != 3 {
		t.Fatalf("err %v len %d", err, q.Len())
	}
}
