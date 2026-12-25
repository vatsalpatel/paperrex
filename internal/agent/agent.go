// Package agent defines what paperrex needs to know about a coding agent.
// Everything specific to one agent lives behind Adapter.
package agent

import (
	"context"
	"time"

	"github.com/vatsalpatel/paperrex/internal/proc"
)

// Program is the foreground program of a pane, as the terminal sees it.
type Program struct {
	PID    int
	Name   string
	Argv0  string
	Script string
	CWD    string
}

// OwnRecord is what an agent writes about its running process. It is a second
// opinion next to the terminal's status, and not every agent has one.
type OwnRecord struct {
	ConversationID string
	Name           string
	Idle           bool
	Status         string
	Since          time.Time
}

// Conversation is a summary of one conversation on disk. Any text may be empty.
type Conversation struct {
	ID string
	// Name is the one the user gave it, and Title the one the agent made up.
	Name        string
	Title       string
	FirstPrompt string
	LastReply   string
	// CWD is the folder it has to be resumed in.
	CWD       string
	UpdatedAt time.Time
	Path      string
}

// Adapter is one agent. The env arguments hold NAME=value entries the agent was
// started with that change where it keeps its data.
type Adapter interface {
	Name() string
	Matches(Program) bool

	// ConversationID reads the ID out of the agent's resume command.
	ConversationID(resume []string) (string, bool)

	// OwnRecord returns false when there is no record, or none it can read.
	OwnRecord(pid int, env []string) (OwnRecord, bool)

	// Saved says whether the conversation is on disk, so that it can be resumed.
	Saved(conversationID string, env []string) bool

	// LastReply returns "" when it finds none.
	LastReply(conversationID string, env []string) string

	// Conversations lists what is on disk, in no particular order. It skips what
	// it can't read.
	Conversations(ctx context.Context) []Conversation

	// Mentions says which of the lowercase terms appear in what the user and the
	// agent wrote in a conversation.
	Mentions(ctx context.Context, c Conversation, terms []string) []bool

	ResumeCommand(conversationID string) []string

	// Ask sends one question outside of any conversation and returns JSON that
	// follows the schema.
	Ask(ctx context.Context, prompt, schema string) ([]byte, error)

	// IsHelper says whether a direct child of the agent can be killed without
	// losing the user's work.
	IsHelper(child proc.Process, cwd string, env []string) bool

	// Draft returns the text the user typed into the input box. It returns false
	// when the screen shows no input box. The screen includes escape sequences,
	// because styling can be all that sets a placeholder apart from a draft.
	Draft(screen string) (string, bool)

	// QuitCommand is typed into the input box, followed by Enter.
	QuitCommand() string

	// ExitQuestion says whether the agent answered the quit command with a
	// question, and what quitting would stop. Esc has to cancel it.
	ExitQuestion(screen string) (string, bool)
}

func Find(adapters []Adapter, p Program) (Adapter, bool) {
	for _, a := range adapters {
		if a.Matches(p) {
			return a, true
		}
	}
	return nil, false
}
