package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

type freed struct {
	At    time.Time `json:"at"`
	Bytes int64     `json:"bytes"`
}

func (s *Store) freedPath() string { return filepath.Join(s.dir, "freed.jsonl") }

func (s *Store) AddFreed(at time.Time, n int64) error {
	line, err := json.Marshal(freed{at, n})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(s.freedPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close())
}

// FreedSince adds up what naps freed. It skips lines it can't read.
func (s *Store) FreedSince(start time.Time) int64 {
	data, _ := os.ReadFile(s.freedPath())
	total := int64(0)
	for line := range bytes.Lines(data) {
		var f freed
		if json.Unmarshal(line, &f) == nil && !f.At.Before(start) {
			total += f.Bytes
		}
	}
	return total
}
