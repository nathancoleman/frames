package server

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"html/template"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"strings"

	"github.com/nathancoleman/frames/server/internal/photos"
	"github.com/nathancoleman/frames/server/internal/store"
)

// GuestUploadsPerHour caps how many photos one frame's QR code takes in an hour.
const GuestUploadsPerHour = 30

//go:embed guest.html
var guestHTML string

var guestPage = template.Must(template.New("guest").Parse(guestHTML))

// publicURL is the scheme and host people reach this server at, for links on a frame's screen.
func publicURL(r *http.Request) string {
	scheme := "https"
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		scheme = p
	} else if r.TLS == nil && (strings.HasPrefix(r.Host, "localhost") || strings.HasPrefix(r.Host, "127.") || strings.HasPrefix(r.Host, "[::1]")) {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

// guestPageView serves the page a frame's QR code opens: pick a photo, say who it's from, and
// choose how the frame shows it.
func (s *Server) guestPageView(w http.ResponseWriter, r *http.Request) {
	f, err := s.store.GuestFrame(r.Context(), r.PathValue("token"))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src blob: data:; connect-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'")
	data := struct {
		OK       bool
		Name     string
		Portrait bool
	}{}
	if err == nil {
		data.OK, data.Name = true, f.Name
		data.Portrait = f.Standing == "portrait" || (f.Standing == "" && f.Orientation == "portrait")
	} else if !errors.Is(err, store.ErrNotFound) {
		fail(w, err)
		return
	} else {
		w.WriteHeader(http.StatusNotFound)
	}
	if err := guestPage.Execute(w, data); err != nil {
		log.Printf("guest page: %v", err)
	}
}

// guestUpload takes a photo from the guest page: a JPEG body, with X-Guest-Name, X-Caption and
// X-Fit. It goes in the frame's guests album and shows on the frame next.
func (s *Server) guestUpload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	f, err := s.store.GuestFrame(ctx, r.PathValue("token"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "this code has expired; scan the one on the frame again")
			return
		}
		fail(w, err)
		return
	}
	now := s.cfg.Now()
	if s.guestUploads.recent(f.ID, now) >= GuestUploadsPerHour {
		writeError(w, http.StatusTooManyRequests, "this frame has had a lot of photos lately; try again in an hour")
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "image/jpeg" {
		writeError(w, http.StatusUnsupportedMediaType, "send the photo as Content-Type: image/jpeg")
		return
	}
	who, ok1 := headerText(r, "X-Guest-Name", 40)
	caption, ok2 := headerText(r, "X-Caption", maxCaption)
	if !ok1 || !ok2 {
		writeError(w, http.StatusBadRequest, "the name or caption is too long")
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
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, photos.MaxUpload))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "photos can be at most 20 MB")
		return
	}
	width, height, err := photos.Inspect(data)
	if err != nil {
		writeError(w, http.StatusBadRequest, "that photo couldn't be read")
		return
	}
	s.guestUploads.add(f.ID, now)

	albumID, err := s.store.GuestAlbum(ctx, f)
	if err != nil {
		fail(w, err)
		return
	}
	text := caption
	switch {
	case who != "" && caption != "":
		text = caption + " — " + who
	case who != "":
		text = "From " + who
	}
	sum := sha256.Sum256(data)
	p := store.Photo{
		ID: store.NewID(), AlbumID: albumID, Width: width, Height: height, HouseholdID: f.HouseholdID,
		SHA256: hex.EncodeToString(sum[:]), Caption: nullable(text), Fit: fit,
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
	if _, err := s.store.QueueCommand(ctx, f.HouseholdID, f.ID, "show", saved.ID); err != nil {
		fail(w, err)
		return
	}
	detail := who
	if detail == "" {
		detail = "Someone"
	}
	s.push(f, "guest", detail)
	writeJSON(w, http.StatusCreated, map[string]string{"frame": f.Name})
}

