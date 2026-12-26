package server

import (
	"bytes"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nathancoleman/frames/server/internal/apple/appletest"
	"github.com/nathancoleman/frames/server/internal/store"
)

func TestUp(t *testing.T) {
	h := newHarness(t)
	assert.Equal(t, http.StatusOK, h.do("GET", "/up", "", nil).status)
}

func TestSignInWithApple(t *testing.T) {
	h := newHarness(t)
	signIn := func(token, name string) resp {
		return h.do("POST", "/api/auth/apple", "", map[string]string{"identityToken": token, "name": name})
	}

	r := signIn(h.issuer.Token(appletest.Claims{Sub: "nathan-sub", Email: "nathan@example.com"}), "Nathan")
	require.Equal(t, http.StatusOK, r.status, string(r.body))
	var nathan signInResponse
	r.decode(t, &nathan)
	assert.Equal(t, "Nathan", nathan.User.Name)
	assert.Equal(t, "nathan@example.com", nathan.User.Email)
	assert.Equal(t, store.DefaultHouseholdName, nathan.Household.Name)
	assert.Len(t, nathan.Token, 43, "32 random bytes")

	// The session works, and only its hash is stored.
	me := h.do("GET", "/api/me", "Bearer "+nathan.Token, nil)
	require.Equal(t, http.StatusOK, me.status)
	assert.JSONEq(t, `{"user":{"id":"`+nathan.User.ID+`","name":"Nathan","email":"nathan@example.com"},
		"household":{"id":"`+nathan.Household.ID+`","name":"Home"},
		"notify":{"touched":true,"moved":true,"offline":true}}`, string(me.body))
	_, err := h.store.SessionUser(t.Context(), nathan.Token)
	assert.ErrorIs(t, err, store.ErrNotFound)

	// Apple sends the name only the first time; it's kept.
	r = signIn(h.issuer.Token(appletest.Claims{Sub: "nathan-sub"}), "")
	require.Equal(t, http.StatusOK, r.status)
	var again signInResponse
	r.decode(t, &again)
	assert.Equal(t, nathan.User.ID, again.User.ID)
	assert.Equal(t, "Nathan", again.User.Name)
	assert.NotEqual(t, nathan.Token, again.Token)

	// Everyone allowed shares the household.
	r = signIn(h.issuer.Token(appletest.Claims{Sub: "katherine-sub"}), "Katherine")
	require.Equal(t, http.StatusOK, r.status)
	var katherine signInResponse
	r.decode(t, &katherine)
	assert.Equal(t, nathan.Household.ID, katherine.Household.ID)
	assert.NotEqual(t, nathan.User.ID, katherine.User.ID)

	r = signIn(h.issuer.Token(appletest.Claims{Sub: "nathan-sub", Aud: "com.example.other"}), "")
	assert.Equal(t, http.StatusUnauthorized, r.status)
	r = signIn(h.issuer.Token(appletest.Claims{Sub: "nathan-sub", Exp: time.Now().Add(-time.Second)}), "")
	assert.Equal(t, http.StatusUnauthorized, r.status)
	r = signIn(h.issuer.Token(appletest.Claims{Sub: "someone-else"}), "Eve")
	assert.Equal(t, http.StatusForbidden, r.status)
	assert.Equal(t, "this Apple account isn't allowed to use Frames", r.errorMessage())
}

func TestDevSignInNeedsFramesDev(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.Dev = false })
	r := h.do("POST", "/api/auth/dev", "", map[string]string{"sub": "nathan-sub", "name": "Nathan"})
	assert.Equal(t, http.StatusNotFound, r.status)

	// With FRAMES_DEV it works.
	dev := newHarness(t)
	u := dev.signIn("anyone", "Anyone")
	assert.Equal(t, http.StatusOK, dev.do("GET", "/api/me", u.auth, nil).status)
}

func TestAuthRequired(t *testing.T) {
	h := newHarness(t)
	for _, path := range []string{"/api/me", "/api/frames", "/api/albums"} {
		assert.Equal(t, http.StatusUnauthorized, h.do("GET", path, "", nil).status)
		assert.Equal(t, http.StatusUnauthorized, h.do("GET", path, "Bearer made-up", nil).status)
	}
	r := h.do("GET", "/api/nothing", "", nil)
	assert.Equal(t, http.StatusNotFound, r.status)
	assert.Equal(t, "not found", r.errorMessage())
}

func TestNotifySettingsAndSignOut(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")

	r := h.do("PATCH", "/api/me", u.auth, map[string]any{"notify": map[string]bool{"touched": false}})
	require.Equal(t, http.StatusOK, r.status)
	var me meResponse
	r.decode(t, &me)
	assert.Equal(t, store.Notify{Touched: false, Moved: true, Offline: true}, me.Notify)

	token := strings.Repeat("ab", 32)
	r = h.do("POST", "/api/devices", u.auth, map[string]string{"apnsToken": token, "environment": "sandbox"})
	require.Equal(t, http.StatusNoContent, r.status)
	r = h.do("POST", "/api/devices", u.auth, map[string]string{"apnsToken": "not hex", "environment": "sandbox"})
	assert.Equal(t, http.StatusBadRequest, r.status)

	devices, err := h.store.PushTargets(t.Context(), u.household.ID, "moved")
	require.NoError(t, err)
	assert.Len(t, devices, 1)
	devices, err = h.store.PushTargets(t.Context(), u.household.ID, "touched")
	require.NoError(t, err)
	assert.Empty(t, devices)

	require.Equal(t, http.StatusNoContent, h.do("POST", "/api/auth/signout", u.auth, nil).status)
	assert.Equal(t, http.StatusUnauthorized, h.do("GET", "/api/me", u.auth, nil).status)
	// Signing out stops that phone's notifications.
	devices, err = h.store.PushTargets(t.Context(), u.household.ID, "moved")
	require.NoError(t, err)
	assert.Empty(t, devices)
}

func TestHouseholdScoping(t *testing.T) {
	h := newHarness(t)
	nathan := h.signIn("nathan-sub", "Nathan")
	stranger := h.stranger()

	f := h.claimedFrame(nathan, "Hall")
	a := h.album(nathan, "Trips", "upload", "")
	p, _ := h.upload(nathan, a.ID, testJPEG(t, 64, 48))

	for _, req := range []struct{ method, path string }{
		{"GET", "/api/frames/" + f.id},
		{"GET", "/api/frames/" + f.id + "/events"},
		{"DELETE", "/api/frames/" + f.id},
		{"GET", "/api/albums/" + a.ID + "/photos"},
		{"DELETE", "/api/albums/" + a.ID},
		{"GET", "/api/photos/" + p.ID},
		{"DELETE", "/api/photos/" + p.ID},
	} {
		r := h.do(req.method, req.path, stranger.auth, nil)
		assert.Equal(t, http.StatusNotFound, r.status, req.method+" "+req.path)
	}
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"PATCH", "/api/frames/" + f.id, map[string]string{"name": "Mine"}},
		{"POST", "/api/frames/" + f.id + "/commands", map[string]string{"action": "next"}},
		{"PATCH", "/api/albums/" + a.ID, map[string]string{"name": "Mine"}},
		{"POST", "/api/albums/" + a.ID + "/sync", map[string]any{"sourceIds": []string{}}},
	} {
		r := h.do(req.method, req.path, stranger.auth, req.body)
		assert.Equal(t, http.StatusNotFound, r.status, req.method+" "+req.path)
	}
	r := h.do("POST", "/api/albums/"+a.ID+"/photos", stranger.auth, testJPEG(t, 64, 48))
	assert.Equal(t, http.StatusNotFound, r.status)

	// Their own album can't be put on, or shown on, someone else's frame.
	theirs := h.album(stranger, "Theirs", "upload", "")
	theirPhoto, _ := h.upload(stranger, theirs.ID, testJPEG(t, 64, 48))
	r = h.do("PATCH", "/api/frames/"+f.id, nathan.auth, map[string]any{"albumIds": []string{theirs.ID}})
	assert.Equal(t, http.StatusBadRequest, r.status)
	r = h.do("POST", "/api/frames/"+f.id+"/commands", nathan.auth, map[string]string{"action": "show", "photoId": theirPhoto.ID})
	assert.Equal(t, http.StatusBadRequest, r.status)
	r = h.do("POST", "/api/albums/"+theirs.ID+"/photos?showOn="+f.id, stranger.auth, testJPEG(t, 64, 48))
	assert.Equal(t, http.StatusNotFound, r.status)
	// And a frame can't fetch another household's photo.
	r = h.do("GET", "/frame/v1/photos/"+theirPhoto.ID, f.auth(), nil)
	assert.Equal(t, http.StatusNotFound, r.status)

	var list struct {
		Frames []store.Frame
		Albums []store.Album
	}
	h.do("GET", "/api/frames", stranger.auth, nil).decode(t, &list)
	h.do("GET", "/api/albums", stranger.auth, nil).decode(t, &list)
	assert.Empty(t, list.Frames)
	require.Len(t, list.Albums, 1)
	assert.Equal(t, theirs.ID, list.Albums[0].ID)
}

