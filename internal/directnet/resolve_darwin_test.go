package directnet

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPhysicalDNSAvoidsSystemResolver(t *testing.T) {
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go func() {
		b := make([]byte, 2048)
		for {
			n, peer, err := server.ReadFrom(b)
			if err != nil {
				return
			}
			if n < 17 {
				continue
			}
			end := 12
			for end < n && b[end] != 0 {
				end += int(b[end]) + 1
			}
			end += 5
			if end > n {
				continue
			}
			response := append([]byte(nil), b[:end]...)
			response[2], response[3] = 0x81, 0x80
			response[6], response[7] = 0, 0
			if binary.BigEndian.Uint16(b[end-4:end-2]) == 1 {
				response[7] = 1
				response = append(response, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 10, 20, 30, 40)
			}
			server.WriteTo(response, peer)
		}
	}()
	oldDHCP, oldDial := dhcpDNS, physicalDNSDial
	defer func() { dhcpDNS, physicalDNSDial = oldDHCP, oldDial }()
	dhcpDNS = func(_ context.Context, name string) ([]byte, error) {
		if name != "en0" {
			t.Errorf("unexpected device %s", name)
		}
		return []byte("invalid 192.0.2.53"), nil
	}
	physicalDNSDial = func(ctx context.Context, network, address string, source candidate) (net.Conn, error) {
		if address != "192.0.2.53:53" || source.name != "en0" || !source.ip.Equal(net.ParseIP("192.0.2.10")) {
			t.Errorf("wrong DNS route: %s %+v", address, source)
		}
		return (&net.Dialer{}).DialContext(ctx, "udp4", server.LocalAddr().String())
	}
	ip, subnet, _ := net.ParseCIDR("192.0.2.10/24")
	subnet.IP = ip
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ips, err := physicalLookup(ctx, "portal.test.invalid", []Interface{{Name: "en0", Networks: []*net.IPNet{subnet}}})
	if err != nil || len(ips) != 1 || !ips[0].IP.Equal(net.ParseIP("10.20.30.40")) {
		t.Fatalf("physical DNS: %v %v", ips, err)
	}
}

func TestDarwinSocketBoundToInterface(t *testing.T) {
	iface, err := net.InterfaceByName("lo0")
	if err != nil {
		t.Fatal(err)
	}
	for _, network := range []string{"udp4", "udp6"} {
		t.Run(network, func(t *testing.T) {
			address, level, option := "127.0.0.1:9", unix.IPPROTO_IP, unix.IP_BOUND_IF
			if network == "udp6" {
				address, level, option = "[::1]:9", unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF
			}
			conn, err := (&net.Dialer{Control: bindDevice("lo0")}).DialContext(context.Background(), network, address)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			raw, err := conn.(*net.UDPConn).SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			value := 0
			var optionErr error
			if err = raw.Control(func(fd uintptr) { value, optionErr = unix.GetsockoptInt(int(fd), level, option) }); err != nil {
				t.Fatal(err)
			}
			if optionErr != nil || value != iface.Index {
				t.Fatalf("bound interface %d, want %d: %v", value, iface.Index, optionErr)
			}
		})
	}
}
