package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testConfig() Config {
	c := DefaultConfig()
	c.Username = "test-user"
	c.Password = "test-password-not-a-real-secret"
	return c
}
func TestConfigDefaultsValidation(t *testing.T) {
	c, e := Load(filepath.Join(t.TempDir(), "missing"))
	if e != nil || c != DefaultConfig() {
		t.Fatalf("missing config defaults: %v", e)
	}
	for _, alter := range []func(*Config){func(c *Config) { c.Network = "evil" }, func(c *Config) { c.Host = "https://name:secret@example.test" }, func(c *Config) { c.Host = "https://example.test/path" }, func(c *Config) { c.Host = "ftp://example.test" }, func(c *Config) { c.AcID = "0" }, func(c *Config) { c.Username = "a\nb" }, func(c *Config) { c.Username = "a@" }} {
		bad := testConfig()
		alter(&bad)
		if bad.Validate() == nil {
			t.Fatal("invalid config accepted")
		}
	}
}
func TestConfigRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings", "config.json")
	c := testConfig()
	c.AutoStart = true
	c.StartMinimized = true
	c.Background = true
	c.AutoConnect = true
	if e := Save(p, c); e != nil {
		t.Fatal(e)
	}
	got, e := Load(p)
	if e != nil || got != c {
		t.Fatalf("round trip failed: %v", e)
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	if runtime.GOOS == "windows" && strings.Contains(string(b), c.Password) {
		t.Fatal("plaintext Windows password")
	}
	if runtime.GOOS != "windows" {
		f, _ := os.Stat(p)
		d, _ := os.Stat(filepath.Dir(p))
		if f.Mode().Perm() != 0600 || d.Mode().Perm() != 0700 {
			t.Fatal("insecure permissions")
		}
	}
	c.Network = "invalid"
	if Save(p, c) == nil {
		t.Fatal("invalid save accepted")
	}
	got, e = Load(p)
	if e != nil || got.Network != "nyist-tec" {
		t.Fatal("failed save corrupted previous config")
	}
}
func TestAccountNormalization(t *testing.T) {
	for _, x := range []struct {
		want, got, domain string
		ok                bool
	}{{"alice", "alice", "nyisttec", true}, {"alice@nyisttec", "alice", "nyisttec", true}, {"alice@nyisttec", "alice@nyisttec", "", true}, {"alice", "bob", "nyisttec", false}, {"alice@nyisttec", "alice", "other", false}, {"", "alice", "nyisttec", false}, {"Alice", "alice", "nyisttec", false}} {
		if sameAccount(x.want, x.got, x.domain) != x.ok {
			t.Fatalf("account normalization wrong for %q/%q", x.want, x.got)
		}
	}
}
func mockPortal(t *testing.T, handler http.HandlerFunc) (Config, func()) {
	t.Helper()
	srv := httptest.NewServer(handler)
	c := testConfig()
	c.Host = srv.URL
	return c, srv.Close
}
func TestInspectStatusSeparatesLocalLinkAndPortal(t *testing.T) {
	original := localNetworkStatus
	defer func() { localNetworkStatus = original }()
	for _, message := range []string{"No network connection", "Not on selected campus Wi-Fi", ""} {
		t.Run(message, func(t *testing.T) {
			localNetworkStatus = func(context.Context, Config) (string, error) { return message, nil }
			calls := 0
			c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/cgi-bin/rad_user_info" {
					t.Error("status check must be read-only")
				}
				w.Write([]byte(`{"error":"not_online_error","ecode":0}`))
			})
			defer close()
			s, err := InspectStatus(context.Background(), c)
			if err != nil || s.Online {
				t.Fatalf("status: %+v %v", s, err)
			}
			if message != "" {
				if s.Message != message || calls != 0 {
					t.Fatalf("disconnected link accessed portal: %+v calls=%d", s, calls)
				}
			} else if s.Message != "Disconnected" || calls != 1 {
				t.Fatalf("unauthenticated status: %+v calls=%d", s, calls)
			}
		})
	}
}

