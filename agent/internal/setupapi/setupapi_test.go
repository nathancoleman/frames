package setupapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nathancoleman/frames/agent/internal/provision"
	"github.com/nathancoleman/frames/agent/internal/wifi"
)

type fakeProv struct {
	activity  int
	submitted string
	status    provision.Status
}

func (f *fakeProv) Status() provision.Status { return f.status }
func (f *fakeProv) Networks() []wifi.Network {
	return []wifi.Network{{SSID: "Coleman Home", Signal: 4, Secure: true}}
}
func (f *fakeProv) Submit(ssid, pw string) error {
	if ssid == "" {
		return &provision.RequestError{Status: 400, Msg: "ssid must be 1–32 bytes"}
	}
	f.submitted = ssid
	return nil
}
func (f *fakeProv) NotePhoneActivity() { f.activity++ }

func TestAuth(t *testing.T) {
	p := &fakeProv{status: provision.Status{Mode: provision.Setup, LastError: "Wrong password for Home."}}
	h := Handler("KEY123", func() Info { return Info{FrameID: "F1", Model: "rk3126", Screen: Screen{1280, 800}} }, p)
	do := func(method, path, key, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if key != "" {
			req.Header.Set("X-Claim-Key", key)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	for _, key := range []string{"", "KEY12", "KEY1234", "key123"} {
		if rec := do("GET", "/setup/v1/info", key, ""); rec.Code != 401 {
			t.Fatalf("key %q: %d", key, rec.Code)
		}
	}
	if p.activity != 0 {
		t.Fatal("unauthenticated requests counted as phone activity")
	}

	rec := do("GET", "/setup/v1/info", "KEY123", "")
	var info map[string]any
	json.Unmarshal(rec.Body.Bytes(), &info)
	if rec.Code != 200 || info["frameId"] != "F1" || info["mode"] != "setup" || info["screen"].(map[string]any)["width"].(float64) != 1280 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rec = do("GET", "/setup/v1/networks", "KEY123", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"signal":4`) {
		t.Fatalf("%s", rec.Body)
	}
	rec = do("GET", "/setup/v1/status", "KEY123", "")
	if !strings.Contains(rec.Body.String(), `"lastError":"Wrong password for Home."`) {
		t.Fatalf("%s", rec.Body)
	}
	if rec = do("POST", "/setup/v1/wifi", "KEY123", `{"ssid":"Coleman Home","password":"password1"}`); rec.Code != 202 || p.submitted != "Coleman Home" {
		t.Fatalf("%d", rec.Code)
	}
	if rec = do("POST", "/setup/v1/wifi", "KEY123", `{"ssid":""}`); rec.Code != 400 {
		t.Fatalf("%d", rec.Code)
	}
	if rec = do("POST", "/setup/v1/wifi", "KEY123", `nope`); rec.Code != 400 {
		t.Fatalf("%d", rec.Code)
	}
	if p.activity != 6 {
		t.Fatalf("activity %d", p.activity)
	}
	p.status = provision.Status{Mode: provision.Online}
	rec = do("GET", "/setup/v1/status", "KEY123", "")
	if !strings.Contains(rec.Body.String(), `"lastError":null`) || !strings.Contains(rec.Body.String(), `"mode":"online"`) {
		t.Fatalf("%s", rec.Body)
	}
}
