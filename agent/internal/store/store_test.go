package store

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIdentity(t *testing.T) {
	s, _ := Open(t.TempDir())
	id, created, err := s.LoadIdentity()
	if err != nil || !created {
		t.Fatal(err, created)
	}
	if len(id.Secret) != 64 || len(id.ClaimKey) != 26 || len(id.FrameID) != 16 {
		t.Fatalf("%+v", id)
	}
	if !strings.HasPrefix(id.HotspotSSID(), "Frame-") || len(id.HotspotSSID()) != 10 {
		t.Fatal(id.HotspotSSID())
	}
	again, created, err := s.LoadIdentity()
	if err != nil || created || again != id {
		t.Fatal("identity changed on reload")
	}
	info, _ := os.Stat(filepath.Join(s.Dir, "identity.json"))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	if len(id.ClaimKeyHash()) != 64 {
		t.Fatal("hash")
	}
	if p := HotspotPassphrase(); len(p) != 8 {
		t.Fatal(p)
	}
}

func TestWiFiCreds(t *testing.T) {
	s, _ := Open(t.TempDir())
	if s.LoadWiFi() != nil {
		t.Fatal("unexpected creds")
	}
	s.SaveWiFi(WiFiCreds{SSID: "Home", Password: "hunter22"})
	if c := s.LoadWiFi(); c == nil || c.Password != "hunter22" {
		t.Fatal(c)
	}
	info, _ := os.Stat(filepath.Join(s.Dir, "wifi.json"))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	s.ForgetWiFi()
	if s.LoadWiFi() != nil {
		t.Fatal("not forgotten")
	}
}

func TestCacheLRU(t *testing.T) {
	dir := t.TempDir()
	c, err := OpenCache(dir, 300)
	if err != nil {
		t.Fatal(err)
	}
	k := func(id string) string { key, _ := CacheKey(id, 1280, 800); return key }
	blob := bytes.Repeat([]byte{1}, 100)
	c.Put(k("a"), blob)
	c.Put(k("b"), blob)
	c.Put(k("c"), blob)
	c.Get(k("a")) // a is now newer than b
	c.Put(k("d"), blob)
	if c.Has(k("b")) || !c.Has(k("a")) || !c.Has(k("c")) || !c.Has(k("d")) || c.Total() != 300 {
		t.Fatalf("after evict: b=%v a=%v total=%d", c.Has(k("b")), c.Has(k("a")), c.Total())
	}
	if _, err := os.Stat(filepath.Join(dir, k("b"))); !os.IsNotExist(err) {
		t.Fatal("evicted file still on disk")
	}
	// Reopening keeps entries and the cap.
	c2, _ := OpenCache(dir, 200)
	if c2.Len() != 2 || c2.Total() != 200 {
		t.Fatalf("reopen len %d total %d", c2.Len(), c2.Total())
	}
	if b, ok := c2.Get(k("d")); !ok || len(b) != 100 {
		t.Fatal("d missing after reopen")
	}
	c2.Wipe()
	if c2.Len() != 0 {
		t.Fatal("wipe")
	}
	if _, err := CacheKey("../etc/passwd", 1, 1); err == nil {
		t.Fatal("unsafe id accepted")
	}
}
