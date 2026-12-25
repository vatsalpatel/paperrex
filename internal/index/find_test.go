package index

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vatsalpatel/paperrex/internal/agent"
)

// fake answers from memory. Only the methods a search needs are there.
type fake struct {
	agent.Adapter
	texts  map[string]string
	answer string
	prompt *string
}

func (f fake) Mentions(_ context.Context, c agent.Conversation, terms []string) []bool {
	found := make([]bool, len(terms))
	for i, t := range terms {
		found[i] = strings.Contains(f.texts[c.ID], t)
	}
	return found
}

func (f fake) Ask(_ context.Context, prompt, schema string) ([]byte, error) {
	if !json.Valid([]byte(schema)) {
		panic("bad schema")
	}
	*f.prompt = prompt
	return []byte(f.answer), nil
}

func TestWords(t *testing.T) {
	if got := Words("the website deploy, last message mentions Sam, sam?"); !slices.Equal(got, []string{"website", "deploy", "sam"}) {
		t.Errorf("got %q", got)
	}
	if got := Words("what did we do"); len(got) != 4 {
		t.Errorf("only filler words: %q", got)
	}
}

func TestRank(t *testing.T) {
	f := fake{texts: map[string]string{"text": "sam asked for the website", "noise": "website website"}}
	entries := []Entry{
		{Agent: f, Conversation: agent.Conversation{ID: "noise"}},
		{Agent: f, Conversation: agent.Conversation{ID: "nothing"}},
		{Agent: f, Conversation: agent.Conversation{ID: "named", Name: "Website"}},
		{Agent: f, Conversation: agent.Conversation{ID: "tab"}},
		{Agent: f, Conversation: agent.Conversation{ID: "text"}},
	}
	places := map[string]Place{"tab": {Labels: []string{"old website"}}}
	matches := Rank(t.Context(), entries, places, "website that sam mentioned")
	var got []string
	for _, m := range matches {
		got = append(got, m.ID)
	}
	if strings.Join(got, " ") != "text named tab noise" || !Clear(matches) {
		t.Errorf("got %q, clear %v", got, Clear(matches))
	}
	if Clear(matches[1:]) {
		t.Error("three partial matches are clear")
	}
	if len(Rank(t.Context(), entries, places, "zebra")) != 0 {
		t.Error("matched nothing")
	}
	if got := Candidates(matches[:1], entries); len(got) != len(entries) || got[0].ID != "text" {
		t.Errorf("candidates = %+v", got)
	}
}

func TestAsk(t *testing.T) {
	var prompt string
	f := fake{prompt: &prompt, answer: `{"matches":[{"number":2,"reason":"fits"},{"number":2,"reason":"again"},{"number":99,"reason":"made up"},{"number":0,"reason":"no"}]}`}
	var candidates []Match
	for i := range 30 {
		candidates = append(candidates, Match{Entry: Entry{Agent: f, Conversation: agent.Conversation{
			ID: strconv.Itoa(i), LastReply: strings.Repeat("x", 1000) + "TAIL", CWD: "/home/demo/shop",
		}}})
	}
	got, err := Ask(t.Context(), f, "the shop", Candidates(candidates, nil), nil, "/home/demo", time.Now())
	if err != nil || len(got) != 1 || got[0].ID != "1" || got[0].Why != "fits" {
		t.Errorf("got %+v %v", got, err)
	}
	if strings.Contains(prompt, "TAIL") || strings.Contains(prompt, "/home/demo") || strings.Count(prompt, `"number"`) != maxCandidates {
		t.Errorf("prompt has %d candidates, %d bytes", strings.Count(prompt, `"number"`), len(prompt))
	}
}
