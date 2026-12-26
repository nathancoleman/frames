package setupapi

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/nathancoleman/frames/agent/internal/provision"
	"github.com/nathancoleman/frames/agent/internal/wifi"
)

//go:embed portal.html
var portalPage []byte

// Portal is the page any phone gets after joining the setup hotspot from the frame's camera
// code: the hotspot's DNS answers every name with the frame, so a phone's captive-network check
// lands here and opens the page by itself. It needs no app and no claim key: only someone who
// can see the frame's screen knows the hotspot's password.
//
// It also hands the frame's id and claim key to the Frames app, which scans the same code.
func Portal(claimKey string, info func() Info, p Provisioner) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /portal/frame", func(w http.ResponseWriter, r *http.Request) {
		p.NotePhoneActivity()
		writeJSON(w, 200, map[string]any{"frameId": info().FrameID, "claimKey": claimKey})
	})
	mux.HandleFunc("GET /portal/networks", func(w http.ResponseWriter, r *http.Request) {
		p.NotePhoneActivity()
		nets := p.Networks()
		if nets == nil {
			nets = []wifi.Network{}
		}
		writeJSON(w, 200, map[string]any{"networks": nets})
	})
	mux.HandleFunc("GET /portal/status", func(w http.ResponseWriter, r *http.Request) {
		st := p.Status()
		var lastError any
		if st.LastError != "" {
			lastError = st.LastError
		}
		writeJSON(w, 200, map[string]any{"mode": mode(st.Mode), "lastError": lastError})
	})
	mux.HandleFunc("POST /portal/wifi", func(w http.ResponseWriter, r *http.Request) {
		p.NotePhoneActivity()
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
	// Everything else is the page: captive-network checks (Apple's hotspot-detect, Android's
	// generate_204) get it instead of the answer they expect, which is what opens it.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p.NotePhoneActivity()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(portalPage)
	})
	return mux
}
