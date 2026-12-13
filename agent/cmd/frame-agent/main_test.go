package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestLoopbackOnly(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:8098", "localhost:8098", "[::1]:8098", "127.0.0.2:1"} {
		if err := loopbackOnly(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{":8098", "0.0.0.0:8098", "192.168.1.20:8098", "[::]:8098", "127.0.0.1"} {
		if loopbackOnly(bad) == nil {
			t.Errorf("%s allowed", bad)
		}
	}
}

func TestTVModel(t *testing.T) {
	props := map[string]string{"ro.product.manufacturer": "TCL", "ro.product.model": "Smart TV Pro"}
	get := func(k string) string { return props[k] }
	if m := tvModel("", get); m != "Android TV (TCL Smart TV Pro)" {
		t.Errorf("got %q", m)
	}
	if m := tvModel("Android TV (TCL Smart_TV_Pro)", get); m != "Android TV (TCL Smart_TV_Pro)" {
		t.Errorf("flag ignored: %q", m)
	}
	if m := tvModel("", func(string) string { return "" }); m != "Android TV" {
		t.Errorf("got %q", m)
	}
}

func TestParseSize(t *testing.T) {
	if w, h, err := parseSize("1920x1080"); err != nil || w != 1920 || h != 1080 {
		t.Fatalf("%d %d %v", w, h, err)
	}
	for _, bad := range []string{"3840x2160", "1920", "x", "8x8"} {
		if _, _, err := parseSize(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestWritePID(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agent.pid")
	if err := writePID(p); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if strings.TrimSpace(string(b)) != strconv.Itoa(os.Getpid()) {
		t.Fatalf("pid file %q", b)
	}
}