func TestInspectStatusDoesNotMisreportUnreachablePortalAsOffline(t *testing.T) {
	original := localNetworkStatus
	defer func() { localNetworkStatus = original }()
	localNetworkStatus = func(context.Context, Config) (string, error) { return "", nil }
	c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	defer close()
	if _, err := InspectStatus(context.Background(), c); err == nil || !strings.Contains(err.Error(), "status is unavailable") {
		t.Fatalf("unreachable portal must remain unknown: %v", err)
	}
}

func TestCheckOnlyReadsAndMatchesAccount(t *testing.T) {
	c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cgi-bin/rad_user_info" {
			t.Errorf("unexpected mutation endpoint %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]string{"error": "ok", "user_name": "different-user", "domain": "nyisttec", "online_ip": "192.0.2.1"})
	})
	defer close()
	s, e := Check(context.Background(), c)
	if e != nil || s.Online || s.Username != "different-user" || s.Message == "" {
		t.Fatalf("wrong-account status: %+v %v", s, e)
	}
	if _, e = Connect(context.Background(), c); !errors.Is(e, ErrOtherAccount) {
		t.Fatal("other account was not protected")
	}
	if e = Disconnect(context.Background(), c); !errors.Is(e, ErrOtherAccount) {
		t.Fatal("other account disconnect not rejected")
	}
}
func TestCheckOfflineAndJSONP(t *testing.T) {
	c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("authing_callback({\"error\":\"not_online_error\"});"))
	})
	defer close()
	s, e := Check(context.Background(), c)
	if e != nil || s.Online || s.Message != "Disconnected" {
		t.Fatalf("offline status: %+v %v", s, e)
	}
}
func TestOfflinePortalVariants(t *testing.T) {
	for _, body := range []string{
		`authing_callback({"error":"not_online_error","ecode":0});`,
		`authing_callback({"error":"not_online_error","ecode":"0"});`,
		`not_online_error`,
	} {
		t.Run(body, func(t *testing.T) {
			c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(body))
			})
			defer close()
			s, err := Check(context.Background(), c)
			if err != nil || s.Online || s.Message != "Disconnected" {
				t.Fatalf("offline status: %+v %v", s, err)
			}
		})
	}
}

// mockSelectedCampusNetwork supplies native read-only transcripts on every OS.
// Reject unexpected commands so authentication tests cannot silently switch Wi-Fi.
func mockSelectedCampusNetwork(t *testing.T) {
	t.Helper()
	original := commandOutput
	t.Cleanup(func() { commandOutput = original })
	commandOutput = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		switch name + " " + strings.Join(args, " ") {
		case "netsh wlan show interfaces":
			return []byte("SSID : nyist-tec\n"), nil
		case "nmcli -t --escape no -f ACTIVE,SSID device wifi list --rescan no":
			return []byte("yes:nyist-tec\n"), nil
		case "/usr/sbin/networksetup -listallhardwareports":
			return []byte("Hardware Port: Wi-Fi\nDevice: en0\n"), nil
		case "/sbin/route -n get default":
			return []byte("interface: en0\n"), nil
		case "/usr/sbin/networksetup -getairportnetwork en0":
			return []byte("Current Wi-Fi Network: nyist-tec\n"), nil
		default:
			t.Errorf("unexpected network command: %s %v", name, args)
			return nil, errors.New("unexpected network command")
		}
	}
}

func TestSelectedCampusNetworkMockSupportsMac(t *testing.T) {
	mockSelectedCampusNetwork(t)
	if err := ensureMacNetwork(context.Background(), testConfig()); err != nil {
		t.Fatal(err)
	}
	ssid, err := detectMacNetwork(context.Background())
	if err != nil || ssid != "nyist-tec" {
		t.Fatalf("detected network: %q %v", ssid, err)
	}
}

