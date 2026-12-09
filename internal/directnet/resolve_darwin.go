package directnet

import (
	"context"
	"net"
	"os/exec"
	"strings"
	"time"
)

var dhcpDNS = func(ctx context.Context, device string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/sbin/ipconfig", "getoption", device, "domain_name_server").Output()
}

var physicalDNSDial = func(ctx context.Context, network, address string, source candidate) (net.Conn, error) {
	var addr net.Addr = &net.UDPAddr{IP: source.ip}
	if strings.HasPrefix(network, "tcp") {
		addr = &net.TCPAddr{IP: source.ip}
	}
	dialer := net.Dialer{Timeout: 2 * time.Second, LocalAddr: addr, Control: bindDevice(source.name)}
	return dialer.DialContext(ctx, network, address)
}

// DHCP DNS belongs to the actual link; system DNS may point at a TUN fake-IP
// resolver. Keep the original hostname in HTTP/TLS for certificate validation.
func physicalLookup(ctx context.Context, host string, links []Interface) ([]net.IPAddr, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IPAddr{{IP: ip}}, nil
	}
	for _, link := range links {
		if !strings.HasPrefix(link.Name, "en") {
			continue
		}
		output, err := dhcpDNS(ctx, link.Name)
		if err != nil {
			continue
		}
		for _, server := range strings.Fields(string(output)) {
			ip := net.ParseIP(server)
			if ip == nil || ip.IsUnspecified() || ip.IsLoopback() {
				continue
			}
			sources := selectInterfaces([]Interface{link}, ip)
			if len(sources) == 0 {
				continue
			}
			source := sources[0]
			resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return physicalDNSDial(ctx, network, net.JoinHostPort(server, "53"), source)
			}}
			lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			ips, err := resolver.LookupIPAddr(lookupCtx, host)
			cancel()
			if err == nil && len(ips) > 0 {
				return ips, nil
			}
		}
	}
	// Static networks may have no DHCP lease. Retain system DNS as a fallback;
	// socket binding still applies, and no routes or DNS settings are modified.
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}
