package state

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

func (s *Store) pinsPath() string { return filepath.Join(s.dir, "keep_awake.json") }

// Pins returns the block IDs that were set to stay awake by hand. They follow a
// pane, so renaming its tab doesn't lose them.
func (s *Store) Pins() ([]string, error) {
	data, err := os.ReadFile(s.pinsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pins []string
	if err := json.Unmarshal(data, &pins); err != nil {
		return nil, errors.New(s.pinsPath() + ": " + err.Error())
	}
	return pins, nil
}

func (s *Store) Pin(blockID string, on bool) error {
	unlock, err := s.wait("keep_awake.lock")
	if err != nil {
		return err
	}
	defer unlock()
	pins, err := s.Pins()
	if err != nil {
		return err
	}
	pins = slices.DeleteFunc(pins, func(p string) bool { return p == blockID })
	if on {
		pins = append(pins, blockID)
	}
	data, err := json.Marshal(pins)
	if err != nil {
		return err
	}
	return writeFile(s.pinsPath(), data)
}

// NapLock keeps the daemon and the dashboard from quitting agents at the same
// time. It waits for its turn.
func (s *Store) NapLock() (func(), error) { return s.wait("nap.lock") }

// DaemonRunning says whether some process holds the daemon's lock.
func (s *Store) DaemonRunning() bool {
	f, err := os.Open(filepath.Join(s.dir, "daemon.lock"))
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

func (s *Store) wait(name string) (func(), error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.dir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// pinAge counts the days a pinned pane was missing while its server answered.
type pinAge struct {
	Server string `json:"server"`
	Missed int    `json:"missed,omitempty"`
	Day    string `json:"day,omitempty"`
}

const forgetPinAfter = 30

func (s *Store) pinAgesPath() string { return filepath.Join(s.dir, "keep_awake_ages.json") }

// TidyPins forgets pins of panes that are gone for good. servers maps every
// pane in sight to its server. A server without panes counts as down, and a pin
// that was never in sight stays.
func (s *Store) TidyPins(servers map[string]string, now time.Time) error {
	unlock, err := s.wait("keep_awake.lock")
	if err != nil {
		return err
	}
	defer unlock()
	pins, err := s.Pins()
	if err != nil {
		return err
	}
	before := map[string]pinAge{}
	if data, err := os.ReadFile(s.pinAgesPath()); err == nil {
		// Counting starts over if this can't be read.
		json.Unmarshal(data, &before)
	}
	up := map[string]bool{}
	for _, server := range servers {
		up[server] = true
	}
	today := now.Format(time.DateOnly)
	ages := map[string]pinAge{}
	var kept []string
	for _, id := range pins {
		age, known := before[id]
		if server, here := servers[id]; here {
			age, known = pinAge{Server: server}, true
		} else if known && up[age.Server] && age.Day != today {
			age.Missed++
			age.Day = today
		}
		if age.Missed > forgetPinAfter {
			continue
		}
		kept = append(kept, id)
		if known {
			ages[id] = age
		}
	}
	if !maps.Equal(ages, before) {
		data, err := json.Marshal(ages)
		if err == nil {
			err = writeFile(s.pinAgesPath(), data)
		}
		if err != nil {
			return err
		}
	}
	if len(kept) == len(pins) {
		return nil
	}
	data, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	return writeFile(s.pinsPath(), data)
}
