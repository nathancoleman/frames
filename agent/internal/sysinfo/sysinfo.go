// Package sysinfo reads what the frame reports about itself.
package sysinfo

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Model is /proc/device-tree/model, else Android's ro.product.model, else the OS/arch.
func Model() string {
	if b, err := os.ReadFile("/proc/device-tree/model"); err == nil {
		if m := strings.TrimSpace(strings.Trim(string(b), "\x00")); m != "" {
			return m
		}
	}
	if m := Getprop("ro.product.model"); m != "" {
		return m
	}
	return runtime.GOOS + "/" + runtime.GOARCH
}

// Getprop reads an Android system property, or "" off Android.
func Getprop(name string) string {
	if _, err := os.Stat("/system/bin/getprop"); err != nil {
		return ""
	}
	out, err := exec.Command("/system/bin/getprop", name).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Location picks the frame's time zone: the flag, $TZ, Android's persist.sys.timezone, else
// the system's. Zone data is embedded (time/tzdata), since Android's isn't where Go looks.
func Location(flag string) (*time.Location, string) {
	for _, name := range []string{flag, os.Getenv("TZ"), Getprop("persist.sys.timezone")} {
		if name == "" {
			continue
		}
		if loc, err := time.LoadLocation(name); err == nil {
			return loc, name
		}
	}
	return time.Local, time.Local.String()
}