func TestUploadIdempotency(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	a := h.album(u, "Trips", "upload", "")
	b := h.album(u, "Other", "upload", "")

	first, status := h.upload(u, a.ID, testJPEG(t, 300, 200), "X-Photo-Id", "uuid-1", "X-Taken-At", "2024-05-01T10:00:00Z")
	assert.Equal(t, http.StatusCreated, status)
	assert.Equal(t, 300, first.Width)
	assert.Equal(t, 200, first.Height)
	require.NotNil(t, first.TakenAt)
	assert.Equal(t, "2024-05-01T10:00:00Z", first.TakenAt.Format(time.RFC3339))

	again, status := h.upload(u, a.ID, testJPEG(t, 300, 200), "X-Photo-Id", "uuid-1")
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, first.ID, again.ID)

	src, status := h.upload(u, a.ID, testJPEG(t, 300, 200), "X-Photo-Id", "uuid-2", "X-Source-Id", "asset-1")
	assert.Equal(t, http.StatusCreated, status)
	require.NotNil(t, src.SourceID)
	assert.Equal(t, "asset-1", *src.SourceID)
	again, status = h.upload(u, a.ID, testJPEG(t, 300, 200), "X-Photo-Id", "uuid-3", "X-Source-Id", "asset-1")
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, src.ID, again.ID)

	// The same source in another album is a new photo.
	other, status := h.upload(u, b.ID, testJPEG(t, 300, 200), "X-Source-Id", "asset-1")
	assert.Equal(t, http.StatusCreated, status)
	assert.NotEqual(t, src.ID, other.ID)

	var photos struct{ Photos []store.Photo }
	h.do("GET", "/api/albums/"+a.ID+"/photos", u.auth, nil).decode(t, &photos)
	assert.Len(t, photos.Photos, 2)

	r := h.do("POST", "/api/albums/"+a.ID+"/photos", u.auth, []byte("not a jpeg"))
	assert.Equal(t, http.StatusBadRequest, r.status)
	r = h.do("POST", "/api/albums/"+a.ID+"/photos", u.auth, testJPEG(t, 10, 10), "Content-Type", "image/png")
	assert.Equal(t, http.StatusUnsupportedMediaType, r.status)
	r = h.do("POST", "/api/albums/"+a.ID+"/photos", u.auth, testJPEG(t, 10, 10), "X-Taken-At", "yesterday")
	assert.Equal(t, http.StatusBadRequest, r.status)
	r = h.do("POST", "/api/albums/"+a.ID+"/photos", u.auth, make([]byte, 20<<20+1))
	assert.Equal(t, http.StatusRequestEntityTooLarge, r.status)

	// Sizes for the app.
	r = h.do("GET", "/api/photos/"+first.ID+"?size=thumb", u.auth, nil)
	require.Equal(t, http.StatusOK, r.status)
	assert.Equal(t, "image/jpeg", r.header.Get("Content-Type"))
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(r.body))
	require.NoError(t, err)
	assert.Equal(t, 300, cfg.Width, "already under 400 px")

	require.Equal(t, http.StatusNoContent, h.do("DELETE", "/api/photos/"+first.ID, u.auth, nil).status)
	assert.Equal(t, http.StatusNotFound, h.do("GET", "/api/photos/"+first.ID, u.auth, nil).status)
	// Once deleted, the same client id uploads again.
	_, status = h.upload(u, a.ID, testJPEG(t, 300, 200), "X-Photo-Id", "uuid-1")
	assert.Equal(t, http.StatusCreated, status)
}

func TestAlbumSync(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	shared := h.album(u, "Family", "shared", "collection-1")
	f := h.claimedFrame(u, "Hall")
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"albumIds": []string{shared.ID}}).status)

	// Linking the same shared album again returns it.
	assert.Equal(t, shared.ID, h.album(u, "Family", "shared", "collection-1").ID)

	keep, _ := h.upload(u, shared.ID, testJPEG(t, 64, 48), "X-Source-Id", "a1")
	h.upload(u, shared.ID, testJPEG(t, 64, 48), "X-Source-Id", "a2")
	h.upload(u, shared.ID, testJPEG(t, 64, 48), "X-Source-Id", "a3")
	r := h.do("PATCH", "/api/photos/"+keep.ID, u.auth, map[string]string{"caption": "Edited", "location": "Paris"})
	require.Equal(t, http.StatusOK, r.status)
	before := h.state(f, -1)
	require.Len(t, before.Playlist, 3)

	r = h.do("POST", "/api/albums/"+shared.ID+"/sync", u.auth, map[string]any{"sourceIds": []string{"a1", "a4"}})
	require.Equal(t, http.StatusOK, r.status, string(r.body))
	assert.JSONEq(t, `{"removed": 2}`, string(r.body))

	var photos struct{ Photos []store.Photo }
	h.do("GET", "/api/albums/"+shared.ID+"/photos", u.auth, nil).decode(t, &photos)
	require.Len(t, photos.Photos, 1)
	assert.Equal(t, keep.ID, photos.Photos[0].ID)

	after := h.state(f, -1)
	assert.Greater(t, after.Rev, before.Rev)
	require.Len(t, after.Playlist, 1)
	assert.Equal(t, keep.ID, after.Playlist[0].PhotoID)
	// The photo that stays keeps its caption and location.
	assert.Equal(t, "Edited", *after.Playlist[0].Caption)
	assert.Equal(t, "Paris", *after.Playlist[0].Location)

	a, err := h.store.Album(t.Context(), u.household.ID, shared.ID)
	require.NoError(t, err)
	require.NotNil(t, a.LastSyncedAt)
	require.NotNil(t, a.LastSyncedBy)
	assert.Equal(t, "Nathan", *a.LastSyncedBy)
	assert.Equal(t, 1, a.PhotoCount)
	assert.Equal(t, keep.ID, *a.CoverPhotoID)

	// A sync that removes nothing doesn't bump the frame.
	h.do("POST", "/api/albums/"+shared.ID+"/sync", u.auth, map[string]any{"sourceIds": []string{"a1"}})
	assert.Equal(t, after.Rev, h.state(f, -1).Rev)

	upload := h.album(u, "Uploads", "upload", "")
	r = h.do("POST", "/api/albums/"+upload.ID+"/sync", u.auth, map[string]any{"sourceIds": []string{}})
	assert.Equal(t, http.StatusBadRequest, r.status)

	// Deleting the album drops it from the frame.
	require.Equal(t, http.StatusNoContent, h.do("DELETE", "/api/albums/"+shared.ID, u.auth, nil).status)
	var fr store.Frame
	h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
	assert.Empty(t, fr.AlbumIDs)
	assert.Empty(t, h.state(f, -1).Playlist)
}

