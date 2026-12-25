package state

import (
	"slices"
	"testing"
)

func TestPins(t *testing.T) {
	s := NewStore(t.TempDir())
	for _, step := range []struct {
		block string
		on    bool
		want  []string
	}{{"a", true, []string{"a"}}, {"b", true, []string{"a", "b"}}, {"b", true, []string{"a", "b"}}, {"a", false, []string{"b"}}} {
		if err := s.Pin(step.block, step.on); err != nil {
			t.Fatal(err)
		}
		if got, err := s.Pins(); err != nil || !slices.Equal(got, step.want) {
			t.Fatalf("got %v %v, want %v", got, err, step.want)
		}
	}
}

func TestDaemonRunning(t *testing.T) {
	s := NewStore(t.TempDir())
	if s.DaemonRunning() {
		t.Error("running before it started")
	}
	unlock, err := s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if !s.DaemonRunning() {
		t.Error("not seen while running")
	}
	unlock()
	if s.DaemonRunning() {
		t.Error("still seen after it stopped")
	}
}
