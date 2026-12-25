package state

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

func TestSaveLoadListDelete(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	if naps, err := s.List(); err != nil || len(naps) != 0 {
		t.Fatalf("empty store: %v %v", naps, err)
	}
	newer := Nap{ID: "b2", Command: []string{"claude"}, NappedAt: time.Unix(200, 0)}
	older := Nap{ID: "a1", Command: []string{"claude"}, NappedAt: time.Unix(100, 0)}
	for _, n := range []Nap{newer, older} {
		if err := s.Save(n); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(filepath.Join(dir, "naps", "a1.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, err = %v", info.Mode(), err)
	}
	os.WriteFile(filepath.Join(dir, "naps", "broken.json"), []byte("{"), 0o600)
	naps, err := s.List()
	if err == nil {
		t.Error("a broken record should be reported")
	}
	if len(naps) != 2 || naps[0].ID != "a1" {
		t.Fatalf("List = %+v", naps)
	}
	if err := s.Delete("a1"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("a1"); err != nil {
		t.Errorf("second delete: %v", err)
	}
	if _, err := s.Load("a1"); err == nil {
		t.Error("loaded a deleted record")
	}
}

func TestRefusesPathsAsIDs(t *testing.T) {
	if _, err := NewStore(t.TempDir()).Load("../../etc/passwd"); err == nil {
		t.Fatal("accepted a path")
	}
}

// rex.match.id takes 1 to 128 letters, digits and underscores.
func TestNewIDFitsTrustRule(t *testing.T) {
	if id := NewID(); !regexp.MustCompile(`^[A-Za-z0-9_]{1,128}$`).MatchString(id) {
		t.Fatalf("id = %q", id)
	}
}

func TestLock(t *testing.T) {
	s := NewStore(t.TempDir())
	unlock, err := s.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lock(); err == nil {
		t.Error("locked twice")
	}
	unlock()
	if unlock, err = s.Lock(); err != nil {
		t.Fatal(err)
	}
	unlock()
}
