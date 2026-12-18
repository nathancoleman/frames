package server

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/nathancoleman/frames/server/internal/apns"
	"github.com/nathancoleman/frames/server/internal/store"
)

// touchedBodies are the push bodies for each touched detail.
var touchedBodies = map[string]string{
	"previous": "Someone went back a photo.",
	"next":     "Someone skipped to the next photo.",
	"wake":     "Someone woke it up.",
	"tap":      "Someone tapped the screen.",
}

func pushText(name, kind, detail string) (title, body string) {
	if name == "" {
		name = "Your frame"
	}
	switch kind {
	case "touched":
		b, ok := touchedBodies[detail]
		if !ok {
			b = "Someone touched it."
		}
		return name + " was touched", b
	case "moved":
		return name + " was picked up", "Someone moved it."
	case "offline":
		return name + " is offline", "It hasn't checked in for 5 minutes."
	case "guest":
		return "New photo on " + name, detail + " added a photo. It's showing now."
	}
	return name, ""
}

// pushEvent pushes a touched or moved event, at most once a minute for each
// frame and kind.
func (s *Server) pushEvent(ctx context.Context, frameID, kind, detail string) {
	key := frameID + "/" + kind
	now := s.cfg.Now()
	s.pushMu.Lock()
	if last, ok := s.lastPush[key]; ok && now.Sub(last) < PushInterval {
		s.pushMu.Unlock()
		return
	}
	for k, t := range s.lastPush {
		if now.Sub(t) >= PushInterval {
			delete(s.lastPush, k)
		}
	}
	s.lastPush[key] = now
	s.pushMu.Unlock()

	f, err := s.store.FrameByID(ctx, frameID)
	if err != nil {
		log.Printf("push %s: %v", kind, err)
		return
	}
	s.push(f, kind, detail)
}

// push sends a notification to every device of the frame's household whose
// user wants this kind. It doesn't wait for APNs.
func (s *Server) push(f store.Frame, kind, detail string) {
	if f.HouseholdID == "" {
		return
	}

	title, body := pushText(f.Name, kind, detail)
	n := apns.Notification{Title: title, Body: body, FrameID: f.ID}
	if f.Current != nil {
		n.PhotoID = f.Current.PhotoID
	}

	s.pushes.Add(1)
	go func() {
		defer s.pushes.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		devices, err := s.store.PushTargets(ctx, f.HouseholdID, kind)
		if err != nil {
			log.Printf("push %s: %v", kind, err)
			return
		}
		log.Printf("push %s for frame %s to %d devices", kind, f.ID, len(devices))
		for _, d := range devices {
			err := s.cfg.Pusher.Push(ctx, apns.Device{Token: d.Token, Environment: d.Environment}, n)
			if errors.Is(err, apns.ErrBadDevice) {
				if err := s.store.ForgetDevice(ctx, d.Token); err != nil {
					log.Printf("forget device: %v", err)
				}
				continue
			}
			if err != nil {
				log.Printf("push %s: %v", kind, err)
			}
		}
	}()
}

// CheckOffline marks frames that haven't checked in for 5 minutes offline and
// pushes once for each.
func (s *Server) CheckOffline(ctx context.Context) error {
	frames, err := s.store.MarkOffline(ctx, s.cfg.Now().Add(-OfflineAfter))
	if err != nil {
		return err
	}
	for _, f := range frames {
		s.push(f, "offline", "")
	}
	return s.store.Cleanup(ctx)
}
