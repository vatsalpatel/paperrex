// Package state keeps one file per sleeping tab.
package state

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// validID follows Rex's trust rule for a record ID. A regexp would cost every
// sleeping tab 100 KB.
func validID(id string) bool {
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return id != "" && len(id) <= 128
}

type Nap struct {
	ID             string    `json:"id"`
	Agent          string    `json:"agent"`
	ConversationID string    `json:"conversation_id"`
	Command        []string  `json:"command"`
	Env            []string  `json:"env,omitempty"`
	CWD            string    `json:"cwd"`
	Server         string    `json:"server"`
	SessionID      string    `json:"session_id"`
	Session        string    `json:"session"`
	Tab            string    `json:"tab"`
	BlockID        string    `json:"block_id"`
	LastReply      string    `json:"last_reply,omitempty"`
	IdleSince      time.Time `json:"idle_since"`
	NappedAt       time.Time `json:"napped_at"`
	FreedBytes     int64     `json:"freed_bytes"`
	// Unread means nobody has looked at the last reply yet.
	Unread bool `json:"unread,omitempty"`
	// UntilMorning marks a nap that the schedule started and will end.
	UntilMorning bool `json:"until_morning,omitempty"`
}

func NewID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

type Store struct {
	dir string
}

func DefaultDir(home string) string {
	if v := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(v) {
		return filepath.Join(v, "paperrex")
	}
	return filepath.Join(home, ".local", "state", "paperrex")
}

func NewStore(dir string) *Store { return &Store{dir: dir} }

func (s *Store) naps() string { return filepath.Join(s.dir, "naps") }

func (s *Store) path(id string) (string, error) {
	if !validID(id) {
		return "", errors.New("not a nap record ID: " + id)
	}
	return filepath.Join(s.naps(), id+".json"), nil
}

func (s *Store) Save(n Nap) error {
	path, err := s.path(n.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.naps(), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(path, data)
}

// writeFile swaps the whole file in at once, so a reader never sees half of it.
func writeFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (s *Store) Load(id string) (Nap, error) {
	path, err := s.path(id)
	if err != nil {
		return Nap{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Nap{}, errors.New("no nap record " + id)
	}
	if err != nil {
		return Nap{}, err
	}
	var n Nap
	if err := json.Unmarshal(data, &n); err != nil {
		return Nap{}, errors.New("nap record " + id + ": " + err.Error())
	}
	if len(n.Command) == 0 {
		return Nap{}, errors.New("nap record " + id + " has no command to run")
	}
	return n, nil
}

// Update changes a record that others may be changing too. It fails if the
// record is gone, so that it can't bring one back.
func (s *Store) Update(id string, change func(*Nap)) error {
	unlock, err := s.wait("records.lock")
	if err != nil {
		return err
	}
	defer unlock()
	n, err := s.Load(id)
	if err != nil {
		return err
	}
	change(&n)
	return s.Save(n)
}

func (s *Store) Delete(id string) error {
	unlock, err := s.wait("records.lock")
	if err != nil {
		return err
	}
	defer unlock()
	path, err := s.path(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// List returns the records it can read, oldest first, and an error that covers
// the rest.
func (s *Store) List() ([]Nap, error) {
	entries, err := os.ReadDir(s.naps())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var naps []Nap
	var errs []error
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		n, err := s.Load(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		naps = append(naps, n)
	}
	slices.SortFunc(naps, func(a, b Nap) int { return a.NappedAt.Compare(b.NappedAt) })
	return naps, errors.Join(errs...)
}

// Lock makes sure only one daemon naps tabs. The lock ends with the process.
func (s *Store) Lock() (func(), error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another prx daemon is already running")
	}
	return func() { f.Close() }, nil
}