func TestClaimFlow(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := newTestFrame()
	claim := func(who signedIn, key string) resp {
		return h.do("POST", "/api/frames/claim", who.auth, map[string]string{
			"frameId": f.id, "claimKey": key, "name": "Kitchen", "orientation": "portrait"})
	}

	// Not checked in yet.
	assert.Equal(t, http.StatusNotFound, claim(u, f.claimKey).status)

	hello := h.hello(f, false)
	require.Equal(t, http.StatusOK, hello.status)
	assert.JSONEq(t, `{"claimed": false}`, string(hello.body))
	assert.False(t, h.state(f, -1).Claimed)

	// The same id with a different secret is refused.
	impostor := f
	impostor.secret = randomHex(32)
	assert.Equal(t, http.StatusUnauthorized, h.hello(impostor, false).status)
	assert.Equal(t, http.StatusUnauthorized, h.do("GET", "/frame/v1/state", impostor.auth(), nil).status)

	assert.Equal(t, http.StatusUnauthorized, claim(u, "WRONG").status)

	// auto needs a motion sensor.
	r := h.do("POST", "/api/frames/claim", u.auth, map[string]string{
		"frameId": f.id, "claimKey": f.claimKey, "name": "Kitchen", "orientation": "auto"})
	assert.Equal(t, http.StatusBadRequest, r.status)

	r = claim(u, f.claimKey)
	require.Equal(t, http.StatusCreated, r.status, string(r.body))
	var fr store.Frame
	r.decode(t, &fr)
	assert.Equal(t, "Kitchen", fr.Name)
	assert.Equal(t, "portrait", fr.Orientation)
	assert.Equal(t, 60, fr.IntervalSeconds)
	assert.True(t, fr.Online)
	assert.Equal(t, store.Screen{Width: 1280, Height: 800}, fr.Screen)
	assert.Equal(t, "Test 10", fr.Model)

	assert.JSONEq(t, `{"claimed": true}`, string(h.hello(f, false).body))
	st := h.state(f, -1)
	assert.True(t, st.Claimed)
	assert.Equal(t, "Kitchen", st.Name)

	// Claiming again from the same household is fine, and keeps the frame's name: the app sends
	// its default name when a frame is set up again on new Wi-Fi.
	r = h.do("POST", "/api/frames/claim", u.auth, map[string]string{
		"frameId": f.id, "claimKey": f.claimKey, "name": "Living room"})
	require.Equal(t, http.StatusCreated, r.status)
	r.decode(t, &fr)
	assert.Equal(t, "Kitchen", fr.Name)
	assert.Equal(t, "portrait", fr.Orientation)

	// Another household gets 409 with the right key.
	stranger := h.stranger()
	assert.Equal(t, http.StatusConflict, claim(stranger, f.claimKey).status)

	// Five wrong keys lock the frame for an hour, even for the right key.
	for range 4 {
		assert.Equal(t, http.StatusUnauthorized, claim(stranger, "WRONG").status)
	}
	assert.Equal(t, http.StatusTooManyRequests, claim(stranger, "WRONG").status)
	assert.Equal(t, http.StatusTooManyRequests, claim(u, f.claimKey).status)
	h.clock.Advance(time.Hour)
	assert.Equal(t, http.StatusCreated, claim(u, f.claimKey).status)
}

func TestDeleteFrameUnclaims(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Hall")
	a := h.album(u, "Trips", "upload", "")
	h.upload(u, a.ID, testJPEG(t, 64, 48))
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{
		"albumIds": []string{a.ID}, "intervalSeconds": 300, "nightOff": map[string]string{"start": "22:00", "end": "07:00"},
	}).status)
	before := h.state(f, -1)
	require.Len(t, before.Playlist, 1)
	assert.Equal(t, 64, before.Playlist[0].Width, "the frame gets each photo's size to choose fill or contain")
	assert.Equal(t, 48, before.Playlist[0].Height)

	require.Equal(t, http.StatusNoContent, h.do("DELETE", "/api/frames/"+f.id, u.auth, nil).status)
	st := h.state(f, before.Rev)
	assert.Greater(t, st.Rev, before.Rev)
	assert.False(t, st.Claimed)
	assert.Empty(t, st.Playlist)
	assert.Nil(t, st.NightOff)
	assert.Equal(t, 60, st.IntervalSeconds)
	assert.Equal(t, http.StatusNotFound, h.do("GET", "/api/frames/"+f.id, u.auth, nil).status)

	// It can be claimed again, from scratch.
	r := h.do("POST", "/api/frames/claim", u.auth, map[string]string{"frameId": f.id, "claimKey": f.claimKey, "name": "Den"})
	require.Equal(t, http.StatusCreated, r.status)
	var fr store.Frame
	r.decode(t, &fr)
	assert.Empty(t, fr.AlbumIDs)
	assert.Nil(t, fr.NightOff)
}

func TestFrameSettings(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Hall")
	path := "/api/frames/" + f.id

	for _, body := range []string{
		`{"intervalSeconds": 9}`, `{"intervalSeconds": 86401}`, `{"orientation": "sideways"}`,
		`{"orientation": "auto"}`, `{"name": ""}`, `{"nightOff": {"start": "25:00", "end": "07:00"}}`,
		`{"albumIds": ["nope"]}`, `{"albumIds": null}`, `not json`,
	} {
		assert.Equal(t, http.StatusBadRequest, h.do("PATCH", path, u.auth, body).status, body)
	}
	assert.Equal(t, http.StatusRequestEntityTooLarge,
		h.do("PATCH", path, u.auth, `{"name": "`+strings.Repeat("x", 70<<10)+`"}`).status)

	r := h.do("PATCH", path, u.auth, `{"name": " Den ", "intervalSeconds": 10, "nightOff": {"start": "22:30", "end": "06:45"}}`)
	require.Equal(t, http.StatusOK, r.status)
	var fr store.Frame
	r.decode(t, &fr)
	assert.Equal(t, "Den", fr.Name)
	assert.Equal(t, 10, fr.IntervalSeconds)
	assert.Equal(t, &store.NightOff{Start: "22:30", End: "06:45"}, fr.NightOff)

	r = h.do("PATCH", path, u.auth, `{"nightOff": null}`)
	r.decode(t, &fr)
	assert.Nil(t, fr.NightOff)
	assert.Equal(t, "Den", fr.Name, "fields left out stay the same")
}

