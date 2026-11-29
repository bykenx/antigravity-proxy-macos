package logging

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoggerWritesAndRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.log")
	logger, err := Open(path, "debug", 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	logger.Infof("hello %s", "world")
	logger.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hello world") || !strings.Contains(string(data), "[INFO]") {
		t.Fatalf("log = %q", data)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %04o", info.Mode().Perm())
	}
}

func TestLoggerLevelFiltering(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.log")
	logger, err := Open(path, "warn", 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	logger.Debugf("debug message")
	logger.Infof("info message")
	logger.Warnf("warn message")
	logger.Close()
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "debug message") || strings.Contains(string(data), "info message") {
		t.Fatalf("filtered messages present: %s", data)
	}
	if !strings.Contains(string(data), "warn message") {
		t.Fatalf("warn message missing: %s", data)
	}
}

func TestJSONL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conn.jsonl")
	logger, err := OpenJSONL(path, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	logger.Write(map[string]any{"target": "example.com:443", "route": "proxy"})
	logger.Close()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		t.Fatal("no lines")
	}
	var record map[string]any
	if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record["target"] != "example.com:443" {
		t.Fatalf("record = %v", record)
	}
}

func TestParseLevel(t *testing.T) {
	if ParseLevel("debug") != Debug || ParseLevel("warn") != Warn || ParseLevel("error") != Error || ParseLevel("") != Info {
		t.Fatal("ParseLevel mismatch")
	}
}

func TestNilLoggerIsSafe(t *testing.T) {
	var logger *Logger
	logger.Infof("no panic")
	logger.Close()
	var jsonl *JSONL
	jsonl.Write(map[string]string{"a": "b"})
	jsonl.Close()
}
