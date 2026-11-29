// Package logging provides a small rotating text logger and a JSONL connection
// logger. No third-party dependencies are used.
package logging

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Level is a log severity.
type Level int

const (
	Debug Level = iota
	Info
	Warn
	Error
)

// ParseLevel converts a config string into a Level.
func ParseLevel(s string) Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return Debug
	case "warn", "warning":
		return Warn
	case "error":
		return Error
	default:
		return Info
	}
}

func (l Level) String() string {
	switch l {
	case Debug:
		return "DEBUG"
	case Warn:
		return "WARN"
	case Error:
		return "ERROR"
	default:
		return "INFO"
	}
}

// Logger is a size-rotating text logger safe for concurrent use.
type Logger struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	maxSize int64
	files   int
	level   Level
}

// Open creates/opens a log file. maxMB <= 0 disables rotation.
func Open(path, level string, maxMB, files int) (*Logger, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if files < 1 {
		files = 1
	}
	return &Logger{
		path:    path,
		file:    file,
		maxSize: int64(maxMB) * 1024 * 1024,
		files:   files,
		level:   ParseLevel(level),
	}, nil
}

// Close closes the underlying file.
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

// SetLevel updates the threshold.
func (l *Logger) SetLevel(level string) {
	l.mu.Lock()
	l.level = ParseLevel(level)
	l.mu.Unlock()
}

// Debugf logs at debug level.
func (l *Logger) Debugf(format string, args ...any) { l.logf(Debug, format, args...) }

// Infof logs at info level.
func (l *Logger) Infof(format string, args ...any) { l.logf(Info, format, args...) }

// Warnf logs at warn level.
func (l *Logger) Warnf(format string, args ...any) { l.logf(Warn, format, args...) }

// Errorf logs at error level.
func (l *Logger) Errorf(format string, args ...any) { l.logf(Error, format, args...) }

func (l *Logger) logf(level Level, format string, args ...any) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil || level < l.level {
		return
	}
	line := fmt.Sprintf("%s [%s] %s\n",
		time.Now().Format(time.RFC3339Nano), level.String(), fmt.Sprintf(format, args...))
	l.rotateLocked(int64(len(line)))
	_, _ = l.file.WriteString(line)
}

func (l *Logger) rotateLocked(next int64) {
	if l.maxSize <= 0 || l.file == nil {
		return
	}
	info, err := l.file.Stat()
	if err != nil {
		return
	}
	if info.Size()+next <= l.maxSize {
		return
	}
	_ = l.file.Close()
	_ = os.Remove(fmt.Sprintf("%s.%d", l.path, l.files))
	for i := l.files - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", l.path, i), fmt.Sprintf("%s.%d", l.path, i+1))
	}
	_ = os.Rename(l.path, l.path+".1")
	l.file, _ = os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

// JSONL is a rotating newline-delimited JSON logger.
type JSONL struct {
	mu      sync.Mutex
	path    string
	file    *os.File
	maxSize int64
	files   int
}

// OpenJSONL creates/opens a JSONL log.
func OpenJSONL(path string, maxMB, files int) (*JSONL, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if files < 1 {
		files = 1
	}
	return &JSONL{
		path:    path,
		file:    file,
		maxSize: int64(maxMB) * 1024 * 1024,
		files:   files,
	}, nil
}

// Write appends one JSON object.
func (j *JSONL) Write(value any) {
	if j == nil {
		return
	}
	data, err := json.Marshal(value)
	if err != nil {
		return
	}
	data = append(data, '\n')
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file == nil {
		return
	}
	j.rotateLocked(int64(len(data)))
	_, _ = j.file.Write(data)
}

// Close closes the JSONL file.
func (j *JSONL) Close() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file == nil {
		return nil
	}
	err := j.file.Close()
	j.file = nil
	return err
}

func (j *JSONL) rotateLocked(next int64) {
	if j.maxSize <= 0 || j.file == nil {
		return
	}
	info, err := j.file.Stat()
	if err != nil {
		return
	}
	if info.Size()+next <= j.maxSize {
		return
	}
	_ = j.file.Close()
	_ = os.Remove(fmt.Sprintf("%s.%d", j.path, j.files))
	for i := j.files - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", j.path, i), fmt.Sprintf("%s.%d", j.path, i+1))
	}
	_ = os.Rename(j.path, j.path+".1")
	j.file, _ = os.OpenFile(j.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}
