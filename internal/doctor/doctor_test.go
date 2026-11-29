package doctor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bykenx/antigravity-proxy-macos/internal/bridge"
	"github.com/bykenx/antigravity-proxy-macos/internal/config"
	"github.com/bykenx/antigravity-proxy-macos/internal/paths"
)

func TestIsGoogleTarget(t *testing.T) {
	for _, target := range []string{
		"cloudcode-pa.googleapis.com:443",
		"generativelanguage.googleapis.com:443",
		"accounts.google.com:443",
		"www.gstatic.com:443",
	} {
		if !isGoogleTarget(target) {
			t.Errorf("%s should be a Google target", target)
		}
	}
	for _, target := range []string{"www.example.com:443", "127.0.0.1:59781", "notgoogle.com:443"} {
		if isGoogleTarget(target) {
			t.Errorf("%s should not be a Google target", target)
		}
	}
	if !isLanguageServerTarget("cloudcode-pa.googleapis.com:443") {
		t.Fatal("cloudcode target should be a language-server target")
	}
	if isLanguageServerTarget("accounts.google.com:443") {
		t.Fatal("accounts.google.com is not a language-server-specific target")
	}
}

func TestLimitSorted(t *testing.T) {
	got := limitSorted([]string{"c", "a", "b"}, 2)
	if strings.Join(got, ",") != "a,b" {
		t.Fatalf("got %v", got)
	}
	if limitSorted(nil, 2) != nil {
		t.Fatal("nil input should stay nil")
	}
}

func TestTailLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	content := "one\ntwo\nthree\nfour\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	lines, err := tailLines(path, 11) // starts in the middle of "three"
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(lines, "|")
	if strings.Contains(joined, "one") || strings.Contains(joined, "two") {
		t.Fatalf("tail kept old lines: %q", joined)
	}
	if !strings.Contains(joined, "three") || !strings.Contains(joined, "four") {
		t.Fatalf("tail lost lines: %q", joined)
	}
}

func TestInspectConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Save(path, config.Default()); err != nil {
		t.Fatal(err)
	}
	cfg, report := inspectConfig(path)
	if cfg == nil || !report.Valid || report.Permissions != "0600" {
		t.Fatalf("cfg=%v report=%+v", cfg != nil, report)
	}

	if _, report := inspectConfig(filepath.Join(t.TempDir(), "missing.json")); report.Valid {
		t.Fatal("missing config reported valid")
	}

	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, report := inspectConfig(bad); report.Valid {
		t.Fatal("bad config reported valid")
	}
}

func TestInspectCoverageCovered(t *testing.T) {
	p := paths.FromHome(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	lsLog := p.LanguageServerLogPath()
	if err := os.MkdirAll(filepath.Dir(lsLog), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lsLog, []byte("... Proxy URL detected : http://127.0.0.1:17890\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	records := []bridge.ConnRecord{
		{Target: "cloudcode-pa.googleapis.com:443", Route: "proxy"},
		{Target: "www.example.com:443", Route: "proxy"},
		{Target: "127.0.0.1:59781", Route: "direct"},
	}
	writeConnLog(t, p.ConnLogPath, records)
	daemonReport := DaemonReport{Stats: bridge.StatsSnapshot{Total: 3, Proxied: 2, Direct: 1}}
	report := inspectCoverage(p, daemonReport, true)
	if !report.ProxyEnvDetected {
		t.Fatal("proxy env line not detected")
	}
	if report.Verdict != "covered" {
		t.Fatalf("verdict = %s", report.Verdict)
	}
	if len(report.LSApiTargets) != 1 || !strings.Contains(report.LSApiTargets[0], "googleapis.com") {
		t.Fatalf("ls targets = %v", report.LSApiTargets)
	}
	if !contains(report.Gaps, "udp_webrtc_not_measured") {
		t.Fatalf("gaps = %v", report.Gaps)
	}
}

func TestInspectCoveragePartial(t *testing.T) {
	p := paths.FromHome(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	writeConnLog(t, p.ConnLogPath, []bridge.ConnRecord{{Target: "www.example.com:443", Route: "proxy"}})
	report := inspectCoverage(p, DaemonReport{Stats: bridge.StatsSnapshot{Total: 1, Proxied: 1}}, true)
	if report.Verdict != "partial" {
		t.Fatalf("verdict = %s", report.Verdict)
	}
	if !contains(report.Gaps, "language_server_env_not_observed") {
		t.Fatalf("gaps = %v", report.Gaps)
	}
}

func TestInspectCoverageNotCovered(t *testing.T) {
	p := paths.FromHome(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	report := inspectCoverage(p, DaemonReport{}, true)
	if report.Verdict != "not_covered" {
		t.Fatalf("verdict = %s", report.Verdict)
	}
}

func TestExitCode(t *testing.T) {
	if (Report{}).ExitCode() != 0 {
		t.Fatal("empty report should be 0")
	}
	if (Report{Warnings: []string{"w"}}).ExitCode() != 1 {
		t.Fatal("warning report should be 1")
	}
	if (Report{Errors: []string{"e"}}).ExitCode() != 2 {
		t.Fatal("error report should be 2")
	}
}

func TestJSONRoundTrip(t *testing.T) {
	report := Report{MacOS: "14.0", Arch: "arm64", Warnings: []string{"w"}}
	text := report.JSON()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, text)
	}
	if decoded["macos"] != "14.0" {
		t.Fatalf("decoded = %v", decoded)
	}
}

func writeConnLog(t *testing.T, path string, records []bridge.ConnRecord) {
	t.Helper()
	var b strings.Builder
	for _, record := range records {
		data, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
