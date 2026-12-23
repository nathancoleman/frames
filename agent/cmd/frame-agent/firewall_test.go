package main

import "testing"

func TestSetServerIPs(t *testing.T) {
	conf := "# comment\nAGENT_FLAGS=\"--x\"\nSERVER_IPS=\"104.131.96.2\"\nLAN_ADB=\"1\"\n"
	got, had := setServerIPs(conf, []string{"157.245.12.106"})
	if had != "104.131.96.2" {
		t.Errorf("had %q", had)
	}
	want := "# comment\nAGENT_FLAGS=\"--x\"\nSERVER_IPS=\"157.245.12.106\"\nLAN_ADB=\"1\"\n"
	if got != want {
		t.Errorf("got %q", got)
	}
	got, had = setServerIPs("A=1", []string{"1.2.3.4", "5.6.7.8"})
	if had != "" || got != "A=1\nSERVER_IPS=\"1.2.3.4 5.6.7.8\"\n" {
		t.Errorf("appended: %q %q", got, had)
	}
}
