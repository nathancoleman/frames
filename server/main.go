// Command server is the Frames cloud server: the iOS app manages albums and
// frames through it, and the frames poll it for what to show.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nathancoleman/frames/server/internal/apns"
	"github.com/nathancoleman/frames/server/internal/apple"
	"github.com/nathancoleman/frames/server/internal/photos"
	"github.com/nathancoleman/frames/server/internal/server"
	"github.com/nathancoleman/frames/server/internal/store"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	data := env("FRAMES_DATA", "./data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	st, err := store.Open(ctx, filepath.Join(data, "frames.db"))
	if err != nil {
		return err
	}
	defer st.Close()

	ph, err := photos.New(filepath.Join(data, "photos"))
	if err != nil {
		return err
	}

	var subs []string
	for sub := range strings.SplitSeq(os.Getenv("FRAMES_ALLOWED_APPLE_SUBS"), ",") {
		if sub = strings.TrimSpace(sub); sub != "" {
			subs = append(subs, sub)
		}
	}

	pusher, err := newPusher()
	if err != nil {
		return err
	}

	dev := os.Getenv("FRAMES_DEV") == "1"
	if dev {
		log.Printf("FRAMES_DEV=1: POST /api/auth/dev signs anyone in without Apple. Never use this in production.")
	}
	if len(subs) == 0 {
		log.Printf("FRAMES_ALLOWED_APPLE_SUBS is empty, so nobody can sign in with Apple")
	}

	srv := server.New(st, ph, server.Config{
		Dev:         dev,
		AllowedSubs: subs,
		Verifier:    apple.NewVerifier(env("FRAMES_APPLE_AUDIENCE", "com.nathancoleman.frames")),
		Pusher:      pusher,
		ReleasesDir: filepath.Join(data, "releases"),
	})

	httpServer := &http.Server{
		Addr:              env("FRAMES_ADDR", ":8080"),
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		// Long enough for a 20 MB upload on a slow phone connection, and for
		// a 45-second long poll.
		ReadTimeout:  2 * time.Minute,
		WriteTimeout: 2 * time.Minute,
		IdleTimeout:  2 * time.Minute,
	}

	go srv.Run(ctx)

	stopped := make(chan error, 1)
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		stopped <- httpServer.Shutdown(shutdownCtx)
	}()

	log.Printf("listening on %s", httpServer.Addr)
	if err := httpServer.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-stopped
}

// newPusher uses APNs when its key is set, and otherwise only logs pushes.
func newPusher() (apns.Pusher, error) {
	key := os.Getenv("APNS_KEY_P8")
	if key == "" {
		log.Printf("APNS_KEY_P8 isn't set, so pushes are only logged")
		return apns.LogPusher{}, nil
	}
	// An env file holds one line per variable, so the PEM's line breaks may
	// be written as \n.
	if !strings.Contains(key, "\n") {
		key = strings.ReplaceAll(key, `\n`, "\n")
	}
	return apns.NewClient(key, os.Getenv("APNS_KEY_ID"), env("APNS_TEAM_ID", "J3GLV5WWSZ"),
		env("APNS_TOPIC", "com.nathancoleman.frames"))
}
