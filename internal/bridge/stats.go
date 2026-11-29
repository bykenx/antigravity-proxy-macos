package bridge

import (
	"sync"
	"time"
)

// ConnRecord is one proxied/direct connection, written as JSONL and kept in a
// small in-memory ring for doctor --coverage.
type ConnRecord struct {
	Time       time.Time `json:"ts"`
	Src        string    `json:"src,omitempty"`
	Target     string    `json:"target"`
	Route      string    `json:"route"`
	Upstream   string    `json:"upstream,omitempty"`
	BytesIn    int64     `json:"bytes_in"`
	BytesOut   int64     `json:"bytes_out"`
	DurationMS int64     `json:"duration_ms"`
	Error      string    `json:"error,omitempty"`
}

// StatsSnapshot is a JSON-friendly view of current counters.
type StatsSnapshot struct {
	Total    int64        `json:"total"`
	Proxied  int64        `json:"proxied"`
	Direct   int64        `json:"direct"`
	Blocked  int64        `json:"blocked"`
	Errors   int64        `json:"errors"`
	Active   int64        `json:"active"`
	BytesIn  int64        `json:"bytes_in"`
	BytesOut int64        `json:"bytes_out"`
	Recent   []ConnRecord `json:"recent,omitempty"`
}

// Stats tracks connection counters and a bounded recent-target ring.
type Stats struct {
	mu       sync.Mutex
	total    int64
	proxied  int64
	direct   int64
	blocked  int64
	errors   int64
	active   int64
	bytesIn  int64
	bytesOut int64
	recent   []ConnRecord
	max      int
}

// NewStats creates a Stats with a 200-entry recent ring.
func NewStats() *Stats {
	return &Stats{max: 200}
}

// Begin increments counters when a target connection starts.
func (s *Stats) Begin(route string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.total++
	s.active++
	switch route {
	case "proxy":
		s.proxied++
	case "direct":
		s.direct++
	case "block":
		s.blocked++
	}
}

// End records the completed connection.
func (s *Stats) End(rec ConnRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active--
	if s.active < 0 {
		s.active = 0
	}
	if rec.Error != "" {
		s.errors++
	}
	s.bytesIn += rec.BytesIn
	s.bytesOut += rec.BytesOut
	s.recent = append(s.recent, rec)
	if len(s.recent) > s.max {
		s.recent = s.recent[len(s.recent)-s.max:]
	}
}

// Snapshot returns a copy of the counters and recent records.
func (s *Stats) Snapshot() StatsSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StatsSnapshot{
		Total:    s.total,
		Proxied:  s.proxied,
		Direct:   s.direct,
		Blocked:  s.blocked,
		Errors:   s.errors,
		Active:   s.active,
		BytesIn:  s.bytesIn,
		BytesOut: s.bytesOut,
		Recent:   append([]ConnRecord(nil), s.recent...),
	}
}
