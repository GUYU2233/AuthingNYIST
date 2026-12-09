package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Palvef/AuthingNYIST/internal/app"
)

func TestMacConfigJSONRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := app.DefaultConfig()
	cfg.Username = "user"
	cfg.Password = "secret no argv"
	b, _ := json.Marshal(cfg)
	input, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	input.Write(b)
	input.Seek(0, 0)
	var out, errOut bytes.Buffer
	if err = macMain(context.Background(), []string{"--config", path, "--save-config-stdin"}, input, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 || errOut.Len() != 0 {
		t.Fatal("save output must remain empty")
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("configuration is not private")
		}
	}
	if err = macMain(context.Background(), []string{"--config", path, "--config-json"}, input, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	var got app.Config
	if err = json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got != cfg {
		t.Fatalf("config mismatch")
	}
}
func TestMacConfigRejectsBadInputWithoutEcho(t *testing.T) {
	for _, text := range []string{`null`, `[]`, `{"password":"secret","unknown":true}`, `{} {}`, `{"network":"evil","password":"secret"}`, `{"autoStart":true,"password":"secret"}`, strings.Repeat("x", 1024*1024+1)} {
		in, err := os.CreateTemp(t.TempDir(), "stdin")
		if err != nil {
			t.Fatal(err)
		}
		in.WriteString(text)
		in.Seek(0, 0)
		path := filepath.Join(t.TempDir(), "config.json")
		var out, errOut bytes.Buffer
		err = macMain(context.Background(), []string{"--config", path, "--save-config-stdin"}, in, &out, &errOut)
		in.Close()
		if err == nil {
			t.Fatal("invalid input accepted")
		}
		if strings.Contains(err.Error(), "secret") {
			t.Fatal("input echoed")
		}
		if out.Len() != 0 {
			t.Fatal("failure must not emit stdout")
		}
		if _, err = os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("bad input wrote config")
		}
	}
}
func TestMacCLIUnsupportedAndExclusive(t *testing.T) {
	for _, args := range [][]string{{"--autostart", "enable"}, {"--system"}, {"--status-json", "--connect"}, {"--config-json", "--save-config-stdin"}, {"--password", "secret"}, {"connect"}} {
		var out, errOut bytes.Buffer
		if err := macMain(context.Background(), args, os.Stdin, &out, &errOut); err == nil {
			t.Fatal("expected error", args)
		}
		if out.Len() != 0 {
			t.Fatal("invalid operation emitted stdout")
		}
	}
}
func TestMacStatusJSONCanceledNoOutput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	err := macMain(ctx, []string{"--config", filepath.Join(t.TempDir(), "config.json"), "--status-json"}, os.Stdin, &out, &errOut)
	if err == nil || out.Len() != 0 {
		t.Fatal("status failure must leave stdout empty")
	}
}

func TestMacActionsHonorSavedNetworkAndOverride(t *testing.T) {
	oldConnect, oldRun := macConnect, macRun
	defer func() { macConnect, macRun = oldConnect, oldRun }()
	for _, action := range []string{"--connect", "--daemon"} {
		for _, override := range []string{"", "auto", "nyist-tec"} {
			t.Run(action+"/"+override, func(t *testing.T) {
				cfg := app.DefaultConfig()
				cfg.Network = "nyist-stu"
				cfg.Username, cfg.Password = "test-user", "test-password"
				path := filepath.Join(t.TempDir(), "config.json")
				if err := app.Save(path, cfg); err != nil {
					t.Fatal(err)
				}
				reached := errors.New("test operation reached")
				var got app.Config
				macConnect = func(_ context.Context, c app.Config) (app.Status, error) { got = c; return app.Status{}, reached }
				macRun = func(_ context.Context, c app.Config, _ func(app.Status), _ ...app.RunOptions) error {
					got = c
					return reached
				}
				args := []string{"--config", path, action}
				if override != "" {
					args = append(args, "--network", override)
				}
				var out bytes.Buffer
				err := macMain(context.Background(), args, os.Stdin, &out, &out)
				if !errors.Is(err, reached) {
					t.Fatalf("action not reached: %v", err)
				}
				want := cfg.Network
				if override != "" {
					want = override
				}
				if got.Network != want {
					t.Fatalf("network=%q, want %q", got.Network, want)
				}
				saved, err := app.Load(path)
				if err != nil || saved.Network != cfg.Network {
					t.Fatal("CLI override changed saved settings")
				}
			})
		}
	}
}

func TestMacDaemonJSONEventsExcludeCredentials(t *testing.T) {
	oldRun := macRun
	defer func() { macRun = oldRun }()
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := app.DefaultConfig()
	cfg.Username, cfg.Password = "private-account", "private-password"
	if err := app.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	macRun = func(_ context.Context, c app.Config, report func(app.Status), _ ...app.RunOptions) error {
		report(app.Status{Network: "nyist-tec", Online: false, Username: c.Username, IP: "192.0.2.99", Message: c.Password})
		report(app.Status{Network: "nyist-tec", Online: true, Username: c.Username})
		return context.Canceled
	}
	var out, stderr bytes.Buffer
	err := macMain(context.Background(), []string{"--config", path, "--daemon-json"}, os.Stdin, &out, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), cfg.Username) || strings.Contains(out.String(), cfg.Password) || strings.Contains(out.String(), "192.0.2.99") {
		t.Fatal("daemon events exposed private fields")
	}
	decoder := json.NewDecoder(&out)
	for _, want := range []bool{false, true} {
		var event map[string]interface{}
		if err := decoder.Decode(&event); err != nil {
			t.Fatal(err)
		}
		if len(event) != 2 || event["Online"] != want || event["Network"] != "nyist-tec" {
			t.Fatalf("wrong event: %v", event)
		}
	}
	out.Reset()
	if err := macMain(context.Background(), []string{"--daemon", "--daemon-json"}, os.Stdin, &out, &stderr); err == nil {
		t.Fatal("conflicting daemon modes accepted")
	}
}
