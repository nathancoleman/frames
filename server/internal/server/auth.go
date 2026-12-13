package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/nathancoleman/frames/server/internal/apple"
	"github.com/nathancoleman/frames/server/internal/store"
)

// session is the signed-in user of an /api request.
type session struct {
	store.User
	tokenHash string
}

func hashHex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// user requires a session token, and passes on who it belongs to.
func (s *Server) user(next func(http.ResponseWriter, *http.Request, session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			writeError(w, http.StatusUnauthorized, "sign in first")
			return
		}

		hash := hashHex(token)
		u, err := s.store.SessionUser(r.Context(), hash)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "sign in again")
			return
		}
		if err != nil {
			fail(w, err)
			return
		}

		next(w, r, session{User: u, tokenHash: hash})
	}
}

// frame requires "Authorization: Frame <frameId>.<secret>", and passes on the
// frame's id.
func (s *Server) frame(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cred, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Frame ")
		id, secret, ok2 := strings.Cut(cred, ".")
		if !ok || !ok2 || !idPattern.MatchString(id) || secret == "" {
			writeError(w, http.StatusUnauthorized, "frame credentials required")
			return
		}

		want, err := s.store.FrameSecretHash(r.Context(), id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			fail(w, err)
			return
		}
		// An unknown frame is compared against a blank hash, so it takes as
		// long as a wrong secret.
		if subtle.ConstantTimeCompare([]byte(hashHex(secret)), []byte(want)) != 1 {
			writeError(w, http.StatusUnauthorized, "wrong frame credentials")
			return
		}

		next(w, r, id)
	}
}

type signInResponse struct {
	Token     string          `json:"token"`
	User      store.User      `json:"user"`
	Household store.Household `json:"household"`
}

func (s *Server) signInWithApple(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IdentityToken string `json:"identityToken"`
		Name          string `json:"name"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}
	if s.cfg.Verifier == nil {
		writeError(w, http.StatusServiceUnavailable, "Sign in with Apple isn't set up")
		return
	}

	claims, err := s.cfg.Verifier.Verify(r.Context(), body.IdentityToken)
	if err != nil {
		log.Printf("Apple sign-in failed: %v", err)
		if errors.Is(err, apple.ErrInvalid) {
			writeError(w, http.StatusUnauthorized, "the Apple sign-in couldn't be verified")
		} else {
			writeError(w, http.StatusBadGateway, "couldn't reach Apple to check the sign-in")
		}
		return
	}

	if !s.allowed[claims.Subject] {
		// This is how Nathan finds an account's sub to add to the allowlist.
		log.Printf("sign-in rejected: Apple sub %q isn't in FRAMES_ALLOWED_APPLE_SUBS", claims.Subject)
		writeError(w, http.StatusForbidden, "this Apple account isn't allowed to use Frames")
		return
	}

	s.startSession(w, r, claims.Subject, cleanName(body.Name), claims.Email)
}

// signInDev is only routed when FRAMES_DEV=1.
func (s *Server) signInDev(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Sub  string `json:"sub"`
		Name string `json:"name"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}
	body.Sub = strings.TrimSpace(body.Sub)
	if body.Sub == "" || len(body.Sub) > 200 {
		writeError(w, http.StatusBadRequest, "sub is required")
		return
	}

	s.startSession(w, r, "dev:"+body.Sub, cleanName(body.Name), "")
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, sub, name, email string) {
	u, h, err := s.store.SignIn(r.Context(), sub, name, email)
	if err != nil {
		fail(w, err)
		return
	}

	raw := make([]byte, 32)
	rand.Read(raw)
	token := base64.RawURLEncoding.EncodeToString(raw)
	if err := s.store.CreateSession(r.Context(), u.ID, hashHex(token)); err != nil {
		fail(w, err)
		return
	}

	writeJSON(w, http.StatusOK, signInResponse{Token: token, User: u, Household: h})
}

func cleanName(name string) string {
	name = strings.TrimSpace(name)
	if len(name) > 100 {
		name = name[:100]
	}
	return strings.ToValidUTF8(name, "")
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request, sess session) {
	if err := s.store.DeleteSession(r.Context(), sess.tokenHash); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type meResponse struct {
	User      store.User      `json:"user"`
	Household store.Household `json:"household"`
	Notify    store.Notify    `json:"notify"`
}

func (s *Server) meFor(ctx context.Context, u store.User) (meResponse, error) {
	h, err := s.store.Household(ctx, u.HouseholdID)
	return meResponse{User: u, Household: h, Notify: u.Notify}, err
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, sess session) {
	out, err := s.meFor(r.Context(), sess.User)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// updateMe changes notification settings. Fields left out stay the same.
func (s *Server) updateMe(w http.ResponseWriter, r *http.Request, sess session) {
	var body struct {
		Notify *struct {
			Touched *bool `json:"touched"`
			Moved   *bool `json:"moved"`
			Offline *bool `json:"offline"`
		} `json:"notify"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}

	u := sess.User
	if n := body.Notify; n != nil {
		for _, f := range []struct {
			in  *bool
			out *bool
		}{{n.Touched, &u.Notify.Touched}, {n.Moved, &u.Notify.Moved}, {n.Offline, &u.Notify.Offline}} {
			if f.in != nil {
				*f.out = *f.in
			}
		}
		if err := s.store.SetNotify(r.Context(), u.ID, u.Notify); err != nil {
			fail(w, err)
			return
		}
	}

	s.me(w, r, session{User: u, tokenHash: sess.tokenHash})
}

func validAPNsToken(token string) bool {
	return len(token) >= 32 && len(token) <= 200 && hexPattern.MatchString(token)
}

func (s *Server) saveDevice(w http.ResponseWriter, r *http.Request, sess session) {
	var body struct {
		APNsToken   string `json:"apnsToken"`
		Environment string `json:"environment"`
	}
	if !readJSON(w, r, maxJSON, &body) {
		return
	}
	if !validAPNsToken(body.APNsToken) {
		writeError(w, http.StatusBadRequest, "apnsToken must be the device token in hex")
		return
	}
	if body.Environment != "sandbox" && body.Environment != "production" {
		writeError(w, http.StatusBadRequest, "environment must be sandbox or production")
		return
	}

	if err := s.store.SaveDevice(r.Context(), sess.ID, sess.tokenHash, strings.ToLower(body.APNsToken), body.Environment); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteDevice(w http.ResponseWriter, r *http.Request, sess session) {
	if err := s.store.DeleteDevice(r.Context(), sess.ID, strings.ToLower(r.PathValue("token"))); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