func TestLongPoll(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Hall")
	rev := h.state(f, -1).Rev

	poll := func() <-chan store.FrameState {
		out := make(chan store.FrameState, 1)
		go func() { out <- h.state(f, rev) }()
		// Let the request start waiting.
		time.Sleep(100 * time.Millisecond)
		return out
	}
	wait := func(ch <-chan store.FrameState) store.FrameState {
		select {
		case st := <-ch:
			return st
		case <-time.After(3 * time.Second):
			t.Fatal("the long poll didn't wake")
			return store.FrameState{}
		}
	}

	ch := poll()
	select {
	case <-ch:
		t.Fatal("answered before anything changed")
	case <-time.After(200 * time.Millisecond):
	}
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"intervalSeconds": 120}).status)
	st := wait(ch)
	assert.Greater(t, st.Rev, rev)
	assert.Equal(t, 120, st.IntervalSeconds)
	rev = st.Rev

	ch = poll()
	require.Equal(t, http.StatusAccepted, h.do("POST", "/api/frames/"+f.id+"/commands", u.auth, map[string]string{"action": "next"}).status)
	st = wait(ch)
	assert.Greater(t, st.Rev, rev)
	require.Len(t, st.Commands, 1)
	assert.Equal(t, "next", st.Commands[0].Action)
	assert.Nil(t, st.Commands[0].PhotoID)
	rev = st.Rev

	// Done commands aren't sent again.
	require.Equal(t, http.StatusNoContent, h.do("POST", "/frame/v1/commands/"+st.Commands[0].ID+"/done", f.auth(), nil).status)
	assert.Empty(t, h.state(f, -1).Commands)
	assert.Equal(t, http.StatusNotFound, h.do("POST", "/frame/v1/commands/nope/done", f.auth(), nil).status)
}

func TestLongPollTimeout(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.PollTimeout = 150 * time.Millisecond })
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Hall")
	rev := h.state(f, -1).Rev

	start := time.Now()
	st := h.state(f, rev)
	assert.GreaterOrEqual(t, time.Since(start), 150*time.Millisecond)
	assert.Equal(t, rev, st.Rev, "the same state comes back")
}

func TestCommands(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Hall")
	a := h.album(u, "Trips", "upload", "")
	p, _ := h.upload(u, a.ID, testJPEG(t, 64, 48))
	path := "/api/frames/" + f.id + "/commands"

	assert.Equal(t, http.StatusBadRequest, h.do("POST", path, u.auth, map[string]string{"action": "dance"}).status)
	assert.Equal(t, http.StatusBadRequest, h.do("POST", path, u.auth, map[string]string{"action": "show"}).status)
	require.Equal(t, http.StatusAccepted, h.do("POST", path, u.auth, map[string]string{"action": "show", "photoId": p.ID}).status)
	require.Equal(t, http.StatusAccepted, h.do("POST", path, u.auth, map[string]string{"action": "sleep"}).status)

	st := h.state(f, -1)
	require.Len(t, st.Commands, 2)
	assert.Equal(t, "show", st.Commands[0].Action)
	assert.Equal(t, p.ID, *st.Commands[0].PhotoID)
	assert.Equal(t, "sleep", st.Commands[1].Action)
	assert.False(t, st.Awake)

	// Uploading with showOn queues a show.
	shown, _ := h.upload(u, a.ID, testJPEG(t, 64, 48), "X-Photo-Id", "fresh")
	_ = shown
	r := h.do("POST", "/api/albums/"+a.ID+"/photos?showOn="+f.id, u.auth, testJPEG(t, 64, 48))
	require.Equal(t, http.StatusCreated, r.status)
	var newest store.Photo
	r.decode(t, &newest)
	st = h.state(f, -1)
	require.Len(t, st.Commands, 3)
	assert.Equal(t, newest.ID, *st.Commands[2].PhotoID)

	// Commands expire after 10 minutes.
	h.clock.Advance(10*time.Minute + time.Second)
	assert.Empty(t, h.state(f, -1).Commands)
}

func playlistIDs(st store.FrameState) []string {
	var ids []string
	for _, item := range st.Playlist {
		ids = append(ids, item.PhotoID)
	}
	return ids
}

func TestPlaylistAndOrder(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Hall")
	a := h.album(u, "A", "upload", "")
	b := h.album(u, "B", "shared", "collection-b")

	// New albums go first.
	var albums struct{ Albums []store.Album }
	h.do("GET", "/api/albums", u.auth, nil).decode(t, &albums)
	require.Len(t, albums.Albums, 2)
	assert.Equal(t, []string{b.ID, a.ID}, []string{albums.Albums[0].ID, albums.Albums[1].ID})

	// Uploads go first; shared photos go in by when they were taken, newest first.
	day := func(d int) string { return time.Date(2024, 1, d, 0, 0, 0, 0, time.UTC).Format(time.RFC3339) }
	same := testJPEG(t, 64, 48)
	a1, _ := h.upload(u, a.ID, same, "X-Source-Id", "asset-x")
	a2, _ := h.upload(u, a.ID, testJPEG(t, 64, 48), "X-Taken-At", day(28))
	a3, _ := h.upload(u, a.ID, testJPEG(t, 64, 48), "X-Taken-At", day(1))
	b5, _ := h.upload(u, b.ID, testJPEG(t, 64, 48), "X-Taken-At", day(5))
	b9, _ := h.upload(u, b.ID, testJPEG(t, 64, 48), "X-Taken-At", day(9))
	b1, _ := h.upload(u, b.ID, testJPEG(t, 64, 48), "X-Taken-At", day(1))
	b7, _ := h.upload(u, b.ID, testJPEG(t, 64, 48), "X-Taken-At", day(7))
	h.upload(u, b.ID, same, "X-Taken-At", day(3))                                          // the same picture as a1
	h.upload(u, b.ID, testJPEG(t, 64, 48), "X-Taken-At", day(2), "X-Source-Id", "asset-x") // the same asset as a1

	var photos struct{ Photos []store.Photo }
	h.do("GET", "/api/albums/"+a.ID+"/photos", u.auth, nil).decode(t, &photos)
	require.Len(t, photos.Photos, 3)
	assert.Equal(t, []string{a3.ID, a2.ID, a1.ID}, []string{photos.Photos[0].ID, photos.Photos[1].ID, photos.Photos[2].ID})

	rev := h.state(f, -1).Rev
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"albumIds": []string{a.ID, b.ID, a.ID}}).status)
	st := h.state(f, rev)
	assert.Greater(t, st.Rev, rev, "changing a frame's albums bumps rev")
	// Albums in household order (B first), each in album order. B's copies
	// of a1 come first, so a1 itself is dropped.
	bIDs := playlistIDs(st)[:6]
	assert.Equal(t, []string{b9.ID, b7.ID, b5.ID}, bIDs[:3])
	assert.Equal(t, b1.ID, bIDs[5])
	assert.Equal(t, []string{a3.ID, a2.ID}, playlistIDs(st)[6:])
	assert.Equal(t, b.ID, st.Playlist[0].AlbumID)

	// Reorder the albums: A first.
	require.Equal(t, http.StatusNoContent, h.do("PUT", "/api/albums/order", u.auth, map[string]any{"ids": []string{a.ID, b.ID}}).status)
	st2 := h.state(f, st.Rev)
	assert.Greater(t, st2.Rev, st.Rev)
	assert.Equal(t, []string{a3.ID, a2.ID, a1.ID, b9.ID, b7.ID, b5.ID, b1.ID}, playlistIDs(st2), "now B's copies are the repeats")

	// Reorder A's photos.
	require.Equal(t, http.StatusNoContent, h.do("PUT", "/api/albums/"+a.ID+"/photos/order", u.auth,
		map[string]any{"ids": []string{a1.ID, a3.ID, a2.ID}}).status)
	st3 := h.state(f, st2.Rev)
	assert.Greater(t, st3.Rev, st2.Rev)
	assert.Equal(t, []string{a1.ID, a3.ID, a2.ID}, playlistIDs(st3)[:3])
	// New uploads still go first.
	a4, _ := h.upload(u, a.ID, testJPEG(t, 64, 48))
	assert.Equal(t, a4.ID, playlistIDs(h.state(f, -1))[0])

	stranger := h.stranger()
	for _, tc := range []struct {
		path string
		ids  any
		want int
	}{
		{"/api/albums/order", []string{a.ID}, http.StatusBadRequest},
		{"/api/albums/order", []string{a.ID, b.ID, "extra"}, http.StatusBadRequest},
		{"/api/albums/order", []string{a.ID, a.ID}, http.StatusBadRequest},
		{"/api/albums/order", nil, http.StatusBadRequest},
		{"/api/albums/" + a.ID + "/photos/order", []string{a1.ID, a2.ID, a3.ID, b1.ID}, http.StatusBadRequest},
		{"/api/albums/" + a.ID + "/photos/order", []string{a1.ID, a2.ID, a3.ID}, http.StatusBadRequest},
		{"/api/albums/nope/photos/order", []string{}, http.StatusNotFound},
		{"/api/frames/order", []string{}, http.StatusBadRequest},
	} {
		r := h.do("PUT", tc.path, u.auth, map[string]any{"ids": tc.ids})
		assert.Equal(t, tc.want, r.status, "%s %v", tc.path, tc.ids)
	}
	assert.Equal(t, http.StatusNotFound, h.do("PUT", "/api/albums/"+a.ID+"/photos/order", stranger.auth,
		map[string]any{"ids": []string{a4.ID, a1.ID, a3.ID, a2.ID}}).status)
	assert.Equal(t, http.StatusBadRequest, h.do("PUT", "/api/albums/order", stranger.auth,
		map[string]any{"ids": []string{a.ID, b.ID}}).status, "another household's albums aren't theirs to order")
}

