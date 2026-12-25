package state

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Opening is a tab that was opened for a conversation whose agent hasn't been
// seen running yet.
type Opening struct {
	BlockID string    `json:"block_id"`
	At      time.Time `json:"at"`
}

// openingAge is when a start counts as failed, whatever its tab runs.
const openingAge = 10 * time.Minute

func (s *Store) openingPath() string { return filepath.Join(s.dir, "opening.json") }

func (s *Store) openings() (map[string]Opening, error) {
	data, err := os.ReadFile(s.openingPath())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Opening{}, nil
	}
	if err != nil {
		return nil, err
	}
	all := map[string]Opening{}
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, errors.New(s.openingPath() + ": " + err.Error())
	}
	maps.DeleteFunc(all, func(_ string, o Opening) bool { return time.Since(o.At) > openingAge })
	return all, nil
}

func (s *Store) Opening(conversationID string) (Opening, bool, error) {
	all, err := s.openings()
	o, ok := all[strings.ToLower(conversationID)]
	return o, ok, err
}

func (s *Store) StartOpening(conversationID string, o Opening) error {
	return s.changeOpenings(func(all map[string]Opening) { all[strings.ToLower(conversationID)] = o })
}

// Opened forgets the start, because the agent runs now.
func (s *Store) Opened(conversationID string) error {
	if _, ok, err := s.Opening(conversationID); !ok {
		return err
	}
	return s.changeOpenings(func(all map[string]Opening) { delete(all, strings.ToLower(conversationID)) })
}

func (s *Store) changeOpenings(change func(map[string]Opening)) error {
	unlock, err := s.wait("opening.lock")
	if err != nil {
		return err
	}
	defer unlock()
	all, err := s.openings()
	if err != nil {
		return err
	}
	change(all)
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return writeFile(s.openingPath(), data)
}
