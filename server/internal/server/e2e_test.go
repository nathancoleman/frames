package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nathancoleman/frames/server/internal/apple/appletest"
	"github.com/nathancoleman/frames/server/internal/store"
)

// TestEndToEnd plays both the app and a frame.
func TestEndToEnd(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Dev = false })

	// App: sign in with Apple and register for pushes.
	r := h.do("POST", "/api/auth/apple", "", map[string]string{
		"identityToken": h.issuer.Token(appletest.Claims{Sub: "nathan-sub", Email: "n@example.com"}), "name": "Nathan"})
	require.Equal(t, http.StatusOK, r.status, string(r.body))
	var signIn signInResponse
	r.decode(t, &signIn)
	app := "Bearer " + signIn.Token
	phone := strings.Repeat("0f", 32)
	require.Equal(t, http.StatusNoContent, h.do("POST", "/api/devices", app,
		map[string]string{"apnsToken": phone, "environment": "sandbox"}).status)

	// Frame: first boot.
	frame := newTestFrame()
	require.Equal(t, http.StatusOK, h.hello(frame, true).status)
	st := h.state(frame, -1)
	assert.False(t, st.Claimed)

	// The frame waits for its state to change while the app claims it.
	next := make(chan store.FrameState, 1)
	go func() { next <- h.state(frame, st.Rev) }()

	r = h.do("POST", "/api/frames/claim", app, map[string]string{
		"frameId": frame.id, "claimKey": frame.claimKey, "name": "Living Room", "orientation": "auto"})
	require.Equal(t, http.StatusCreated, r.status, string(r.body))
	st = <-next
	assert.True(t, st.Claimed)
	assert.Equal(t, "Living Room", st.Name)
	assert.Equal(t, "auto", st.Orientation)

	// App: make an album, put it on the frame and upload a photo.
	album := h.album(signedIn{auth: app}, "Summer", "upload", "")
	r = h.do("PATCH", "/api/frames/"+frame.id, app, map[string]any{"albumIds": []string{album.ID}})
	require.Equal(t, http.StatusOK, r.status)
	photo, status := h.upload(signedIn{auth: app}, album.ID, testJPEG(t, 640, 480),
		"X-Photo-Id", "9F1C0B8E-0000-4000-8000-000000000001", "X-Taken-At", "2025-07-04T18:00:00Z",
		"X-Caption", "Fourth%20of%20July%20%F0%9F%8E%86", "X-Location", "Pismo%20Beach%2C%20California")
	require.Equal(t, http.StatusCreated, status)

	// Frame: the photo is in its playlist, and it can fetch it at its size.
	st = h.state(frame, st.Rev)
	caption, location := "Fourth of July 🎆", "Pismo Beach, California"
	require.Equal(t, []store.PlaylistItem{{PhotoID: photo.ID, AlbumID: album.ID, Caption: &caption,
		Location: &location, CaptionPosition: "bottomLeft", Width: 640, Height: 480, Fit: "auto"}}, st.Playlist)
	assert.True(t, st.ShowCaptions)
	assert.True(t, st.ShowLocation)
	r = h.do("GET", "/frame/v1/photos/"+photo.ID+"?w=1280&h=800&fit=fill", frame.auth(), nil)
	require.Equal(t, http.StatusOK, r.status)
	assert.Equal(t, "image/jpeg", r.header.Get("Content-Type"))
	r = h.do("POST", "/frame/v1/events", frame.auth(), map[string]any{"events": []map[string]string{
		{"kind": "showing", "at": h.clock.Now().Format(time.RFC3339), "photoId": photo.ID}}})
	require.Equal(t, http.StatusNoContent, r.status)

	// App: the frame shows that photo. Send it a command.
	var fr store.Frame
	h.do("GET", "/api/frames/"+frame.id, app, nil).decode(t, &fr)
	require.NotNil(t, fr.Current)
	assert.Equal(t, store.Current{PhotoID: photo.ID, AlbumID: album.ID}, *fr.Current)
	assert.True(t, fr.HasMotionSensor)

	go func() { next <- h.state(frame, st.Rev) }()
	require.Equal(t, http.StatusAccepted, h.do("POST", "/api/frames/"+frame.id+"/commands", app,
		map[string]string{"action": "previous"}).status)
	st = <-next
	require.Len(t, st.Commands, 1)
	assert.Equal(t, "previous", st.Commands[0].Action)

	// Frame: do it, mark it done, and report the touch that caused nothing
	// else.
	require.Equal(t, http.StatusNoContent, h.do("POST", "/frame/v1/commands/"+st.Commands[0].ID+"/done", frame.auth(), nil).status)
	assert.Empty(t, h.state(frame, -1).Commands)
	r = h.do("POST", "/frame/v1/events", frame.auth(), map[string]any{"events": []map[string]string{
		{"kind": "touched", "at": h.clock.Now().Format(time.RFC3339), "detail": "tap"}}})
	require.Equal(t, http.StatusNoContent, r.status)
	h.srv.WaitForPushes()

	// The push went to the phone, with what the notification extension needs.
	pushes := h.pusher.take()
	require.Len(t, pushes, 1)
	assert.Equal(t, phone, pushes[0].Device.Token)
	assert.Equal(t, "Living Room was touched", pushes[0].Title)
	assert.Equal(t, "Someone tapped the screen.", pushes[0].Body)
	assert.Equal(t, frame.id, pushes[0].FrameID)
	assert.Equal(t, photo.ID, pushes[0].PhotoID)

	// App: the events, newest first.
	var events struct{ Events []store.Event }
	h.do("GET", "/api/frames/"+frame.id+"/events?limit=5", app, nil).decode(t, &events)
	require.Len(t, events.Events, 2)
	assert.Equal(t, "touched", events.Events[0].Kind)
	assert.Equal(t, "tap", events.Events[0].Detail)
	assert.Equal(t, "showing", events.Events[1].Kind)
}