func TestFrameOrder(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f1 := h.claimedFrame(u, "Zebra")
	f2 := h.claimedFrame(u, "Apple")
	f3 := h.claimedFrame(u, "Mango")
	order := func() []string {
		var out struct{ Frames []store.Frame }
		h.do("GET", "/api/frames", u.auth, nil).decode(t, &out)
		var ids []string
		for _, f := range out.Frames {
			ids = append(ids, f.ID)
		}
		return ids
	}

	assert.Equal(t, []string{f1.id, f2.id, f3.id}, order(), "new frames go last")
	require.Equal(t, http.StatusNoContent, h.do("PUT", "/api/frames/order", u.auth, map[string]any{"ids": []string{f3.id, f1.id, f2.id}}).status)
	assert.Equal(t, []string{f3.id, f1.id, f2.id}, order())
	assert.Equal(t, http.StatusBadRequest, h.do("PUT", "/api/frames/order", u.auth, map[string]any{"ids": []string{f3.id, f1.id}}).status)
	assert.Equal(t, http.StatusBadRequest, h.do("PUT", "/api/frames/order", h.stranger().auth, map[string]any{"ids": []string{f3.id, f1.id, f2.id}}).status)
}

func TestAlbumCover(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	a := h.album(u, "A", "upload", "")
	other := h.album(u, "Other", "upload", "")
	assert.Nil(t, a.CoverPhotoID)
	assert.Equal(t, []string{}, a.PreviewPhotoIDs)

	var ids []string
	for range 5 {
		p, _ := h.upload(u, a.ID, testJPEG(t, 64, 48))
		ids = append([]string{p.ID}, ids...)
	}
	elsewhere, _ := h.upload(u, other.ID, testJPEG(t, 64, 48))

	get := func() store.Album {
		al, err := h.store.Album(t.Context(), u.household.ID, a.ID)
		require.NoError(t, err)
		return al
	}
	al := get()
	assert.Equal(t, ids[0], *al.CoverPhotoID, "the first photo is the cover")
	assert.Equal(t, ids[:4], al.PreviewPhotoIDs)

	r := h.do("PATCH", "/api/albums/"+a.ID, u.auth, map[string]any{"coverPhotoId": ids[3]})
	require.Equal(t, http.StatusOK, r.status, string(r.body))
	r.decode(t, &al)
	assert.Equal(t, ids[3], *al.CoverPhotoID)
	assert.Equal(t, []string{ids[3], ids[0], ids[1], ids[2]}, al.PreviewPhotoIDs)
	assert.Equal(t, "A", al.Name)

	assert.Equal(t, http.StatusBadRequest, h.do("PATCH", "/api/albums/"+a.ID, u.auth, map[string]any{"coverPhotoId": elsewhere.ID}).status)
	assert.Equal(t, http.StatusBadRequest, h.do("PATCH", "/api/albums/"+a.ID, u.auth, map[string]any{"name": ""}).status)

	// Deleting the cover falls back to the first photo.
	require.Equal(t, http.StatusNoContent, h.do("DELETE", "/api/photos/"+ids[3], u.auth, nil).status)
	assert.Equal(t, ids[0], *get().CoverPhotoID)

	r = h.do("PATCH", "/api/albums/"+a.ID, u.auth, map[string]any{"coverPhotoId": ids[2], "name": "Renamed"})
	require.Equal(t, http.StatusOK, r.status)
	r = h.do("PATCH", "/api/albums/"+a.ID, u.auth, `{"coverPhotoId": null}`)
	require.Equal(t, http.StatusOK, r.status)
	r.decode(t, &al)
	assert.Equal(t, ids[0], *al.CoverPhotoID)
	assert.Equal(t, "Renamed", al.Name)
}

func TestFramePhotos(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Hall")
	a := h.album(u, "A", "upload", "")
	p, _ := h.upload(u, a.ID, testJPEG(t, 600, 400))

	for _, tc := range []struct {
		query string
		w, h  int
	}{
		{"?w=1280&h=800", 1280, 800},
		{"?w=800&h=1280&fit=fill", 800, 1280},
		{"?w=300&h=300&fit=contain", 300, 200},
		{"", 600, 400},
	} {
		r := h.do("GET", "/frame/v1/photos/"+p.ID+tc.query, f.auth(), nil)
		require.Equal(t, http.StatusOK, r.status, tc.query)
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(r.body))
		require.NoError(t, err)
		assert.Equal(t, []int{tc.w, tc.h}, []int{cfg.Width, cfg.Height}, tc.query)
	}

	for _, q := range []string{"?w=15&h=100", "?w=100&h=2049", "?w=100", "?w=a&h=b", "?w=100&h=100&fit=stretch"} {
		assert.Equal(t, http.StatusBadRequest, h.do("GET", "/frame/v1/photos/"+p.ID+q, f.auth(), nil).status, q)
	}
	assert.Equal(t, http.StatusUnauthorized, h.do("GET", "/frame/v1/photos/"+p.ID, "", nil).status)
	assert.Equal(t, http.StatusNotFound, h.do("GET", "/frame/v1/photos/missing?w=100&h=100", f.auth(), nil).status)
}

