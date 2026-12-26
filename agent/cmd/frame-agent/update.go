package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nathancoleman/frames/agent/internal/api"
	"github.com/nathancoleman/frames/agent/internal/update"
)

// build is the release number (git rev-list --count), set by the Makefile; updates only go up.
var build = "0"

// checkEvery is how often a frame asks the server for a newer build.
const checkEvery = 30 * time.Minute

func buildNumber() int { n, _ := strconv.Atoi(build); return n }

// selfUpdate checks the server for a newer signed build 10 minutes after start and every
// 30 minutes. A build that verifies is staged next to the binary and installed when quiet() says
// nobody's watching: the old binary is kept as .prev (boot.sh goes back to it if the new one
// keeps crashing) and the agent stops, for boot.sh to start the new one.
func selfUpdate(ctx context.Context, c *api.Client, quiet func() bool, restart func(), logf func(string, ...any)) {
	have := buildNumber()
	if have == 0 {
		logf("update: this build has no number; not updating")
		return
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		logf("update: %v", err)
		return
	}
	wait := 10 * time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = checkEvery
		rel, err := c.CheckUpdate(ctx, have)
		if err != nil {
			logf("update: %v", err)
			wait = checkEvery
			continue
		}
		if rel == nil {
			continue
		}
		data, err := c.FetchUpdate(ctx)
		if err == nil {
			err = update.Verify(update.PublicKey, *rel, data, have)
		}
		if err != nil {
			logf("update: build %d refused: %v", rel.Build, err)
			wait = checkEvery
			continue
		}
		staged := exe + ".new"
		if err := writeSync(staged, data); err != nil {
			logf("update: %v", err)
			wait = checkEvery
			continue
		}
		logf("update: build %d (%s) verified; installing when the frame is quiet", rel.Build, rel.Version)
		for !quiet() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
		if err := os.Rename(exe, exe+".prev"); err != nil {
			logf("update: %v", err)
			continue
		}
		if err := os.Rename(staged, exe); err != nil {
			os.Rename(exe+".prev", exe)
			logf("update: %v", err)
			continue
		}
		logf("update: installed build %d; restarting", rel.Build)
		restart()
		return
	}
}

func writeSync(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
