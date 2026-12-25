package config

import (
	"bytes"
	"errors"
	"os"
	"time"
)

// settled is how long a file must be left alone, so that a half written one
// isn't read.
const settled = 2 * time.Second

// Watcher notices edits to the config file.
type Watcher struct {
	path    string
	applied time.Time
	size    int64
}

// Watch treats the file as it is now as already loaded.
func Watch(path string) *Watcher {
	w := &Watcher{path: path}
	if info, err := os.Stat(path); err == nil {
		w.applied, w.size = info.ModTime(), info.Size()
	}
	return w
}

// Next returns the config when the file changed since the last call. With an
// error the old settings should stay, because defaults could nap a tab that
// the user keeps awake.
func (w *Watcher) Next(now time.Time) (Config, bool, error) {
	info, err := os.Stat(w.path)
	if errors.Is(err, os.ErrNotExist) {
		if w.applied.IsZero() {
			return Config{}, false, nil
		}
		return Config{}, false, errors.New(w.path + " is gone, keeping the settings it had")
	}
	if err != nil {
		return Config{}, false, err
	}
	at, size := info.ModTime(), info.Size()
	if at.Equal(w.applied) && size == w.size {
		return Config{}, false, nil
	}
	if age := now.Sub(at); age >= 0 && age < settled {
		return Config{}, false, nil
	}
	data, err := os.ReadFile(w.path)
	if err != nil {
		return Config{}, false, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return Config{}, false, errors.New(w.path + " is empty, keeping the settings it had")
	}
	c, err := Parse(data)
	if err != nil {
		return Config{}, false, errors.New("keeping the old settings, " + w.path + ": " + err.Error())
	}
	w.applied, w.size = at, size
	return c, true, nil
}
