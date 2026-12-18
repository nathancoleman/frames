package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nathancoleman/frames/server/internal/photos"
	"github.com/nathancoleman/frames/server/internal/store"
)

func (s *Server) listAlbums(w http.ResponseWriter, r *http.Request, sess session) {
	albums, err := s.store.Albums(r.Context(), sess.HouseholdID)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": albums})
}

func albumName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	return name, name != "" && utf8.RuneCountInString(name) <= 100 && utf8.ValidString(name)
}

func (s *Server) createAlbum(w http.ResponseWriter, r *http.Request, sess session) {
	var body struct {
		Name     string `json:"name"`
		Kind     string `json:"kind"`
		SourceID string `json:"sourceId"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}
	name, ok := albumName(body.Name)
	if !ok {
		writeError(w, http.StatusBadRequest, "name must be 1 to 100 characters")
		return
	}
	switch body.Kind {
	case "upload":
		body.SourceID = ""
	case "shared":
		if body.SourceID == "" || len(body.SourceID) > 512 {
			writeError(w, http.StatusBadRequest, "a shared album needs its sourceId")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "kind must be upload or shared")
		return
	}

	a, err := s.store.CreateAlbum(r.Context(), sess.HouseholdID, name, body.Kind, body.SourceID)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, a)
}

// updateAlbum changes the name or cover. A null coverPhotoId goes back to the
// first photo.
func (s *Server) updateAlbum(w http.ResponseWriter, r *http.Request, sess session) {
	var body map[string]json.RawMessage
	if !readJSON(w, r, maxJSON, &body) {
		return
	}

	var p store.AlbumPatch
	if raw, ok := body["name"]; ok {
		var v string
		name, valid := "", json.Unmarshal(raw, &v) == nil
		if valid {
			name, valid = albumName(v)
		}
		if !valid {
			writeError(w, http.StatusBadRequest, "name must be 1 to 100 characters")
			return
		}
		p.Name = &name
	}
	if raw, ok := body["coverPhotoId"]; ok {
		p.SetCover = true
		if string(raw) != "null" {
			if json.Unmarshal(raw, &p.CoverPhotoID) != nil || p.CoverPhotoID == "" {
				writeError(w, http.StatusBadRequest, "coverPhotoId must be a photo id or null")
				return
			}
		}
	}

	a, err := s.store.UpdateAlbum(r.Context(), sess.HouseholdID, r.PathValue("id"), p)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

// readOrder reads {ids: [...]} for the order routes.
func readOrder(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	var body struct {
		IDs []string `json:"ids"`
	}
	if !readJSON(w, r, maxSyncJSON, &body) {
		return nil, false
	}
	if body.IDs == nil {
		writeError(w, http.StatusBadRequest, "ids is required")
		return nil, false
	}
	return body.IDs, true
}

func (s *Server) orderAlbums(w http.ResponseWriter, r *http.Request, sess session) {
	ids, ok := readOrder(w, r)
	if !ok {
		return
	}
	if err := s.store.OrderAlbums(r.Context(), sess.HouseholdID, ids); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) orderPhotos(w http.ResponseWriter, r *http.Request, sess session) {
	ids, ok := readOrder(w, r)
	if !ok {
		return
	}
	if err := s.store.OrderPhotos(r.Context(), sess.HouseholdID, r.PathValue("id"), ids); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) orderFrames(w http.ResponseWriter, r *http.Request, sess session) {
	ids, ok := readOrder(w, r)
	if !ok {
		return
	}
	if err := s.store.OrderFrames(r.Context(), sess.HouseholdID, ids); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteAlbum(w http.ResponseWriter, r *http.Request, sess session) {
	ids, err := s.store.DeleteAlbum(r.Context(), sess.HouseholdID, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	s.removeFiles(ids)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) removeFiles(ids []string) {
	for _, id := range ids {
		if err := s.photos.Remove(id); err != nil {
			log.Printf("remove photo files: %v", err)
		}
	}
}

func (s *Server) listPhotos(w http.ResponseWriter, r *http.Request, sess session) {
	list, err := s.store.AlbumPhotos(r.Context(), sess.HouseholdID, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"photos": list})
}

// uploadPhoto saves a JPEG. Repeating an X-Photo-Id, or an X-Source-Id in the
// same album, returns the photo already saved with 200.
func (s *Server) uploadPhoto(w http.ResponseWriter, r *http.Request, sess session) {
	ctx := r.Context()
	albumID := r.PathValue("id")
	if _, err := s.store.Album(ctx, sess.HouseholdID, albumID); err != nil {
		fail(w, err)
		return
	}

	showOn := r.URL.Query().Get("showOn")
	if showOn != "" {
		if _, err := s.store.Frame(ctx, sess.HouseholdID, showOn); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "showOn frame not found")
				return
			}
			fail(w, err)
			return
		}
	}

	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "image/jpeg" {
		writeError(w, http.StatusUnsupportedMediaType, "send the photo as Content-Type: image/jpeg")
		return
	}

	clientID := strings.TrimSpace(r.Header.Get("X-Photo-Id"))
	sourceID := strings.TrimSpace(r.Header.Get("X-Source-Id"))
	if len(clientID) > 128 || len(sourceID) > 512 {
		writeError(w, http.StatusBadRequest, "X-Photo-Id or X-Source-Id is too long")
		return
	}
	caption, ok1 := headerText(r, "X-Caption", maxCaption)
	location, ok2 := headerText(r, "X-Location", maxLocation)
	if !ok1 || !ok2 {
		writeError(w, http.StatusBadRequest, "X-Caption (200) or X-Location (120) is too long or not percent-encoded UTF-8")
		return
	}
	position := r.Header.Get("X-Caption-Position")
	if position == "" {
		position = store.DefaultCaptionPosition
	}
	if !captionPositions[position] {
		writeError(w, http.StatusBadRequest, captionPositionError)
		return
	}
	fit := r.Header.Get("X-Fit")
	if fit == "" {
		fit = store.DefaultFit
	}
	if !store.Fits[fit] {
		writeError(w, http.StatusBadRequest, fitError)
		return
	}

	var takenAt *time.Time
	if v := r.Header.Get("X-Taken-At"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "X-Taken-At must be an RFC 3339 time")
			return
		}
		t = t.UTC()
		takenAt = &t
	}

	existing, err := s.store.FindUpload(ctx, sess.HouseholdID, albumID, clientID, sourceID)
	if err == nil {
		s.uploaded(w, r, sess, existing, false, showOn)
		return
	}
	if !errors.Is(err, store.ErrNotFound) {
		fail(w, err)
		return
	}

	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, photos.MaxUpload))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "photos can be at most 20 MB")
			return
		}
		writeError(w, http.StatusBadRequest, "couldn't read the photo")
		return
	}
	width, height, err := photos.Inspect(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, "the photo isn't a JPEG that can be read")
		return
	}

	sum := sha256.Sum256(data)
	p := store.Photo{
		ID: store.NewID(), AlbumID: albumID, Width: width, Height: height, TakenAt: takenAt,
		HouseholdID: sess.HouseholdID, ClientID: clientID, SHA256: hex.EncodeToString(sum[:]),
		Caption: nullable(caption), Location: nullable(location), CaptionPosition: position, Fit: fit,
	}
	if sourceID != "" {
		p.SourceID = &sourceID
	}
	if err := s.photos.Save(p.ID, data); err != nil {
		fail(w, err)
		return
	}

	saved, created, err := s.store.AddPhoto(ctx, p)
	if err != nil || !created {
		s.removeFiles([]string{p.ID})
	}
	if err != nil {
		fail(w, err)
		return
	}
	s.uploaded(w, r, sess, saved, created, showOn)
}

func (s *Server) uploaded(w http.ResponseWriter, r *http.Request, sess session, p store.Photo, created bool, showOn string) {
	if showOn != "" {
		if _, err := s.store.QueueCommand(r.Context(), sess.HouseholdID, showOn, "show", p.ID); err != nil {
			fail(w, err)
			return
		}
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, p)
}

func (s *Server) syncAlbum(w http.ResponseWriter, r *http.Request, sess session) {
	var body struct {
		SourceIDs []string `json:"sourceIds"`
	}
	if !readJSON(w, r, maxSyncJSON, &body) {
		return
	}
	if body.SourceIDs == nil {
		writeError(w, http.StatusBadRequest, "sourceIds is required")
		return
	}

	by := sess.Name
	if by == "" {
		by = sess.Email
	}
	removed, err := s.store.SyncAlbum(r.Context(), sess.HouseholdID, r.PathValue("id"), body.SourceIDs, by)
	if err != nil {
		fail(w, err)
		return
	}
	s.removeFiles(removed)
	writeJSON(w, http.StatusOK, map[string]int{"removed": len(removed)})
}

func (s *Server) deletePhoto(w http.ResponseWriter, r *http.Request, sess session) {
	id := r.PathValue("id")
	if err := s.store.DeletePhoto(r.Context(), sess.HouseholdID, id); err != nil {
		fail(w, err)
		return
	}
	s.removeFiles([]string{id})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getPhoto(w http.ResponseWriter, r *http.Request, sess session) {
	p, err := s.store.Photo(r.Context(), sess.HouseholdID, r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}

	edge := photos.LargeEdge
	switch r.URL.Query().Get("size") {
	case "thumb":
		edge = photos.ThumbEdge
	case "large", "":
	default:
		writeError(w, http.StatusBadRequest, "size must be thumb or large")
		return
	}

	path, err := s.photos.Sized(p.ID, edge)
	s.serveJPEG(w, r, path, err)
}

// serveJPEG sends a photo file. A photo's bytes never change, so clients may
// keep it.
func (s *Server) serveJPEG(w http.ResponseWriter, r *http.Request, path string, err error) {
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		fail(w, err)
		return
	}

	f, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		fail(w, err)
		return
	}

	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", info.ModTime(), f)
}

const (
	maxCaption           = 200
	maxLocation          = 120
	captionPositionError = "captionPosition must be topLeft, topCenter, topRight, bottomLeft, bottomCenter or bottomRight"
)

var captionPositions = map[string]bool{
	"topLeft": true, "topCenter": true, "topRight": true,
	"bottomLeft": true, "bottomCenter": true, "bottomRight": true,
}

// cleanText trims s and reports whether it's valid UTF-8 of at most max
// characters. "" means none.
func cleanText(s string, max int) (string, bool) {
	s = strings.TrimSpace(s)
	return s, utf8.ValidString(s) && utf8.RuneCountInString(s) <= max
}

// headerText reads a percent-encoded UTF-8 header.
func headerText(r *http.Request, name string, max int) (string, bool) {
	raw := r.Header.Get(name)
	if raw == "" {
		return "", true
	}
	v, err := url.PathUnescape(raw)
	if err != nil {
		return "", false
	}
	return cleanText(v, max)
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// updatePhoto changes a photo's caption, location or caption position. null
// or "" clears the caption or location.
func (s *Server) updatePhoto(w http.ResponseWriter, r *http.Request, sess session) {
	var body map[string]json.RawMessage
	if !readJSON(w, r, maxJSON, &body) {
		return
	}

	var p store.PhotoPatch
	for _, f := range []struct {
		name string
		max  int
		dst  **string
	}{{"caption", maxCaption, &p.Caption}, {"location", maxLocation, &p.Location}} {
		raw, ok := body[f.name]
		if !ok {
			continue
		}
		v := ""
		if string(raw) != "null" {
			var in string
			valid := json.Unmarshal(raw, &in) == nil
			if valid {
				v, valid = cleanText(in, f.max)
			}
			if !valid {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("%s must be text of at most %d characters, or null", f.name, f.max))
				return
			}
		}
		*f.dst = &v
	}
	if raw, ok := body["captionPosition"]; ok {
		var v string
		if json.Unmarshal(raw, &v) != nil || !captionPositions[v] {
			writeError(w, http.StatusBadRequest, captionPositionError)
			return
		}
		p.CaptionPosition = &v
	}
	if raw, ok := body["fit"]; ok {
		var v string
		if json.Unmarshal(raw, &v) != nil || !store.Fits[v] {
			writeError(w, http.StatusBadRequest, fitError)
			return
		}
		p.Fit = &v
	}

	photo, err := s.store.UpdatePhoto(r.Context(), sess.HouseholdID, r.PathValue("id"), p)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, photo)
}

const fitError = "fit must be auto, cover or whole"
