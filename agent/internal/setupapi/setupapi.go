// Package setupapi is the frame side of section 3 of docs/api.md: the HTTP API the iOS app
// calls over the setup hotspot at 192.168.43.1:8080.
package setupapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/nathancoleman/frames/agent/internal/provision"
	"github.com/nathancoleman/frames/agent/internal/wifi"
)

// Provisioner is the part of provision.Machine the API uses.
type Provisioner interface {
	Status() provision.Status
	Networks() []wifi.Network
	Submit(ssid, password string) error
	NotePhoneActivity()
}

type Screen struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Info struct {
	FrameID string `json:"frameId"`
	Model   string `json:"model"`
	Screen  Screen `json:"screen"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// mode maps the state machine onto the API's setup|connecting|online.
func mode(m provision.Mode) string {
	if m == provision.Starting {
		return "connecting"
	}
	return string(m)
}

// Handler serves the setup API. Every request needs X-Claim-Key, compared in constant time.
func Handler(claimKey string, info func() Info, p Provisioner) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /setup/v1/info", func(w http.ResponseWriter, r *http.Request) {
		i := info()
		writeJSON(w, 200, map[string]any{"frameId": i.FrameID, "model": i.Model, "screen": i.Screen, "mode": mode(p.Status().Mode)})
	})
	mux.HandleFunc("GET /setup/v1/networks", func(w http.ResponseWriter, r *http.Request) {
		nets := p.Networks()
		if nets == nil {
			nets = []wifi.Network{}
		}
		writeJSON(w, 200, map[string]any{"networks": nets})
	})
	mux.HandleFunc("POST /setup/v1/wifi", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			SSID     string `json:"ssid"`
			Password string `json:"password"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
			writeErr(w, 400, "body must be {ssid, password}")
			return
		}
		if err := p.Submit(body.SSID, body.Password); err != nil {
			var re *provision.RequestError
			if errors.As(err, &re) {
				writeErr(w, re.Status, re.Msg)
				return
			}
			writeErr(w, 500, err.Error())
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("GET /setup/v1/status", func(w http.ResponseWriter, r *http.Request) {
		st := p.Status()
		var lastError any
		if st.LastError != "" {
			lastError = st.LastError
		}
		writeJSON(w, 200, map[string]any{"mode": mode(st.Mode), "lastError": lastError})
	})
	want := []byte(claimKey)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get("X-Claim-Key"))
		if len(want) == 0 || subtle.ConstantTimeCompare(got, want) != 1 {
			writeErr(w, 401, "X-Claim-Key is missing or wrong")
			return
		}
		p.NotePhoneActivity()
		mux.ServeHTTP(w, r)
	})
}
