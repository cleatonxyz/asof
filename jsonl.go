package asof

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
)

// JSONLSink appends observations to a JSON Lines file, one record per line.
//
// The format is chosen for recovery rather than speed: a truncated write costs
// the last line, not the file, and the log stays greppable with ordinary tools
// when something needs auditing at 3am.
type JSONLSink struct {
	mu sync.Mutex
	f  *os.File
	w  *bufio.Writer
	// Sync flushes to disk after every append. Slower, but a crash cannot leave
	// the log claiming fewer observations than the run actually used.
	Sync bool
}

// OpenJSONL opens or creates a log file for appending.
func OpenJSONL(path string) (*JSONLSink, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("asof: open %s: %w", path, err)
	}
	return &JSONLSink{f: f, w: bufio.NewWriter(f)}, nil
}

// Append writes one record.
func (s *JSONLSink) Append(o Observation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return ErrClosed
	}
	b, err := json.Marshal(o)
	if err != nil {
		return fmt.Errorf("asof: marshal: %w", err)
	}
	if _, err := s.w.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("asof: write: %w", err)
	}
	if s.Sync {
		if err := s.w.Flush(); err != nil {
			return fmt.Errorf("asof: flush: %w", err)
		}
		return s.f.Sync()
	}
	return nil
}

// Close flushes and closes the file.
func (s *JSONLSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return nil
	}
	err := s.w.Flush()
	if cerr := s.f.Close(); err == nil {
		err = cerr
	}
	s.f = nil
	return err
}

// LoadJSONL reads a log written by JSONLSink back into a store.
//
// A trailing partial line — the signature of a crash mid-write — is reported
// rather than skipped. Silently dropping it would mean a replay quietly runs on
// fewer inputs than the original.
func LoadJSONL(r io.Reader) (*Store, error) {
	s := New()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	line := 0
	for sc.Scan() {
		line++
		raw := sc.Bytes()
		if len(raw) == 0 {
			continue
		}
		var o Observation
		if err := json.Unmarshal(raw, &o); err != nil {
			return nil, fmt.Errorf("asof: line %d: %w (truncated write?)", line, err)
		}
		if err := s.Append(o); err != nil {
			return nil, fmt.Errorf("asof: line %d: %w", line, err)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("asof: scan: %w", err)
	}
	return s, nil
}

// LoadJSONLFile is LoadJSONL against a path.
func LoadJSONLFile(path string) (*Store, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("asof: open %s: %w", path, err)
	}
	defer f.Close()
	return LoadJSONL(f)
}
