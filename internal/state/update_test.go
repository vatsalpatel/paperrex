package state

import (
	"sync"
	"testing"
)

func TestUpdatesDontOverwriteEachOther(t *testing.T) {
	s := NewStore(t.TempDir())
	nap := Nap{ID: "demo", Command: []string{"claude"}, Unread: true}
	if err := s.Save(nap); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { s.Update("demo", func(n *Nap) { n.UntilMorning = true }) })
	wg.Go(func() { s.Update("demo", func(n *Nap) { n.Unread = false }) })
	wg.Wait()
	if n, err := s.Load("demo"); err != nil || !n.UntilMorning || n.Unread {
		t.Errorf("%+v, %v", n, err)
	}
	if err := s.Delete("demo"); err != nil {
		t.Fatal(err)
	}
	if err := s.Update("demo", func(*Nap) {}); err == nil {
		t.Error("an update brought a deleted record back")
	}
}