func TestOffline(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	token := strings.Repeat("cd", 32)
	require.Equal(t, http.StatusNoContent, h.do("POST", "/api/devices", u.auth, map[string]string{"apnsToken": token, "environment": "production"}).status)
	f := h.claimedFrame(u, "Hall")
	quiet := h.claimedFrame(u, "Den")

	h.clock.Advance(4 * time.Minute)
	h.state(quiet, -1)
	h.clock.Advance(90 * time.Second)
	require.NoError(t, h.srv.CheckOffline(t.Context()))
	h.srv.WaitForPushes()

	var fr store.Frame
	h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
	assert.False(t, fr.Online)
	require.NotNil(t, fr.LastSeenAt)
	h.do("GET", "/api/frames/"+quiet.id, u.auth, nil).decode(t, &fr)
	assert.True(t, fr.Online)

	pushes := h.pusher.take()
	require.Len(t, pushes, 1)
	assert.Equal(t, "Hall is offline", pushes[0].Title)
	assert.Equal(t, f.id, pushes[0].FrameID)
	assert.Equal(t, "production", pushes[0].Device.Environment)

	// Only once.
	h.clock.Advance(time.Minute)
	require.NoError(t, h.srv.CheckOffline(t.Context()))
	h.srv.WaitForPushes()
	assert.Empty(t, h.pusher.take())

	// Back online.
	h.state(f, -1)
	h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
	assert.True(t, fr.Online)
	var events struct{ Events []store.Event }
	h.do("GET", "/api/frames/"+f.id+"/events", u.auth, nil).decode(t, &events)
	require.Len(t, events.Events, 2)
	assert.Equal(t, "online", events.Events[0].Kind)
	assert.Equal(t, "offline", events.Events[1].Kind)
}

func TestPushes(t *testing.T) {
	h := newHarness(t)
	nathan := h.signIn("nathan-sub", "Nathan")
	katherine := h.signIn("katherine-sub", "Katherine")
	nathanPhone, katherinePhone, stale := strings.Repeat("a1", 32), strings.Repeat("b2", 32), strings.Repeat("c3", 32)
	for _, d := range []struct {
		who   signedIn
		token string
	}{{nathan, nathanPhone}, {katherine, katherinePhone}, {katherine, stale}} {
		require.Equal(t, http.StatusNoContent, h.do("POST", "/api/devices", d.who.auth,
			map[string]string{"apnsToken": d.token, "environment": "sandbox"}).status)
	}
	h.pusher.bad[stale] = true
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/me", katherine.auth, map[string]any{"notify": map[string]bool{"touched": false}}).status)

	f := h.claimedFrame(nathan, "Hall")
	event := func(kind, detail string) {
		t.Helper()
		r := h.do("POST", "/frame/v1/events", f.auth(), map[string]any{"events": []map[string]string{
			{"kind": kind, "at": h.clock.Now().Format(time.RFC3339), "detail": detail}}})
		require.Equal(t, http.StatusNoContent, r.status, string(r.body))
		h.srv.WaitForPushes()
	}
	tokens := func(s []sent) []string {
		var out []string
		for _, p := range s {
			out = append(out, p.Device.Token)
		}
		return out
	}

	event("touched", "next")
	pushes := h.pusher.take()
	assert.Equal(t, []string{nathanPhone}, tokens(pushes), "Katherine turned touched off")
	assert.Equal(t, "Hall was touched", pushes[0].Title)
	assert.Equal(t, "Someone skipped to the next photo.", pushes[0].Body)

	event("touched", "previous")
	assert.Empty(t, h.pusher.take(), "one per minute per kind")

	event("moved", "")
	pushes = h.pusher.take()
	assert.Equal(t, []string{nathanPhone, katherinePhone}, tokens(pushes))
	assert.Equal(t, "Hall was picked up", pushes[0].Title)

	// The stale token was removed when APNs refused it.
	targets, err := h.store.PushTargets(t.Context(), nathan.household.ID, "moved")
	require.NoError(t, err)
	assert.Len(t, targets, 2)

	h.clock.Advance(61 * time.Second)
	for detail, body := range touchedBodies {
		h.clock.Advance(61 * time.Second)
		event("touched", detail)
		pushes = h.pusher.take()
		require.Len(t, pushes, 1)
		assert.Equal(t, body, pushes[0].Body)
	}

	// Other events are stored without pushing.
	event("slept", "")
	assert.Empty(t, h.pusher.take())
	assert.False(t, h.state(f, -1).Awake)
}

func TestEventsKeepLast500(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Hall")

	for batch := range 6 {
		var events []map[string]string
		for i := range 100 {
			events = append(events, map[string]string{"kind": "showing", "detail": itoa(int64(batch*100 + i)),
				"at": h.clock.Now().Add(time.Duration(batch*100+i) * time.Second).Format(time.RFC3339)})
		}
		require.Equal(t, http.StatusNoContent, h.do("POST", "/frame/v1/events", f.auth(), map[string]any{"events": events}).status)
	}

	var out struct{ Events []store.Event }
	h.do("GET", "/api/frames/"+f.id+"/events?limit=500", u.auth, nil).decode(t, &out)
	require.Len(t, out.Events, 500)
	assert.Equal(t, "599", out.Events[0].Detail)
	assert.Equal(t, "100", out.Events[499].Detail)

	h.do("GET", "/api/frames/"+f.id+"/events", u.auth, nil).decode(t, &out)
	assert.Len(t, out.Events, 20)
}

func TestCaptions(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Hall")
	a := h.album(u, "A", "upload", "")
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"albumIds": []string{a.ID}}).status)

	// Upload headers are percent-encoded and trimmed; blank means null.
	p, status := h.upload(u, a.ID, testJPEG(t, 64, 48), "X-Photo-Id", "cap-1",
		"X-Caption", "%20Caf%C3%A9%20au%20lait%20", "X-Location", "%20%20", "X-Caption-Position", "topRight")
	require.Equal(t, http.StatusCreated, status)
	require.NotNil(t, p.Caption)
	assert.Equal(t, "Café au lait", *p.Caption)
	assert.Nil(t, p.Location)
	assert.Equal(t, "topRight", p.CaptionPosition)

	plain, _ := h.upload(u, a.ID, testJPEG(t, 64, 48))
	assert.Nil(t, plain.Caption)
	assert.Equal(t, "bottomLeft", plain.CaptionPosition)

	path := "/api/albums/" + a.ID + "/photos"
	for _, hdr := range [][]string{
		{"X-Caption", strings.Repeat("é", 201)},
		{"X-Caption", "%zz"},
		{"X-Caption", "%FF"},
		{"X-Location", strings.Repeat("x", 121)},
		{"X-Caption-Position", "middle"},
	} {
		assert.Equal(t, http.StatusBadRequest, h.do("POST", path, u.auth, testJPEG(t, 64, 48), hdr...).status, hdr)
	}
	// Exactly at the limits is fine, counted in characters.
	r := h.do("POST", path, u.auth, testJPEG(t, 64, 48), "X-Caption", strings.Repeat("%C3%A9", 200), "X-Location", strings.Repeat("x", 120))
	assert.Equal(t, http.StatusCreated, r.status)

	// PATCH, household-scoped, bumps the frame.
	rev := h.state(f, -1).Rev
	r = h.do("PATCH", "/api/photos/"+p.ID, u.auth, map[string]any{"caption": "Edited", "location": "Pismo Beach, California", "captionPosition": "bottomCenter"})
	require.Equal(t, http.StatusOK, r.status, string(r.body))
	var edited store.Photo
	r.decode(t, &edited)
	assert.Equal(t, "Edited", *edited.Caption)
	assert.Equal(t, "Pismo Beach, California", *edited.Location)
	assert.Equal(t, "bottomCenter", edited.CaptionPosition)
	st := h.state(f, rev)
	assert.Greater(t, st.Rev, rev)
	var item store.PlaylistItem
	for _, i := range st.Playlist {
		if i.PhotoID == p.ID {
			item = i
		}
	}
	assert.Equal(t, "Edited", *item.Caption)
	assert.Equal(t, "Pismo Beach, California", *item.Location)
	assert.Equal(t, "bottomCenter", item.CaptionPosition)

	// A retried upload doesn't overwrite the edit.
	again, status := h.upload(u, a.ID, testJPEG(t, 64, 48), "X-Photo-Id", "cap-1", "X-Caption", "Original", "X-Caption-Position", "topLeft")
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "Edited", *again.Caption)
	assert.Equal(t, "bottomCenter", again.CaptionPosition)

	// Fields left out stay; null and "" clear.
	r = h.do("PATCH", "/api/photos/"+p.ID, u.auth, `{"caption": null, "location": "  "}`)
	require.Equal(t, http.StatusOK, r.status)
	r.decode(t, &edited)
	assert.Nil(t, edited.Caption)
	assert.Nil(t, edited.Location)
	assert.Equal(t, "bottomCenter", edited.CaptionPosition)

	for _, body := range []string{
		`{"caption": "` + strings.Repeat("x", 201) + `"}`, `{"location": "` + strings.Repeat("x", 121) + `"}`,
		`{"captionPosition": "middle"}`, `{"captionPosition": null}`, `{"caption": 5}`,
	} {
		assert.Equal(t, http.StatusBadRequest, h.do("PATCH", "/api/photos/"+p.ID, u.auth, body).status, body)
	}
	assert.Equal(t, http.StatusNotFound, h.do("PATCH", "/api/photos/"+p.ID, h.stranger().auth, map[string]string{"caption": "x"}).status)
	assert.Equal(t, http.StatusNotFound, h.do("PATCH", "/api/photos/nope", u.auth, map[string]string{"caption": "x"}).status)

	// Frame switches.
	var fr store.Frame
	h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
	assert.True(t, fr.ShowCaptions)
	assert.True(t, fr.ShowLocation)
	rev = h.state(f, -1).Rev
	r = h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"showCaptions": false})
	require.Equal(t, http.StatusOK, r.status)
	r.decode(t, &fr)
	assert.False(t, fr.ShowCaptions)
	assert.True(t, fr.ShowLocation)
	st = h.state(f, rev)
	assert.Greater(t, st.Rev, rev)
	assert.False(t, st.ShowCaptions)
	assert.True(t, st.ShowLocation)
	assert.Equal(t, http.StatusBadRequest, h.do("PATCH", "/api/frames/"+f.id, u.auth, `{"showLocation": "no"}`).status)

	// Unclaiming resets them.
	require.Equal(t, http.StatusNoContent, h.do("DELETE", "/api/frames/"+f.id, u.auth, nil).status)
	assert.True(t, h.state(f, -1).ShowCaptions)
}

