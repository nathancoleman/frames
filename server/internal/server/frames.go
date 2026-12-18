package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nathancoleman/frames/server/internal/store"
)

func (s *Server) listFrames(w http.ResponseWriter, r *http.Request, sess session) {
	frames, err := s.store.Frames(r.Context(), sess.HouseholdID)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"frames": frames})
}

func (s *Server) getFrame(w http.ResponseWriter, r *http.Request, sess session) {
	f, err := s.store.Frame(r.Context(), sess.HouseholdID, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func validOrientation(o string) bool {
	return o == "landscape" || o == "portrait" || o == "auto"
}

// frameName trims a name, and reports whether it's usable.
func frameName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	return name, name != "" && utf8.RuneCountInString(name) <= 60 && utf8.ValidString(name)
}

func (s *Server) claimFrame(w http.ResponseWriter, r *http.Request, sess session) {
	var body struct {
		FrameID     string `json:"frameId"`
		ClaimKey    string `json:"claimKey"`
		Name        string `json:"name"`
		Orientation string `json:"orientation"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}
	if !idPattern.MatchString(body.FrameID) || body.ClaimKey == "" || len(body.ClaimKey) > 200 {
		writeError(w, http.StatusBadRequest, "frameId and claimKey are required")
		return
	}
	name, ok := frameName(body.Name)
	if body.Name == "" {
		name, ok = "Frame", true
	}
	if !ok {
		writeError(w, http.StatusBadRequest, "name must be 1 to 60 characters")
		return
	}
	if body.Orientation != "" && !validOrientation(body.Orientation) {
		writeError(w, http.StatusBadRequest, "orientation must be landscape, portrait or auto")
		return
	}

	keyHash, _, err := s.store.ClaimTarget(r.Context(), body.FrameID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "this frame hasn't checked in yet")
			return
		}
		fail(w, err)
		return
	}

	now := s.cfg.Now()
	if s.claimFails.recent(body.FrameID, now) >= ClaimAttempts {
		writeError(w, http.StatusTooManyRequests, "too many wrong claim keys; try again in an hour")
		return
	}
	if subtle.ConstantTimeCompare([]byte(hashHex(body.ClaimKey)), []byte(strings.ToLower(keyHash))) != 1 {
		s.claimFails.add(body.FrameID, now)
		writeError(w, http.StatusUnauthorized, "wrong claim key")
		return
	}

	f, err := s.store.Claim(r.Context(), sess.HouseholdID, body.FrameID, name, body.Orientation)
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "this frame belongs to another household")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, f)
}

func (s *Server) updateFrame(w http.ResponseWriter, r *http.Request, sess session) {
	var body map[string]json.RawMessage
	if !readJSON(w, r, maxJSON, &body) {
		return
	}

	var p store.FramePatch
	bad := func(msg string) { writeError(w, http.StatusBadRequest, msg) }
	if raw, ok := body["name"]; ok {
		var v string
		name, valid := "", json.Unmarshal(raw, &v) == nil
		if valid {
			name, valid = frameName(v)
		}
		if !valid {
			bad("name must be 1 to 60 characters")
			return
		}
		p.Name = &name
	}
	if raw, ok := body["orientation"]; ok {
		var v string
		if json.Unmarshal(raw, &v) != nil || !validOrientation(v) {
			bad("orientation must be landscape, portrait or auto")
			return
		}
		p.Orientation = &v
	}
	if raw, ok := body["brightness"]; ok {
		var v int
		if json.Unmarshal(raw, &v) != nil || v < 10 || v > 100 {
			bad("brightness must be 10 to 100")
			return
		}
		p.Brightness = &v
	}
	if raw, ok := body["intervalSeconds"]; ok {
		var v int
		if json.Unmarshal(raw, &v) != nil || v < 10 || v > 86400 {
			bad("intervalSeconds must be 10 to 86400")
			return
		}
		p.IntervalSeconds = &v
	}
	if raw, ok := body["nightOff"]; ok {
		p.SetNightOff = true
		if string(raw) != "null" {
			var v store.NightOff
			if json.Unmarshal(raw, &v) != nil || !hhmm.MatchString(v.Start) || !hhmm.MatchString(v.End) || v.Start == v.End {
				bad(`nightOff must be null or {"start": "HH:MM", "end": "HH:MM"}`)
				return
			}
			p.NightOff = &v
		}
	}
	if raw, ok := body["albumIds"]; ok {
		var v []string
		if json.Unmarshal(raw, &v) != nil || v == nil {
			bad("albumIds must be a list of album ids")
			return
		}
		ids := []string{}
		for _, id := range v {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		p.AlbumIDs = &ids
	}

	for name, dst := range map[string]**bool{"showCaptions": &p.ShowCaptions, "showLocation": &p.ShowLocation, "guestUploads": &p.GuestUploads, "easyToSee": &p.EasyToSee} {
		if raw, ok := body[name]; ok {
			var v bool
			if json.Unmarshal(raw, &v) != nil {
				bad(name + " must be true or false")
				return
			}
			*dst = &v
		}
	}

	f, err := s.store.UpdateFrame(r.Context(), sess.HouseholdID, r.PathValue("id"), p)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) deleteFrame(w http.ResponseWriter, r *http.Request, sess session) {
	if err := s.store.Unclaim(r.Context(), sess.HouseholdID, r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) sendCommand(w http.ResponseWriter, r *http.Request, sess session) {
	var body struct {
		Action  string `json:"action"`
		PhotoID string `json:"photoId"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}

	switch body.Action {
	case "show":
		if body.PhotoID == "" {
			writeError(w, http.StatusBadRequest, "show needs a photoId")
			return
		}
	case "next", "previous", "sleep", "wake", "pause", "play":
		body.PhotoID = ""
	default:
		writeError(w, http.StatusBadRequest, "action must be next, previous, show, sleep, wake, pause or play")
		return
	}

	if _, err := s.store.QueueCommand(r.Context(), sess.HouseholdID, r.PathValue("id"), body.Action, body.PhotoID); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request, sess session) {
	limit := 20
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > store.KeepEvents {
			writeError(w, http.StatusBadRequest, "limit must be 1 to 500")
			return
		}
		limit = n
	}

	events, err := s.store.Events(r.Context(), sess.HouseholdID, r.PathValue("id"), limit)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}
