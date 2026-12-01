//go:build linux

package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestCheckReportsDetectedNetwork(t *testing.T) {
	oldCommand, oldWireless := commandOutput, linuxWirelessPresent
	defer func() { commandOutput = oldCommand; linuxWirelessPresent = oldWireless }()
	linuxWirelessPresent = func() (bool, error) { return true, nil }
	commandOutput = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name != "nmcli" || strings.Contains(strings.Join(args, " "), "connection up") {
			t.Fatal("status must only inspect Wi-Fi")
		}
		return []byte("yes:nyist-stu"), nil
	}
	cfg, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"error":"not_online_error"}`))
	})
	defer close()
	cfg.Network = "auto"
	s, err := Check(context.Background(), cfg)
	if err != nil || s.Network != "nyist-stu" || s.Online {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestAutoLinuxNeverSwitchesWiFi(t *testing.T) {
	oldCommand, oldWireless := commandOutput, linuxWirelessPresent
	defer func() { commandOutput = oldCommand; linuxWirelessPresent = oldWireless }()
	for _, tc := range []struct {
		name, output                   string
		wireless, commandFail, wantErr bool
	}{
		{name: "teacher", output: "yes:nyist-tec", wireless: true},
		{name: "student", output: "yes:nyist-stu", wireless: true},
		{name: "unknown", output: "yes:home", wireless: true, wantErr: true},
		{name: "disassociated", output: "no:nyist-tec", wireless: true},
		{name: "wired"},
		{name: "missing nmcli", wireless: true, commandFail: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			linuxWirelessPresent = func() (bool, error) { return tc.wireless, nil }
			calls := 0
			commandOutput = func(ctx context.Context, name string, args ...string) ([]byte, error) {
				calls++
				if name != "nmcli" || strings.Join(args, " ") != "-t --escape no -f ACTIVE,SSID device wifi list --rescan no" {
					t.Fatalf("unsafe command %s %v", name, args)
				}
				if tc.commandFail {
					return nil, errors.New("private error")
				}
				return []byte(tc.output), nil
			}
			cfg := DefaultConfig()
			cfg.Network = "auto"
			err := EnsureNetwork(context.Background(), cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v", err)
			}
			if !tc.wireless && calls != 0 {
				t.Fatal("wired fallback invoked nmcli")
			}
			if err != nil && strings.Contains(err.Error(), "private") {
				t.Fatal("raw error leaked")
			}
		})
	}
}

// TestEnsureLinuxNetworkKeepsWorkingNetworkWhenCampusIsInvisible covers the
// case that used to surface as "selected Wi-Fi profile does not match campus
// SSID": the campus SSID is not in range, so nothing must be switched and the
// error must name both networks.
func TestEnsureLinuxNetworkKeepsWorkingNetworkWhenCampusIsInvisible(t *testing.T) {
	oldCommand, oldWireless, oldWait := commandOutput, linuxWirelessPresent, wifiRescanWait
	defer func() { commandOutput, linuxWirelessPresent, wifiRescanWait = oldCommand, oldWireless, oldWait }()
	linuxWirelessPresent = func() (bool, error) { return true, nil }
	wifiRescanWait = 0
	var calls []string
	commandOutput = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		joined := name + " " + strings.Join(args, " ")
		calls = append(calls, joined)
		switch {
		case strings.Contains(joined, "wifi list"):
			return []byte("yes:home-wifi\nno:neighbour-ap"), nil
		case strings.Contains(joined, "device wifi rescan"):
			return nil, nil
		case strings.Contains(joined, "connection up"):
			t.Fatalf("must not switch away from a working network: %s", joined)
		}
		return nil, errors.New("unexpected command " + joined)
	}
	cfg := DefaultConfig()
	cfg.Network = "nyist-tec"
	err := EnsureNetwork(context.Background(), cfg)
	if !errors.Is(err, ErrCampusWifiUnavailable) {
		t.Fatalf("err = %v, want ErrCampusWifiUnavailable", err)
	}
	var detail *CampusWifiError
	if !errors.As(err, &detail) || detail.Target != "nyist-tec" || detail.Current != "home-wifi" {
		t.Fatalf("detail = %#v", detail)
	}
	if !strings.Contains(err.Error(), "home-wifi") || !strings.Contains(err.Error(), "nyist-tec") {
		t.Fatalf("message must name both networks: %q", err.Error())
	}
}

// TestEnsureLinuxNetworkActivatesVisibleCampusProfile checks the happy path:
// the SSID is visible but not active, so the saved profile is activated.
func TestEnsureLinuxNetworkActivatesVisibleCampusProfile(t *testing.T) {
	oldCommand, oldWireless, oldWait := commandOutput, linuxWirelessPresent, wifiRescanWait
	defer func() { commandOutput, linuxWirelessPresent, wifiRescanWait = oldCommand, oldWireless, oldWait }()
	linuxWirelessPresent = func() (bool, error) { return true, nil }
	wifiRescanWait = 0
	switched := false
	commandOutput = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		joined := name + " " + strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "connection up"):
			if !strings.HasSuffix(joined, "id nyist-tec") {
				t.Fatalf("wrong profile: %s", joined)
			}
			switched = true
			return nil, nil
		case strings.Contains(joined, "wifi list"):
			if switched {
				return []byte("yes:nyist-tec\nno:home-wifi"), nil
			}
			return []byte("yes:home-wifi\nno:nyist-tec"), nil
		}
		return nil, errors.New("unexpected command " + joined)
	}
	cfg := DefaultConfig()
	cfg.Network = "nyist-tec"
	if err := EnsureNetwork(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if !switched {
		t.Fatal("visible campus profile was never activated")
	}
}
