package setupapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nathancoleman/frames/agent/internal/provision"
)

func TestPortal(t *testing.T) {
	p := &fakeProv{status: provision.Status{Mode: provision.Setup, LastError: "Wrong password for Home."}}
	h := Portal("KEY123", func() Info { return Info{FrameID: "F1"} }, p)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec
	}

	// Captive-network checks get the page, not the answer they expect, so phones open it.
	for _, path := range []string{"/", "/hotspot-detect.html", "/generate_204", "/connecttest.txt"} {
		rec := do("GET", path, "")
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Connect this frame to Wi\u2011Fi") ||
			!strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("%s: %d %q", path, rec.Code, rec.Header().Get("Content-Type"))
		}
		if strings.Contains(rec.Body.String(), "<BODY>Success</BODY>") {
			t.Fatalf("%s answered like the internet", path)
		}
	}

	rec := do("GET", "/portal/frame", "")
	var frame map[string]string
	json.Unmarshal(rec.Body.Bytes(), &frame)
	if frame["frameId"] != "F1" || frame["claimKey"] != "KEY123" {
		t.Fatalf("frame: %s", rec.Body)
	}
	if rec := do("GET", "/portal/networks", ""); !strings.Contains(rec.Body.String(), "Coleman Home") {
		t.Fatalf("networks: %s", rec.Body)
	}
	if rec := do("GET", "/portal/status", ""); !strings.Contains(rec.Body.String(), "Wrong password for Home.") {
		t.Fatalf("status: %s", rec.Body)
	}
	if rec := do("POST", "/portal/wifi", `{"ssid":"Coleman Home","password":"hunter2hunter2"}`); rec.Code != 202 || p.submitted != "Coleman Home" {
		t.Fatalf("wifi: %d %q", rec.Code, p.submitted)
	}
	if rec := do("POST", "/portal/wifi", `{"ssid":""}`); rec.Code != 400 {
		t.Fatalf("empty ssid: %d", rec.Code)
	}
	if p.activity == 0 {
		t.Fatal("the page didn't count as phone activity")
	}
}
