package state

import (
	"os"
	"testing"
	"time"
)

func TestFreedSince(t *testing.T) {
	s := NewStore(t.TempDir())
	now := time.Now()
	if got := s.FreedSince(now); got != 0 {
		t.Errorf("%d before any nap", got)
	}
	for _, age := range []time.Duration{10 * 24 * time.Hour, time.Hour, 0} {
		if err := s.AddFreed(now.Add(-age), 100); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.OpenFile(s.freedPath(), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"at":`)
	f.Close()
	if got := s.FreedSince(now.AddDate(0, 0, -7)); got != 200 {
		t.Errorf("%d, want 200", got)
	}
}