func TestOfflineConnectAuthenticatesWithNumericEcode(t *testing.T) {
	mockSelectedCampusNetwork(t)
	loggedIn := false
	logins := 0
	c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/rad_user_info":
			if loggedIn {
				w.Write([]byte(`authing_callback({"error":"ok","ecode":0,"user_name":"test-user"})`))
			} else {
				w.Write([]byte(`authing_callback({"error":"not_online_error","ecode":0})`))
			}
		case "/cgi-bin/get_challenge":
			w.Write([]byte(`authing_callback({"res":"ok","ecode":0,"challenge":"0123456789abcdef0123456789abcdef","client_ip":"192.0.2.2"})`))
		case "/cgi-bin/srun_portal":
			if r.URL.Query().Get("action") != "login" {
				t.Error("expected login")
			}
			logins++
			loggedIn = true
			w.Write([]byte(`authing_callback({"error":"ok","ecode":0})`))
		default:
			t.Error("unexpected endpoint")
		}
	})
	defer close()
	s, err := Connect(context.Background(), c)
	if err != nil || !s.Online || logins != 1 {
		t.Fatalf("offline connect: %+v %v (logins=%d)", s, err, logins)
	}
}

func TestPlainOfflineSentinelNotAcceptedForLogin(t *testing.T) {
	c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("not_online_error"))
	})
	defer close()
	if _, err := portalGet(context.Background(), c, "/cgi-bin/srun_portal", map[string][]string{}); err == nil {
		t.Fatal("plain-text sentinel accepted for login")
	}
}

func TestInvalidStatusIsNotOffline(t *testing.T) {
	for _, body := range []string{`<html>captive portal</html>`, `{"ecode":0}`, `null`} {
		c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(body))
		})
		if _, err := Check(context.Background(), c); err == nil {
			t.Errorf("invalid status accepted: %s", body)
		}
		close()
	}
}

func TestOnlineConnectAndCancelledRunDoNotMutate(t *testing.T) {
	mockSelectedCampusNetwork(t)
	calls := 0
	c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/cgi-bin/rad_user_info" {
			t.Error("mutation attempted")
		}
		json.NewEncoder(w).Encode(map[string]string{"error": "ok", "user_name": "test-user", "domain": "nyisttec"})
	})
	defer close()
	s, e := Connect(context.Background(), c)
	if e != nil || !s.Online || calls != 2 {
		t.Fatalf("online connect: %v", e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	reports := 0
	e = Run(ctx, c, func(s Status) { reports++; cancel() })
	if !errors.Is(e, context.Canceled) || reports != 1 {
		t.Fatalf("run cancellation: %v", e)
	}
}
func TestAuthenticationRejectIsTerminalAndDoesNotExposeSecrets(t *testing.T) {
	mutations := 0
	c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/get_challenge":
			json.NewEncoder(w).Encode(map[string]string{"res": "ok", "challenge": "0123456789abcdef0123456789abcdef", "client_ip": "192.0.2.2"})
		case "/cgi-bin/srun_portal":
			mutations++
			if r.URL.Query().Get("action") != "login" {
				t.Error("wrong action")
			}
			json.NewEncoder(w).Encode(map[string]string{"error": "password-test-password-not-a-real-secret", "ecode": "E2553"})
		default:
			t.Error("unexpected endpoint")
		}
	})
	defer close()
	e := authenticate(context.Background(), c, false)
	if !errors.Is(e, ErrCredentials) || strings.Contains(e.Error(), c.Password) || mutations != 1 {
		t.Fatal("unsafe rejection handling")
	}
}
func TestDisconnectUsesOnlineSessionAndConfirmsOffline(t *testing.T) {
	for _, domain := range []string{"nyisttec", "@nyisttec"} {
		t.Run(domain, func(t *testing.T) {
			loggedOut := false
			checks, logouts := 0, 0
			c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/cgi-bin/rad_user_info":
					checks++
					if loggedOut {
						w.Write([]byte(`{"error":"not_online_error","ecode":0}`))
					} else {
						json.NewEncoder(w).Encode(map[string]string{"error": "ok", "user_name": "test-user", "domain": domain, "online_ip": "192.0.2.8"})
					}
				case "/cgi-bin/srun_portal":
					q := r.URL.Query()
					if q.Get("action") != "logout" || q.Get("username") != "test-user@nyisttec" || q.Get("ip") != "192.0.2.8" || q.Get("ac_id") != "1" {
						t.Errorf("incorrect session parameters: %v", q)
					}
					if q.Has("password") || q.Has("info") || q.Has("chksum") {
						t.Error("logout should match official simple request")
					}
					logouts++
					loggedOut = true
					w.Write([]byte(`{"error":"ok","ecode":0}`))
				default:
					t.Error("logout must not fetch challenge")
				}
			})
			defer close()
			if err := Disconnect(context.Background(), c); err != nil || checks != 2 || logouts != 1 {
				t.Fatalf("logout failed: %v checks=%d logouts=%d", err, checks, logouts)
			}
		})
	}
}

