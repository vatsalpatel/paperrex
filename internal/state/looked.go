package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

func (s *Store) lookedPath() string { return filepath.Join(s.dir, "looked.json") }

// Looked returns when each pane was last seen as the focused one of its session.
// Losing the file only makes tabs nap a little sooner, so a broken one is empty.
func (s *Store) Looked() map[string]time.Time {
	looked := map[string]time.Time{}
	data, err := os.ReadFile(s.lookedPath())
	if err != nil || json.Unmarshal(data, &looked) != nil {
		return map[string]time.Time{}
	}
	return looked
}

func (s *Store) SaveLooked(looked map[string]time.Time) error {
	data, err := json.Marshal(looked)
	if err != nil {
		return err
	}
	return errors.Join(os.MkdirAll(s.dir, 0o700), writeFile(s.lookedPath(), data))
}
