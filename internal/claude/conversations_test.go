package claude

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vatsalpatel/paperrex/internal/agent"
)

func said(kind, text string) string {
	return `{"type":"` + kind + `","cwd":"/work/my.shop","message":{"content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
}

func TestConversations(t *testing.T) {
	a, home := setup(t)
	projects := filepath.Join(home, ".claude", "projects")
	filler := strings.Repeat(`{"type":"progress","data":"`+strings.Repeat("x", 1000)+`"}`+"\n", 700)
	write(t, filepath.Join(projects, "-work-my-shop", id+".jsonl"),
		`{"type":"user","isMeta":true,"message":{"content":"meta"}}`+"\n"+
			`{"type":"user","message":{"content":"<command-name>/clear</command-name>"}}`+"\n"+
			`{"type":"user","cwd":"/work/other","message":{"content":"Fix the cart"}}`+"\n"+said("user", "Second prompt")+filler+
			`{"type":"ai-title","aiTitle":"Cart fix"}`+"\n"+
			`{"type":"custom-title","customTitle":"old name"}`+"\n"+`{"type":"custom-title","customTitle":"cart"}`+"\n"+
			said("assistant", "All green.")+`{"type":"assi`)
	write(t, filepath.Join(projects, "-work-my-shop", "notes.jsonl"), said("user", "not a conversation"))
	write(t, filepath.Join(projects, "-work-my-shop", "22222222-2222-4333-8444-555555555555.jsonl"), "")

	got := a.Conversations(t.Context())
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	c := got[0]
	if c.ID != id || c.Name != "cart" || c.Title != "Cart fix" || c.FirstPrompt != "Fix the cart" || c.LastReply != "All green." {
		t.Errorf("got %+v", c)
	}
	if c.CWD != "/work/my.shop" {
		t.Errorf("CWD = %q, want the folder the transcript is filed under", c.CWD)
	}
}

func TestMentions(t *testing.T) {
	a, home := setup(t)
	path := filepath.Join(home, "t.jsonl")
	long := strings.Repeat("y", 3<<20)
	write(t, path, said("user", "Deploy the Website")+
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"secretword"}]}}`+"\n"+
		`{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"sidequest"}]}}`+"\n"+
		said("assistant", long+" needle")+said("assistant", `a \"quoted\" word`)+said("assistant", "ends here")+`{"type":"user","message":{"content":"cutoff`)
	terms := []string{"website", "secretword", "sidequest", "needle", `"quoted"`, "ends", "assistant", "cutoff"}
	want := []bool{true, false, false, true, true, true, false, false}
	if got := a.Mentions(t.Context(), agent.Conversation{Path: path}, terms); !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if got := a.Mentions(t.Context(), agent.Conversation{Path: path + "x"}, []string{"a"}); got[0] {
		t.Error("found text in a missing file")
	}
}
