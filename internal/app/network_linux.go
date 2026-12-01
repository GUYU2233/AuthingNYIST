//go:build linux
// +build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// wifiListCommand is the read-only inventory of known SSIDs and which one is
// currently associated. --rescan no keeps status checks from triggering scans.
var wifiListCommand = []string{"-t", "--escape", "no", "-f", "ACTIVE,SSID", "device", "wifi", "list", "--rescan", "no"}

// wifiRescanWait bounds how long EnsureNetwork waits for a fresh scan before
// concluding that the campus SSID really is out of range. It is a variable so
// tests do not sleep.
var wifiRescanWait = 1200 * time.Millisecond

var linuxWirelessPresent = func() (bool, error) {
	entries, e := os.ReadDir("/sys/class/net")
	if e != nil {
		return false, errors.New("cannot inspect network interfaces")
	}
	wireless := false
	for _, d := range entries {
		if _, e := os.Stat(filepath.Join("/sys/class/net", d.Name(), "wireless")); e == nil {
			wireless = true
			break
		}
	}
	return wireless, nil
}

func detectLinuxNetwork(ctx context.Context) (string, error) {
	wireless, err := linuxWirelessPresent()
	if err != nil {
		return "", err
	}
	if !wireless {
		return "", nil
	}
	b, err := commandOutput(ctx, "nmcli", wifiListCommand...)
	if err != nil {
		return "", errors.New("NetworkManager nmcli is required to inspect campus Wi-Fi; select the campus network manually")
	}
	return detectedSSIDs(string(b), true)
}

// wifiSnapshot splits a `nmcli -t --escape no -f ACTIVE,SSID` listing into the
// associated SSID and the set of SSIDs NetworkManager knows about.
func wifiSnapshot(out string) (current string, visible map[string]bool) {
	visible = make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		ssid := strings.TrimSpace(parts[1])
		if ssid == "" {
			continue
		}
		visible[ssid] = true
		if strings.TrimSpace(parts[0]) == "yes" && current == "" {
			current = ssid
		}
	}
	return current, visible
}

// ErrCampusWifiUnavailable reports that the configured campus SSID is not in
// range. EnsureNetwork refuses to switch in that case: activating the profile
// would only drop the network the user is already using.
var ErrCampusWifiUnavailable = errors.New("campus Wi-Fi is not in range")

// CampusWifiError carries the SSIDs involved so a front-end can explain exactly
// which network was kept and which one was missing.
type CampusWifiError struct {
	Target  string
	Current string
}

func (e *CampusWifiError) Error() string {
	if e.Current == "" {
		return fmt.Sprintf("当前范围内看不到 %s，未切换网络；请先在系统中连接校园 Wi-Fi", e.Target)
	}
	return fmt.Sprintf("当前范围内看不到 %s（当前连接：%s），未切换网络；请先在系统中连接校园 Wi-Fi", e.Target, e.Current)
}

func (e *CampusWifiError) Unwrap() error { return ErrCampusWifiUnavailable }

// campusSSIDVisible does a read-only check, and only when the cached scan lacks
// the target SSID asks NetworkManager to rescan once. A rescan failure is not
// fatal: it only means visibility cannot be confirmed.
func campusSSIDVisible(ctx context.Context, target string) (bool, string) {
	b, err := commandOutput(ctx, "nmcli", wifiListCommand...)
	if err != nil {
		return true, "" // Cannot verify: let activation try, as before.
	}
	current, visible := wifiSnapshot(string(b))
	if visible[target] {
		return true, current
	}
	recheck, cancel := context.WithTimeout(ctx, wifiRescanWait+2*time.Second)
	defer cancel()
	if _, err := commandOutput(recheck, "nmcli", "device", "wifi", "rescan"); err == nil {
		timer := time.NewTimer(wifiRescanWait)
		select {
		case <-recheck.Done():
			timer.Stop()
		case <-timer.C:
		}
		if b, err := commandOutput(recheck, "nmcli", wifiListCommand...); err == nil {
			current, visible = wifiSnapshot(string(b))
			if visible[target] {
				return true, current
			}
		}
	}
	return false, current
}

func ensureLinuxNetwork(ctx context.Context, cfg Config) error {
	wireless, e := linuxWirelessPresent()
	if e != nil {
		return e
	}
	if !wireless {
		return nil
	}
	b, e := commandOutput(ctx, "nmcli", wifiListCommand...)
	if e != nil {
		return errors.New("NetworkManager nmcli is required to select campus Wi-Fi")
	}
	current, visible := wifiSnapshot(string(b))
	if current == cfg.Network {
		return nil
	}
	if !visible[cfg.Network] {
		// The cached scan may simply be old; ask for one fresh scan before
		// giving up on the profile.
		if ok, live := campusSSIDVisible(ctx, cfg.Network); !ok {
			return &CampusWifiError{Target: cfg.Network, Current: live}
		}
	}
	if _, e = commandOutput(ctx, "nmcli", "--wait", "15", "connection", "up", "id", cfg.Network); e != nil {
		return fmt.Errorf("无法启用名为 %s 的 NetworkManager 连接配置；请先在系统中连接并保存该校园 Wi-Fi", cfg.Network)
	}
	b, e = commandOutput(ctx, "nmcli", wifiListCommand...)
	if e != nil {
		return errors.New("cannot verify campus Wi-Fi")
	}
	current, _ = wifiSnapshot(string(b))
	if current == cfg.Network {
		return nil
	}
	if current == "" {
		return fmt.Errorf("已请求切换到 %s，但当前没有关联任何 Wi-Fi", cfg.Network)
	}
	return fmt.Errorf("已请求切换到 %s，但当前仍连接 %s", cfg.Network, current)
}
