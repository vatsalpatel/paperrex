package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// Seen is one conversation in one tab. history.jsonl gets a new line only when
// a conversation shows up somewhere new or its tab gets another name.
type Seen struct {
	At             time.Time `json:"at"`
	Agent          string    `json:"agent"`
	ConversationID string    `json:"conversation_id"`
	Server         string    `json:"server"`
	Session        string    `json:"session"`
	Tab            string    `json:"tab"`
	BlockID        string    `json:"block_id"`
	CWD            string    `json:"cwd"`
}

func (s Seen) samePlace(o Seen) bool {
	return s.Server == o.Server && s.Session == o.Session && s.Tab == o.Tab && s.BlockID == o.BlockID
}

func (s *Store) historyPath() string { return filepath.Join(s.dir, "history.jsonl") }

// History returns every entry, oldest first. Lines it can't read are skipped,
// because a crash can cut the last one off.
func (s *Store) History() ([]Seen, error) {
	data, err := os.ReadFile(s.historyPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var seen []Seen
	for line := range bytes.Lines(data) {
		var e Seen
		if json.Unmarshal(line, &e) == nil && e.ConversationID != "" {
			seen = append(seen, e)
		}
	}
	return seen, nil
}

func (s *Store) Remember(now []Seen) error {
	old, err := s.History()
	if err != nil {
		return err
	}
	last := map[string]Seen{}
	for _, e := range old {
		last[e.ConversationID] = e
	}
	var fresh bytes.Buffer
	for _, e := range now {
		if prev, ok := last[e.ConversationID]; ok && prev.samePlace(e) {
			continue
		}
		last[e.ConversationID] = e
		line, err := json.Marshal(e)
		if err != nil {
			return err
		}
		fresh.Write(append(line, '\n'))
	}
	if fresh.Len() == 0 {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(s.historyPath(), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	// Start on a new line in case the last write was cut off.
	if info, err := f.Stat(); err == nil && info.Size() > 0 {
		end := make([]byte, 1)
		if _, err := f.ReadAt(end, info.Size()-1); err == nil && end[0] != '\n' {
			fresh = *bytes.NewBuffer(append([]byte("\n"), fresh.Bytes()...))
		}
	}
	_, err = f.Write(fresh.Bytes())
	return errors.Join(err, f.Close())
}
