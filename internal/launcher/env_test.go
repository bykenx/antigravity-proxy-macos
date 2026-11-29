package launcher

import (
	"strings"
	"testing"

	"github.com/bykenx/antigravity-proxy-macos/internal/config"
)

func TestBuildEnvWithBridge(t *testing.T) {
	cfg := config.Default()
	env, err := BuildEnv(cfg, 17890)
	if err != nil {
		t.Fatal(err)
	}
	want := "http://127.0.0.1:17890"
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		if env[key] != want {
			t.Errorf("%s = %q, want %q", key, env[key], want)
		}
	}
	for _, key := range []string{"NO_PROXY", "no_proxy"} {
		if !strings.Contains(env[key], "localhost") || !strings.Contains(env[key], "10.0.0.0/8") {
			t.Errorf("%s = %q", key, env[key])
		}
	}
	if strings.Contains(env["HTTPS_PROXY"], "@") {
		t.Fatalf("credentials leaked into env: %q", env["HTTPS_PROXY"])
	}
}

func TestBuildEnvDirectModes(t *testing.T) {
	cfg := config.Default()
	cfg.Bridge.Enabled = false
	cfg.Proxy.Type = "socks5"
	env, err := BuildEnv(cfg, 0)
	if err != nil {
		t.Fatal(err)
	}
	if env["HTTPS_PROXY"] != "socks5://127.0.0.1:7890" {
		t.Fatalf("HTTPS_PROXY = %q", env["HTTPS_PROXY"])
	}

	cfg.Proxy.Type = "http"
	env, err = BuildEnv(cfg, 0)
	if err != nil {
		t.Fatal(err)
	}
	if env["HTTPS_PROXY"] != "http://127.0.0.1:7890" {
		t.Fatalf("HTTPS_PROXY = %q", env["HTTPS_PROXY"])
	}
}

func TestBuildEnvRequiresBridgeForAutoAndAuth(t *testing.T) {
	cfg := config.Default()
	cfg.Bridge.Enabled = false
	cfg.Proxy.Type = "auto"
	if _, err := BuildEnv(cfg, 0); err == nil {
		t.Fatal("expected auto without bridge to fail")
	}

	cfg.Proxy.Type = "socks5"
	cfg.Proxy.Username = "user"
	cfg.Proxy.Password = "pass"
	if _, err := BuildEnv(cfg, 0); err == nil {
		t.Fatal("expected credentials without bridge to fail")
	}
}

func TestBuildChromiumArgs(t *testing.T) {
	cfg := config.Default()
	args, err := BuildChromiumArgs(cfg, "http://127.0.0.1:17890")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--proxy-server=http://127.0.0.1:17890",
		"--proxy-bypass-list=",
		"--disable-quic",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("args %q missing %q", joined, want)
		}
	}
	if strings.Contains(joined, "force-webrtc") {
		t.Errorf("WebRTC policy should be off by default: %q", joined)
	}
}

func TestBuildOpenArgs(t *testing.T) {
	env := map[string]string{"B": "2", "A": "1"}
	args := BuildOpenArgs("/Applications/Antigravity.app", env, []string{"--proxy-server=x"})
	joined := strings.Join(args, " ")
	if !strings.HasPrefix(joined, "-a /Applications/Antigravity.app --env A=1 --env B=2") {
		t.Fatalf("unexpected prefix: %s", joined)
	}
	if !strings.HasSuffix(joined, "--args --proxy-server=x") {
		t.Fatalf("unexpected suffix: %s", joined)
	}
	if got := BuildOpenArgs("/App.app", nil, nil); strings.Join(got, " ") != "-a /App.app" {
		t.Fatalf("got %v", got)
	}
}

func TestShellQuote(t *testing.T) {
	if got := ShellQuote("simple"); got != "simple" {
		t.Fatalf("got %q", got)
	}
	if got := ShellQuote("a b"); got != "'a b'" {
		t.Fatalf("got %q", got)
	}
	if got := ShellQuote("it's"); got != `'it'\''s'` {
		t.Fatalf("got %q", got)
	}
}

func TestMergeEnv(t *testing.T) {
	base := []string{"PATH=/bin", "HTTPS_PROXY=old", "HOME=/tmp"}
	merged := mergeEnv(base, map[string]string{"HTTPS_PROXY": "new", "NO_PROXY": "localhost"})
	joined := strings.Join(merged, "\n")
	if strings.Contains(joined, "HTTPS_PROXY=old") {
		t.Fatalf("old value retained: %s", joined)
	}
	if !strings.Contains(joined, "HTTPS_PROXY=new") || !strings.Contains(joined, "NO_PROXY=localhost") {
		t.Fatalf("merged = %s", joined)
	}
}
