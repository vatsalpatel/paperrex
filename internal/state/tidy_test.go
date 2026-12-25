package state

import (
	"slices"
	"testing"
	"time"
)

func TestTidyPins(t *testing.T) {
	s := NewStore(t.TempDir())
	day := time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local)
	tidy := func(days int, servers map[string]string) {
		t.Helper()
		for range days {
			day = day.AddDate(0, 0, 1)
			for range 3 {
				if err := s.TidyPins(servers, day); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	want := func(when string, ids ...string) {
		t.Helper()
		if pins, err := s.Pins(); err != nil || !slices.Equal(pins, ids) {
			t.Errorf("%s: pins %v, %v, want %v", when, pins, err, ids)
		}
	}
	for _, id := range []string{"closed", "open", "elsewhere"} {
		if err := s.Pin(id, true); err != nil {
			t.Fatal(err)
		}
	}
	all := map[string]string{"closed": "work", "open": "work", "other": "local"}
	without := map[string]string{"open": "work", "other": "local"}
	tidy(1, all)
	tidy(100, map[string]string{"other": "local"})
	want("server down", "closed", "open", "elsewhere")
	tidy(30, without)
	want("gone for 30 days", "closed", "open", "elsewhere")
	tidy(1, all)
	tidy(30, without)
	want("came back in between", "closed", "open", "elsewhere")
	tidy(1, without)
	want("gone for longer", "open", "elsewhere")
}