func TestClaimDefaultOrientation(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	claim := func(f testFrame) store.Frame {
		r := h.do("POST", "/api/frames/claim", u.auth, map[string]string{"frameId": f.id, "claimKey": f.claimKey, "name": "Den"})
		require.Equal(t, http.StatusCreated, r.status, string(r.body))
		var fr store.Frame
		r.decode(t, &fr)
		return fr
	}

	// A frame that can tell which way is down starts on auto.
	tilt := newTestFrame()
	require.Equal(t, http.StatusOK, h.hello(tilt, true).status)
	assert.Equal(t, "auto", claim(tilt).Orientation)

	// Claiming it again without an orientation keeps the household's choice.
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+tilt.id, u.auth, map[string]any{"orientation": "portrait"}).status)
	assert.Equal(t, "portrait", claim(tilt).Orientation)

	// One without a motion sensor starts on landscape.
	flat := newTestFrame()
	require.Equal(t, http.StatusOK, h.hello(flat, false).status)
	assert.Equal(t, "landscape", claim(flat).Orientation)
}

func TestTurnedSetsStanding(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Den")
	standing := func() string {
		var fr store.Frame
		h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
		return fr.Standing
	}
	turned := func(detail string) {
		t.Helper()
		r := h.do("POST", "/frame/v1/events", f.auth(), map[string]any{"events": []map[string]string{
			{"kind": "turned", "at": h.clock.Now().Format(time.RFC3339), "detail": detail}}})
		require.Equal(t, http.StatusNoContent, r.status, string(r.body))
	}

	assert.Equal(t, "", standing(), "unknown until the frame says")
	turned("portrait")
	assert.Equal(t, "portrait", standing())
	turned("sideways") // not a way to stand: ignored
	assert.Equal(t, "portrait", standing())
	turned("landscape")
	assert.Equal(t, "landscape", standing())
}

func TestPhotoFit(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Den")
	a := h.album(u, "Trips", "upload", "")
	p, _ := h.upload(u, a.ID, testJPEG(t, 64, 48), "X-Fit", "whole")
	assert.Equal(t, "whole", p.Fit)
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"albumIds": []string{a.ID}}).status)
	assert.Equal(t, "whole", h.state(f, -1).Playlist[0].Fit)

	r := h.do("PATCH", "/api/photos/"+p.ID, u.auth, map[string]any{"fit": "cover"})
	require.Equal(t, http.StatusOK, r.status, string(r.body))
	assert.Equal(t, "cover", h.state(f, -1).Playlist[0].Fit)

	assert.Equal(t, http.StatusBadRequest, h.do("PATCH", "/api/photos/"+p.ID, u.auth, map[string]any{"fit": "stretch"}).status)
	q, _ := h.upload(u, a.ID, testJPEG(t, 48, 64))
	assert.Equal(t, "auto", q.Fit, "auto unless asked")
}

func TestGuestUploads(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Den")

	st := h.state(f, -1)
	require.NotEmpty(t, st.GuestURL, "a claimed frame gets a guest link")
	token := st.GuestURL[strings.LastIndex(st.GuestURL, "/")+1:]

	page := h.do("GET", "/g/"+token, "", nil)
	require.Equal(t, http.StatusOK, page.status)
	assert.Contains(t, string(page.body), "Add a photo to Den")
	assert.Equal(t, http.StatusNotFound, h.do("GET", "/g/nope", "", nil).status)

	r := h.do("POST", "/g/"+token+"/photos", "", testJPEG(t, 48, 64),
		"X-Guest-Name", "Ana", "X-Caption", "Hi%20Paw-Paw", "X-Fit", "whole")
	require.Equal(t, http.StatusCreated, r.status, string(r.body))

	// It's in the frame's guests album, which the frame now shows, and it's up next.
	after := h.state(f, st.Rev)
	require.Len(t, after.Playlist, 1)
	assert.Equal(t, "whole", after.Playlist[0].Fit)
	assert.Equal(t, "Hi Paw-Paw — Ana", *after.Playlist[0].Caption)
	require.Len(t, after.Commands, 1)
	assert.Equal(t, "show", after.Commands[0].Action)
	var fr store.Frame
	h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
	require.Len(t, fr.AlbumIDs, 1)

	// A second guest photo reuses the album.
	require.Equal(t, http.StatusCreated, h.do("POST", "/g/"+token+"/photos", "", testJPEG(t, 64, 48)).status)
	h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
	assert.Len(t, fr.AlbumIDs, 1)

	// The code changes daily; yesterday's keeps working one more day, then stops.
	h.clock.Advance(25 * time.Hour)
	next := h.state(f, -1).GuestURL
	assert.NotEqual(t, st.GuestURL, next)
	assert.Equal(t, http.StatusOK, h.do("GET", "/g/"+token, "", nil).status)
	h.clock.Advance(24 * time.Hour)
	assert.Equal(t, http.StatusNotFound, h.do("GET", "/g/"+token, "", nil).status)

	// Turning guest photos off kills the link and the frame's QR code.
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"guestUploads": false}).status)
	assert.Empty(t, h.state(f, -1).GuestURL)
	nextToken := next[strings.LastIndex(next, "/")+1:]
	assert.Equal(t, http.StatusNotFound, h.do("POST", "/g/"+nextToken+"/photos", "", testJPEG(t, 64, 48)).status)
}

