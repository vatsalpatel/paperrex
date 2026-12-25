package state

import (
	"os"
	"testing"
)

func TestHistoryRecordsChangesOnly(t *testing.T) {
	s := NewStore(t.TempDir())
	a := Seen{ConversationID: "a", Server: "local", Session: "hq", Tab: "infra", BlockID: "1"}
	renamed := a
	renamed.Tab = "deploys"
	for _, batch := range [][]Seen{{a}, {a}, {renamed}, {renamed}, {a}} {
		if err := s.Remember(batch); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.History()
	if err != nil || len(got) != 3 || got[0].Tab != "infra" || got[1].Tab != "deploys" {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestHistorySurvivesCutOffLine(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := s.Remember([]Seen{{ConversationID: "a", Tab: "one"}}); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(s.historyPath(), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"conversation_id":"b","ta`)
	f.Close()
	if err := s.Remember([]Seen{{ConversationID: "c", Tab: "three"}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.History()
	if err != nil || len(got) != 2 || got[1].ConversationID != "c" {
		t.Fatalf("got %+v %v", got, err)
	}
}
