package dhcp

import (
	"context"
	"fmt"
	"net"
	"syscall"
)

// ListenUDP opens a broadcast-capable UDP socket on port, tied to iface where the OS allows
// (SO_BINDTODEVICE on Linux), so DHCP and DNS only serve the hotspot.
func ListenUDP(iface string, ip net.IP, port int) (net.PacketConn, error) {
	lc := net.ListenConfig{Control: func(network, address string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			if e := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_BROADCAST, 1); e != nil {
				serr = e
				return
			}
			syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			if iface != "" {
				if e := bindToDevice(fd, iface); e != nil {
					serr = fmt.Errorf("bind to %s: %w", iface, e)
				}
			}
		})
		if err != nil {
			return err
		}
		return serr
	}}
	host := ""
	if ip != nil {
		host = ip.String()
	}
	return lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort(host, fmt.Sprint(port)))
}