func TestHideAndIntervalFromFrame(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Den")
	a := h.album(u, "Trips", "upload", "")
	p1, _ := h.upload(u, a.ID, testJPEG(t, 64, 48))
	h.upload(u, a.ID, testJPEG(t, 48, 64))
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"albumIds": []string{a.ID}}).status)
	require.Len(t, h.state(f, -1).Playlist, 2)

	require.Equal(t, http.StatusNoContent, h.do("POST", "/frame/v1/photos/"+p1.ID+"/hide", f.auth(), nil).status)
	st := h.state(f, -1)
	require.Len(t, st.Playlist, 1)
	assert.NotEqual(t, p1.ID, st.Playlist[0].PhotoID)
	var fr store.Frame
	h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
	assert.Equal(t, 1, fr.HiddenCount)
	assert.Equal(t, http.StatusNotFound, h.do("POST", "/frame/v1/photos/nope/hide", f.auth(), nil).status)

	require.Equal(t, http.StatusNoContent, h.do("DELETE", "/api/frames/"+f.id+"/hidden", u.auth, nil).status)
	assert.Len(t, h.state(f, -1).Playlist, 2)

	require.Equal(t, http.StatusNoContent, h.do("PATCH", "/frame/v1/photos/"+p1.ID, f.auth(), map[string]any{"fit": "whole"}).status)
	for _, it := range h.state(f, -1).Playlist {
		if it.PhotoID == p1.ID {
			assert.Equal(t, "whole", it.Fit)
		}
	}
	assert.Equal(t, http.StatusBadRequest, h.do("PATCH", "/frame/v1/photos/"+p1.ID, f.auth(), map[string]any{"fit": "zoom"}).status)

	require.Equal(t, http.StatusNoContent, h.do("PATCH", "/frame/v1/settings", f.auth(), map[string]any{"intervalSeconds": 300}).status)
	assert.Equal(t, 300, h.state(f, -1).IntervalSeconds)
	assert.Equal(t, http.StatusBadRequest, h.do("PATCH", "/frame/v1/settings", f.auth(), map[string]any{"intervalSeconds": 3}).status)
}

func TestPauseAndHideFromApp(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Den")
	a := h.album(u, "Trips", "upload", "")
	p, _ := h.upload(u, a.ID, testJPEG(t, 64, 48))
	h.upload(u, a.ID, testJPEG(t, 48, 64))
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"albumIds": []string{a.ID}}).status)

	require.Equal(t, http.StatusAccepted, h.do("POST", "/api/frames/"+f.id+"/commands", u.auth, map[string]any{"action": "pause"}).status)
	assert.Equal(t, "pause", h.state(f, -1).Commands[0].Action)
	paused := func() bool {
		var fr store.Frame
		h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
		return fr.Paused
	}
	event := func(kind string) {
		require.Equal(t, http.StatusNoContent, h.do("POST", "/frame/v1/events", f.auth(), map[string]any{"events": []map[string]string{
			{"kind": kind, "at": h.clock.Now().Format(time.RFC3339)}}}).status)
	}
	event("paused")
	assert.True(t, paused())
	event("resumed")
	assert.False(t, paused())

	require.Equal(t, http.StatusNoContent, h.do("POST", "/api/frames/"+f.id+"/hidden", u.auth, map[string]any{"photoId": p.ID}).status)
	assert.Len(t, h.state(f, -1).Playlist, 1)
	stranger := h.stranger()
	assert.Equal(t, http.StatusNotFound, h.do("POST", "/api/frames/"+f.id+"/hidden", stranger.auth, map[string]any{"photoId": p.ID}).status)
}

func TestGuestCode(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Den")
	st := h.state(f, -1)
	require.Len(t, st.GuestCode, 6)
	assert.NotEmpty(t, st.SiteURL)
	token := st.GuestURL[strings.LastIndex(st.GuestURL, "/")+1:]

	home := h.do("GET", "/", "", nil)
	require.Equal(t, http.StatusOK, home.status)
	assert.Contains(t, string(home.body), "Add a photo to a frame")

	// Typed in any case, with a dash, it goes to the frame's guest page.
	typed := strings.ToLower(st.GuestCode[:3]) + "-" + st.GuestCode[3:]
	r := h.do("GET", "/code?c="+typed, "", nil) // follows the redirect
	require.Equal(t, http.StatusOK, r.status)
	assert.Contains(t, string(r.body), "Add a photo to Den")

	// Wrong codes are refused, and an address that guesses too much is stopped.
	for range CodeTriesPerHour {
		assert.Equal(t, http.StatusNotFound, h.do("GET", "/code?c=ZZZZZZ", "", nil).status)
	}
	assert.Equal(t, http.StatusTooManyRequests, h.do("GET", "/code?c="+st.GuestCode, "", nil).status)

	// Yesterday's code still works for a day after it changes.
	h.clock.Advance(25 * time.Hour)
	next := h.state(f, -1).GuestCode
	assert.NotEqual(t, st.GuestCode, next)
	tok, err := h.store.GuestTokenForCode(t.Context(), st.GuestCode)
	require.NoError(t, err)
	assert.Equal(t, token, tok)
}

func TestEasyToSee(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Den")
	assert.False(t, h.state(f, -1).EasyToSee)
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"easyToSee": true}).status)
	assert.True(t, h.state(f, -1).EasyToSee)
	var fr store.Frame
	h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
	assert.True(t, fr.EasyToSee)
}

func TestFrameUpdates(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Den")
	// No releases yet: nothing to do.
	assert.Equal(t, http.StatusNoContent, h.do("GET", "/frame/v1/update?build=10", f.auth(), nil).status)

	dir := h.srv.cfg.ReleasesDir
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "frame-agent-12"), []byte("new agent"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "latest.json"), []byte(`{"build":12,"version":"abc1234",
		"sha256":"x","size":9,"signature":"sig","file":"frame-agent-12"}`), 0o600))

	r := h.do("GET", "/frame/v1/update?build=10", f.auth(), nil)
	require.Equal(t, http.StatusOK, r.status)
	var rel Release
	r.decode(t, &rel)
	assert.Equal(t, 12, rel.Build)
	assert.Empty(t, rel.File, "the file name stays on the server")
	assert.Equal(t, http.StatusNoContent, h.do("GET", "/frame/v1/update?build=12", f.auth(), nil).status)

	bin := h.do("GET", "/frame/v1/update/agent", f.auth(), nil)
	require.Equal(t, http.StatusOK, bin.status)
	assert.Equal(t, "new agent", string(bin.body))
	assert.Equal(t, http.StatusUnauthorized, h.do("GET", "/frame/v1/update/agent", "", nil).status, "frames only")
}

func TestBrightness(t *testing.T) {
	h := newHarness(t)
	u := h.signIn("nathan-sub", "Nathan")
	f := h.claimedFrame(u, "Den")
	assert.Equal(t, 100, h.state(f, -1).Brightness)
	require.Equal(t, http.StatusOK, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"brightness": 40}).status)
	assert.Equal(t, 40, h.state(f, -1).Brightness)
	assert.Equal(t, http.StatusBadRequest, h.do("PATCH", "/api/frames/"+f.id, u.auth, map[string]any{"brightness": 5}).status)
	require.Equal(t, http.StatusNoContent, h.do("PATCH", "/frame/v1/settings", f.auth(), map[string]any{"brightness": 70}).status)
	var fr store.Frame
	h.do("GET", "/api/frames/"+f.id, u.auth, nil).decode(t, &fr)
	assert.Equal(t, 70, fr.Brightness)
}
