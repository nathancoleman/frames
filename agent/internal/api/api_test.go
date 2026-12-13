package api

import (
	"context"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestSchemes(t *testing.T) {
	for s, ok := range map[string]bool{
		"https://frames.nathancoleman.dev": true,
		"http://localhost:8090":            true,
		"http://127.0.0.1:8090":            true,
		"http://frames.nathancoleman.dev":  false,
		"http://192.168.1.5:8090":          false,
	} {
		_, err := New(s, "f", "s", "")
		if (err == nil) != ok {
			t.Errorf("%s: err %v", s, err)
		}
	}
	u, _ := url.Parse("http://localhost:1")
	if !IsLocalDev(u) {
		t.Fatal("localhost")
	}
}

// The pinned client must refuse a server whose certificate chains to another root, and
// --ca-file must let a dev CA in.
func TestPinning(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/frame/v1/hello" {
			w.Write([]byte(`{"claimed":true}`))
			return
		}
		if r.Header.Get("Authorization") != "Frame f.s" {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":"bad auth"}`))
			return
		}
		w.Write([]byte(`{"rev":3,"claimed":true,"playlist":[{"photoId":"p1","albumId":"a"}],"commands":[]}`))
	}))
	defer srv.Close()

	c, err := New(srv.URL, "f", "s", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Hello(context.Background(), Hello{}); err == nil {
		t.Fatal("untrusted certificate accepted")
	}

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600)
	c, err = New(srv.URL, "f", "s", caFile)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := c.Hello(context.Background(), Hello{})
	if err != nil || !claimed {
		t.Fatal(claimed, err)
	}
	st, err := c.State(context.Background(), 0)
	if err != nil || st.Rev != 3 || len(st.Playlist) != 1 {
		t.Fatal(st, err)
	}
	c.Secret = "wrong"
	if _, err := c.State(context.Background(), 0); !IsStatus(err, 401) {
		t.Fatal(err)
	}
}
