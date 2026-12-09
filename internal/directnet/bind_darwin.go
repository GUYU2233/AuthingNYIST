package directnet

import (
	"net"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// Bind the socket to the physical interface as well as its source address.
// Source binding alone still permits a macOS VPN's default route to capture it.
func bindDevice(name string) func(string, string, syscall.RawConn) error {
	return func(network, _ string, raw syscall.RawConn) error {
		iface, err := net.InterfaceByName(name)
		if err != nil {
			return err
		}
		var bindErr error
		err = raw.Control(func(fd uintptr) {
			if strings.HasSuffix(network, "6") {
				bindErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF, iface.Index)
			} else {
				bindErr = unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_BOUND_IF, iface.Index)
			}
		})
		if err != nil {
			return err
		}
		return bindErr
	}
}