// frameSettings lets a frame change its own interval or brightness from its screen.
func (s *Server) frameSettings(w http.ResponseWriter, r *http.Request, frameID string) {
	var body struct {
		IntervalSeconds *int `json:"intervalSeconds"`
		Brightness      *int `json:"brightness"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}
	if body.IntervalSeconds != nil && (*body.IntervalSeconds < 10 || *body.IntervalSeconds > 86400) {
		writeError(w, http.StatusBadRequest, "intervalSeconds must be 10 to 86400")
		return
	}
	if body.Brightness != nil && (*body.Brightness < 10 || *body.Brightness > 100) {
		writeError(w, http.StatusBadRequest, "brightness must be 10 to 100")
		return
	}
	if _, err := s.store.UpdateFromFrame(r.Context(), frameID, store.FramePatch{IntervalSeconds: body.IntervalSeconds, Brightness: body.Brightness}); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// frameHide stops the frame showing a photo, at the request of someone at the frame.
func (s *Server) frameHide(w http.ResponseWriter, r *http.Request, frameID string) {
	if err := s.store.HidePhoto(r.Context(), frameID, r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// unhidePhotos shows every photo hidden on a frame again.
func (s *Server) unhidePhotos(w http.ResponseWriter, r *http.Request, sess session) {
	if err := s.store.UnhidePhotos(r.Context(), sess.HouseholdID, r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// framePhotoFit changes how a photo is shown (cover or whole) from the frame's controls.
func (s *Server) framePhotoFit(w http.ResponseWriter, r *http.Request, frameID string) {
	var body struct {
		Fit string `json:"fit"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}
	if !store.Fits[body.Fit] {
		writeError(w, http.StatusBadRequest, fitError)
		return
	}
	f, err := s.store.FrameByID(r.Context(), frameID)
	if err == nil && f.HouseholdID == "" {
		err = store.ErrNotFound
	}
	if err != nil {
		fail(w, err)
		return
	}
	if _, err := s.store.UpdatePhoto(r.Context(), f.HouseholdID, r.PathValue("id"), store.PhotoPatch{Fit: &body.Fit}); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// hidePhoto stops a household frame showing one photo, from the app.
func (s *Server) hidePhoto(w http.ResponseWriter, r *http.Request, sess session) {
	var body struct {
		PhotoID string `json:"photoId"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}
	id := r.PathValue("id")
	if _, err := s.store.Frame(r.Context(), sess.HouseholdID, id); err != nil {
		fail(w, err)
		return
	}
	if err := s.store.HidePhoto(r.Context(), id, body.PhotoID); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// CodeTriesPerHour caps wrong codes from one address, so codes can't be guessed.
const CodeTriesPerHour = 20

//go:embed home.html
var homeHTML string

var homeTemplate = template.Must(template.New("home").Parse(homeHTML))

func (s *Server) renderHome(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	w.WriteHeader(status)
	if err := homeTemplate.Execute(w, struct{ Code, Error string }{code, msg}); err != nil {
		log.Printf("home page: %v", err)
	}
}

// homePage is the site's front page: type a frame's code to add a photo to it.
func (s *Server) homePage(w http.ResponseWriter, r *http.Request) {
	s.renderHome(w, http.StatusOK, "", "")
}

// enterCode sends a typed code on to that frame's guest page.
func (s *Server) enterCode(w http.ResponseWriter, r *http.Request) {
	typed := r.URL.Query().Get("c")
	addr := clientAddr(r)
	now := s.cfg.Now()
	if s.codeTries.recent(addr, now) >= CodeTriesPerHour {
		s.renderHome(w, http.StatusTooManyRequests, typed, "Too many tries. Wait an hour, or scan the code on the frame.")
		return
	}
	token, err := s.store.GuestTokenForCode(r.Context(), typed)
	if errors.Is(err, store.ErrNotFound) {
		s.codeTries.add(addr, now)
		s.renderHome(w, http.StatusNotFound, typed, "That code doesn't match a frame. Check the one on its screen; codes change every day.")
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	http.Redirect(w, r, "/g/"+token, http.StatusSeeOther)
}

// clientAddr is the visitor's address. Behind the proxy it's the last X-Forwarded-For entry,
// the one the proxy added; earlier entries come from the client and can be made up.
func clientAddr(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		parts := strings.Split(f, ",")
		return strings.TrimSpace(parts[len(parts)-1])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
