package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/nathancoleman/frames/agent/internal/netx"
)

// followServer keeps the firewall's server addresses in step with DNS. The firewall
// (deploy/device/firewall.sh) only lets the frame reach the server's IPs on 443, and install.sh
// writes those IPs into frame-agent.conf once. When the server moves, the frame would be locked
// out for good, so the agent resolves the server itself (DNS is always allowed out), rewrites
// SERVER_IPS when they change, and reruns the firewall.
func followServer(ctx context.Context, host, dataDir string, logf func(string, ...any)) error {
	conf := dataDir + "/frame-agent.conf"
	script := dataDir + "/firewall.sh"
	if _, err := os.Stat(script); err != nil {
		return nil // not installed with the firewall (dev runs, the TV)
	}
	ips, err := netx.Resolver().LookupIP(ctx, "ip4", host)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", host, err)
	}
	var want []string
	for _, ip := range ips {
		want = append(want, ip.String())
	}
	slices.Sort(want)
	want = slices.Compact(want)
	if len(want) == 0 {
		return nil
	}

	b, err := os.ReadFile(conf)
	if err != nil {
		return err
	}
	text, have := setServerIPs(string(b), want)
	if have == strings.Join(want, " ") {
		return nil
	}
	tmp := conf + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, conf); err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, "/system/bin/sh", script).CombinedOutput()
	logf("firewall: server moved from %q to %q: %s", have, strings.Join(want, " "), strings.TrimSpace(string(out)))
	return err
}

// setServerIPs returns conf with its SERVER_IPS line set to ips, and the value it had.
func setServerIPs(conf string, ips []string) (string, string) {
	line := `SERVER_IPS="` + strings.Join(ips, " ") + `"`
	lines := strings.Split(conf, "\n")
	for i, l := range lines {
		if v, ok := strings.CutPrefix(l, "SERVER_IPS="); ok {
			lines[i] = line
			return strings.Join(lines, "\n"), strings.Trim(v, `"`)
		}
	}
	if conf != "" && !strings.HasSuffix(conf, "\n") {
		conf += "\n"
	}
	return conf + line + "\n", ""
}

// followServerEvery runs followServer now and then every interval.
func followServerEvery(ctx context.Context, host, dataDir string, every time.Duration, logf func(string, ...any)) {
	for {
		if err := followServer(ctx, host, dataDir, logf); err != nil {
			logf("firewall: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