func TestDisconnectDoesNotTrustSuccessWithoutOfflineStatus(t *testing.T) {
	c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cgi-bin/srun_portal" {
			w.Write([]byte(`{"error":"ok"}`))
		} else {
			w.Write([]byte(`{"error":"ok","user_name":"test-user","online_ip":"192.0.2.8"}`))
		}
	})
	defer close()
	if err := Disconnect(context.Background(), c); err == nil || !strings.Contains(err.Error(), "still online") {
		t.Fatalf("false logout success: %v", err)
	}
}

func TestContextCancellationAndSanitizedTransportErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := testConfig()
	_, e := Check(ctx, c)
	if !errors.Is(e, context.Canceled) {
		t.Fatalf("cancel: %v", e)
	}
	c.Host = "http://127.0.0.1:1"
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, e = portalGet(ctx, c, "/cgi-bin/srun_portal", map[string][]string{"password": {c.Password}})
	if e == nil || strings.Contains(e.Error(), c.Password) || strings.Contains(e.Error(), "password=") {
		t.Fatal("transport error leaked request")
	}
}
func TestSSIDParsing(t *testing.T) {
	if !hasSSID("    SSID : nyist-tec\n BSSID : 00:00:00:00:00:00", "nyist-tec") || hasSSID("BSSID : nyist-tec", "nyist-tec") || hasSSID("SSID : nyist-tec-other", "nyist-tec") {
		t.Fatal("SSID parsing")
	}
}

func TestMacManualConnectWithRedactedSSID(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS manual mode")
	}
	old := commandOutput
	defer func() { commandOutput = old }()
	commandOutput = func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch args[0] {
		case "-listallhardwareports":
			return []byte("Hardware Port: Wi-Fi\nDevice: en0\n"), nil
		case "-n":
			return []byte("interface: en0\n"), nil
		case "-getairportnetwork":
			return []byte("Current Wi-Fi Network: <redacted>"), nil
		default:
			t.Fatalf("manual mode attempted network mutation: %s %v", name, args)
			return nil, nil
		}
	}
	loggedIn := false
	logins := 0
	c, close := mockPortal(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/rad_user_info":
			if loggedIn {
				w.Write([]byte(`authing_callback({"error":"ok","ecode":0,"user_name":"test-user"})`))
			} else {
				w.Write([]byte(`authing_callback({"error":"not_online_error","ecode":0})`))
			}
		case "/cgi-bin/get_challenge":
			w.Write([]byte(`authing_callback({"res":"ok","ecode":0,"challenge":"0123456789abcdef0123456789abcdef","client_ip":"192.0.2.2"})`))
		case "/cgi-bin/srun_portal":
			if r.URL.Query().Get("action") != "login" {
				t.Error("expected login")
			}
			logins++
			loggedIn = true
			w.Write([]byte(`authing_callback({"error":"ok","ecode":0})`))
		default:
			t.Error("unexpected endpoint")
		}
	})
	defer close()
	c.ManualNetwork = true
	s, err := Connect(context.Background(), c)
	if err != nil || !s.Online || logins != 1 {
		t.Fatalf("offline connect: %+v %v (logins=%d)", s, err, logins)
	}
}
