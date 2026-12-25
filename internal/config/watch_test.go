package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	now := time.Now()
	write := func(text string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write("nap: {mark: icon}", now.Add(-time.Hour))
	w := Watch(path)
	expect := func(step string, changed, failed bool) Config {
		t.Helper()
		c, got, err := w.Next(now)
		if got != changed || (err != nil) != failed {
			t.Errorf("%s: changed %v, error %v", step, got, err)
		}
		return c
	}
	expect("untouched", false, false)
	write("nap: {mark: both}", now.Add(-time.Second))
	expect("still being written", false, false)
	write("nap: {mark: both}", now.Add(-time.Minute))
	if c := expect("edited", true, false); c.Nap.Mark != "both" {
		t.Errorf("mark = %q", c.Nap.Mark)
	}
	expect("applied once", false, false)
	write("", now.Add(-50*time.Second))
	expect("empty", false, true)
	write("nap: {mark: blue}", now.Add(-40*time.Second))
	expect("broken", false, true)
	expect("still broken", false, true)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	expect("gone", false, true)
	write("nap: {mark: name}", now.Add(-30*time.Second))
	expect("back", true, false)

	w = Watch(filepath.Join(t.TempDir(), "none.yaml"))
	expect("never had one", false, false)
}
