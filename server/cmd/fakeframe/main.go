// Command fakeframe acts as a frame against a Frames server, for trying the
// app without hardware. It says hello, prints its claim key, long-polls its
// state, logs and completes commands, and reports a touch each time you press
// Enter (type m then Enter for "moved").
//
//	go run ./cmd/fakeframe -server http://localhost:8080
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"time"
)

type identity struct {
	FrameID  string `json:"frameId"`
	Secret   string `json:"secret"`
	ClaimKey string `json:"claimKey"`
}

type state struct {
	Rev             int64           `json:"rev"`
	Claimed         bool            `json:"claimed"`
	Name            string          `json:"name"`
	Orientation     string          `json:"orientation"`
	IntervalSeconds int             `json:"intervalSeconds"`
	NightOff        json.RawMessage `json:"nightOff"`
	Awake           bool            `json:"awake"`
	Playlist        []struct {
		PhotoID string `json:"photoId"`
		AlbumID string `json:"albumId"`
	} `json:"playlist"`
	Commands []struct {
		ID      string  `json:"id"`
		Action  string  `json:"action"`
		PhotoID *string `json:"photoId"`
	} `json:"commands"`
}

type frame struct {
	server string
	id     identity
	client *http.Client

	mu      sync.Mutex
	current string
	st      state
	done    map[string]bool
}

func main() {
	server := flag.String("server", "http://localhost:8080", "Frames server address")
	idFile := flag.String("identity", "fakeframe.json", "file that keeps this frame's id, secret and claim key")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	id, err := loadIdentity(*idFile)
	if err != nil {
		log.Fatal(err)
	}
	f := &frame{server: strings.TrimRight(*server, "/"), id: id, client: &http.Client{Timeout: 70 * time.Second},
		done: map[string]bool{}}

	claimed, err := f.hello(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("frame id:  %s\nclaim key: %s\nclaimed:   %v\n", id.FrameID, id.ClaimKey, claimed)
	fmt.Printf("setup URL: frames://setup?id=%s&ssid=Frame-FAKE&pass=none&key=%s\n", id.FrameID, id.ClaimKey)
	fmt.Println("Press Enter to report a touch, or m and Enter for a pick-up.")

	go f.readKeys(ctx)
	f.poll(ctx)
}

func loadIdentity(path string) (identity, error) {
	var id identity
	data, err := os.ReadFile(path)
	if err == nil {
		return id, json.Unmarshal(data, &id)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return id, err
	}

	b := make([]byte, 4)
	rand.Read(b)
	secret := make([]byte, 32)
	rand.Read(secret)
	key := make([]byte, 16)
	rand.Read(key)
	id = identity{
		FrameID:  "fake-" + hex.EncodeToString(b),
		Secret:   hex.EncodeToString(secret),
		ClaimKey: base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(key),
	}
	data, _ = json.MarshalIndent(id, "", "  ")
	return id, os.WriteFile(path, data, 0o600)
}

func (f *frame) call(ctx context.Context, method, path string, body, out any) error {
	var r io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		r = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, f.server+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Frame "+f.id.FrameID+"."+f.id.Secret)

	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (f *frame) hello(ctx context.Context) (bool, error) {
	sum := sha256.Sum256([]byte(f.id.ClaimKey))
	var out struct {
		Claimed bool `json:"claimed"`
	}
	err := f.call(ctx, "POST", "/frame/v1/hello", map[string]any{
		"frameId": f.id.FrameID, "secret": f.id.Secret, "claimKeyHash": hex.EncodeToString(sum[:]),
		"model": "fakeframe", "screen": map[string]int{"width": 1280, "height": 800},
		"version": "dev", "hasMotionSensor": true,
	}, &out)
	return out.Claimed, err
}

func (f *frame) poll(ctx context.Context) {
	rev := int64(-1)
	for ctx.Err() == nil {
		var st state
		if err := f.call(ctx, "GET", fmt.Sprintf("/frame/v1/state?rev=%d", rev), nil, &st); err != nil {
			if ctx.Err() == nil {
				log.Printf("state: %v (retrying in 5 s)", err)
				time.Sleep(5 * time.Second)
			}
			continue
		}
		if st.Rev != rev {
			log.Printf("rev %d: claimed=%v name=%q orientation=%s every %ds awake=%v nightOff=%s photos=%d",
				st.Rev, st.Claimed, st.Name, st.Orientation, st.IntervalSeconds, st.Awake, nightOff(st.NightOff), len(st.Playlist))
		}
		rev = st.Rev
		f.mu.Lock()
		f.st = st
		f.mu.Unlock()
		f.runCommands(ctx, st)
	}
}

func nightOff(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "null"
	}
	return string(raw)
}

func (f *frame) runCommands(ctx context.Context, st state) {
	for _, c := range st.Commands {
		f.mu.Lock()
		seen := f.done[c.ID]
		f.done[c.ID] = true
		f.mu.Unlock()
		if seen {
			continue
		}

		photo := ""
		if c.PhotoID != nil {
			photo = *c.PhotoID
		}
		log.Printf("command %s %s", c.Action, photo)
		switch c.Action {
		case "next":
			f.step(ctx, st, 1)
		case "previous":
			f.step(ctx, st, -1)
		case "show":
			f.show(ctx, photo)
		case "sleep":
			f.event(ctx, "slept", "")
		case "wake":
			f.event(ctx, "woke", "")
		}
		if err := f.call(ctx, "POST", "/frame/v1/commands/"+c.ID+"/done", nil, nil); err != nil {
			log.Printf("done: %v", err)
		}
	}
}

func (f *frame) step(ctx context.Context, st state, by int) {
	if len(st.Playlist) == 0 {
		return
	}
	f.mu.Lock()
	i := 0
	for j, p := range st.Playlist {
		if p.PhotoID == f.current {
			i = (j + by + len(st.Playlist)) % len(st.Playlist)
		}
	}
	f.mu.Unlock()
	f.show(ctx, st.Playlist[i].PhotoID)
}

func (f *frame) show(ctx context.Context, photoID string) {
	f.mu.Lock()
	f.current = photoID
	f.mu.Unlock()
	f.eventWith(ctx, map[string]string{"kind": "showing", "photoId": photoID})
}

func (f *frame) event(ctx context.Context, kind, detail string) {
	f.eventWith(ctx, map[string]string{"kind": kind, "detail": detail})
}

func (f *frame) eventWith(ctx context.Context, e map[string]string) {
	e["at"] = time.Now().UTC().Format(time.RFC3339)
	if err := f.call(ctx, "POST", "/frame/v1/events", map[string]any{"events": []map[string]string{e}}, nil); err != nil {
		log.Printf("event: %v", err)
		return
	}
	log.Printf("sent event %s %s%s", e["kind"], e["detail"], e["photoId"])
}

func (f *frame) readKeys(ctx context.Context) {
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		if strings.TrimSpace(in.Text()) == "m" {
			f.event(ctx, "moved", "")
		} else {
			f.event(ctx, "touched", "tap")
		}
	}
}
