package server

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Release describes the frame agent build frames should run, from releases/latest.json, which
// agent/deploy/release.sh writes. The server only hands it out: frames check Signature against
// the key built into them, so a release this server didn't get from Nathan's Mac is refused.
type Release struct {
	Build     int    `json:"build"`
	Version   string `json:"version"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	Signature string `json:"signature"` // base64 ed25519 over "frames-agent\x00<build>\x00<sha256>"
	File      string `json:"file,omitempty"`
}

func (s *Server) latestRelease() (Release, error) {
	var r Release
	b, err := os.ReadFile(filepath.Join(s.cfg.ReleasesDir, "latest.json"))
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return r, err
	}
	if r.Build <= 0 || r.File == "" || filepath.Base(r.File) != r.File || strings.HasPrefix(r.File, ".") {
		return r, errors.New("releases/latest.json is incomplete")
	}
	return r, nil
}

// frameUpdate answers whether there's a build newer than the frame's: 204 if not.
func (s *Server) frameUpdate(w http.ResponseWriter, r *http.Request, frameID string) {
	have, _ := strconv.Atoi(r.URL.Query().Get("build"))
	rel, err := s.latestRelease()
	if errors.Is(err, fs.ErrNotExist) || (err == nil && rel.Build <= have) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	rel.File = ""
	writeJSON(w, http.StatusOK, rel)
}

// frameUpdateBinary sends the latest build's binary.
func (s *Server) frameUpdateBinary(w http.ResponseWriter, r *http.Request, frameID string) {
	rel, err := s.latestRelease()
	if err != nil {
		writeError(w, http.StatusNotFound, "no release")
		return
	}
	f, err := os.Open(filepath.Join(s.cfg.ReleasesDir, rel.File))
	if err != nil {
		writeError(w, http.StatusNotFound, "no release")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(rel.Size, 10))
	w.Header().Set("X-Build", strconv.Itoa(rel.Build))
	io.Copy(w, io.LimitReader(f, rel.Size))
}
