//go:build !linux

package dhcp

func bindToDevice(fd uintptr, iface string) error { return nil }
