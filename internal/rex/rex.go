// Package rex is paperrex's only way to talk to Rex. Reads go over one connection
// while a scan runs. Everything else runs the rex CLI.
package rex

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	LocalLabel = "local"

	terminalBlock = "com.superlogical.terminal"
	callTimeout   = 15 * time.Second
)

type Runner func(ctx context.Context, args ...string) ([]byte, error)

// CLI returns a Runner for the rex binary. It never starts a server, and it
// drops REX_* variables so that results don't depend on the pane prx runs in.
func CLI(bin string) Runner {
	env := slices.DeleteFunc(os.Environ(), func(e string) bool {
		name, _, _ := strings.Cut(e, "=")
		return slices.Contains([]string{"REX_SERVER", "REX_SESSION", "REX_BLOCK", "REX_CLIENT"}, name)
	})
	return func(ctx context.Context, args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, append([]string{"--autostart=false"}, args...)...)
		cmd.Env = env
		// Its own group, or Ctrl-C would also hit a rex that is busy with a nap.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return nil, errors.New("rex: " + msg)
			}
			return nil, errors.New("rex: " + err.Error())
		}
		return out, nil
	}
}

type Server struct {
	Label    string
	Endpoint string
}

// Local says whether the server runs on this machine. paperrex reads processes
// and agent files directly, so it can only work there.
func (s Server) Local() bool { return strings.HasPrefix(s.Endpoint, "unix://") }

var listHosts = []string{"hosts", "list", "--json"}

func Servers(ctx context.Context, run Runner) ([]Server, error) {
	out, err := run(ctx, listHosts...)
	if err != nil {
		return nil, err
	}
	var raw struct {
		Home struct {
			Endpoint string `json:"endpoint"`
		} `json:"home"`
		Hosts []struct {
			Host struct {
				Label     string   `json:"label"`
				Endpoints []string `json:"endpoints"`
			} `json:"host"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, errors.New("rex hosts list: " + err.Error())
	}
	var servers []Server
	add := func(label, endpoint string) {
		known := slices.ContainsFunc(servers, func(s Server) bool { return s.Endpoint == endpoint })
		if endpoint != "" && !known {
			servers = append(servers, Server{Label: label, Endpoint: endpoint})
		}
	}
	add(LocalLabel, raw.Home.Endpoint)
	for _, h := range raw.Hosts {
		if len(h.Host.Endpoints) > 0 {
			add(h.Host.Label, h.Host.Endpoints[0])
		}
	}
	return servers, nil
}

// RememberServers saves asking for the host list again within a while. Errors
// aren't kept.
func RememberServers(run Runner, keep time.Duration) Runner {
	var mu sync.Mutex
	var last []byte
	var at time.Time
	return func(ctx context.Context, args ...string) ([]byte, error) {
		if !slices.Equal(args, listHosts) {
			return run(ctx, args...)
		}
		mu.Lock()
		defer mu.Unlock()
		if last != nil && time.Since(at) < keep {
			return last, nil
		}
		out, err := run(ctx, args...)
		if err == nil {
			last, at = out, time.Now()
		}
		return out, err
	}
}

type Client struct {
	Server Server
	run    Runner
	conn   *conn
}

func NewClient(run Runner, s Server) *Client { return &Client{Server: s, run: run} }

// Connect makes reads cheaper until Close. Without a connection they go through
// the CLI, so a failure only costs time. Not safe while the client is in use.
func (c *Client) Connect(ctx context.Context) {
	if conn, err := dial(ctx, c.Server.Endpoint); err == nil {
		c.conn = conn
	}
}

func (c *Client) Connected() bool { return c.conn != nil }

func (c *Client) Close() {
	if c.conn != nil {
		c.conn.close()
		c.conn = nil
	}
}

func (c *Client) read(ctx context.Context, method string, args map[string]any, into any, cli ...string) error {
	if c.conn != nil {
		return c.conn.call(ctx, method, args, into)
	}
	out, err := c.call(ctx, cli...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(out, into); err != nil {
		return errors.New("rex " + method + ": " + err.Error())
	}
	return nil
}

func (c *Client) call(ctx context.Context, args ...string) ([]byte, error) {
	return c.run(ctx, append([]string{"-S", c.Server.Endpoint}, args...)...)
}

type Pane struct {
	SessionID string
	Session   string
	WindowID  string
	// Tab is the tab's name, or the pane's title if nobody named the tab.
	Tab string
	// Label is the name Rex keeps, without SleepMark.
	Label   string
	BlockID string
	Focused bool
	// Marked means the tab's name carries SleepMark. Tab leaves it out.
	Marked bool
	// Alone means the tab has no other pane.
	Alone bool
}

// SleepMark goes in front of a sleeping tab's name, because Rex has no way to
// give a tab its own icon.
const SleepMark = "💤 "

func (c *Client) Panes(ctx context.Context) ([]Pane, error) {
	var list struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	if err := c.read(ctx, "session.list", nil, &list, "ls", "--json"); err != nil {
		return nil, err
	}
	var panes []Pane
	for _, s := range list.Sessions {
		var view sessionView
		if err := c.read(ctx, "session.view", map[string]any{"session_id": s.ID}, &view, "window", "ls", "-s", s.ID, "--json"); err != nil {
			return nil, err
		}
		found := view.panes()
		for i := range found {
			found[i].SessionID, found[i].Session = s.ID, s.Label
			if found[i].unnamed() {
				found[i].Tab = cmp.Or(c.title(ctx, found[i]), found[i].Tab)
			}
		}
		panes = append(panes, found...)
	}
	return panes, nil
}

type sessionView struct {
	Active  string `json:"active_window_id"`
	Windows []struct {
		ID      string `json:"window_id"`
		Label   string `json:"label"`
		Focused string `json:"focused_block_id"`
		Layers  []struct {
			Blocks []struct {
				ID      string `json:"block_id"`
				Creator string `json:"creator_name"`
			} `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

func (view sessionView) panes() []Pane {
	var panes []Pane
	for _, w := range view.Windows {
		first := len(panes)
		tab, marked := strings.CutPrefix(w.Label, SleepMark)
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				if b.Creator != terminalBlock {
					continue
				}
				panes = append(panes, Pane{
					WindowID: w.ID,
					Tab:      tab,
					Label:    tab,
					Marked:   marked,
					BlockID:  b.ID,
					Focused:  w.ID == view.Active && b.ID == w.Focused,
				})
			}
		}
		if len(panes) == first+1 {
			panes[first].Alone = true
		}
	}
	return panes
}

func (c *Client) block(ctx context.Context, p Pane, method string, into any) error {
	return c.read(ctx, terminalBlock+"."+method, map[string]any{"session_id": p.SessionID, "block_id": p.BlockID}, into,
		"block", "call", "-s", p.SessionID, "-b", p.BlockID, method)
}

type Process struct {
	PID    int    `json:"pid"`
	Name   string `json:"name"`
	Argv0  string `json:"argv0"`
	Script string `json:"script"`
	CWD    string `json:"cwd"`
}

type Processes struct {
	Foreground *Process  `json:"foreground"`
	Ancestors  []Process `json:"ancestors"`
}

// unnamed says whether Rex made the label up from the window's ID.
func (p Pane) unnamed() bool {
	return len(p.WindowID) >= 8 && p.Label == "Window "+p.WindowID[len(p.WindowID)-8:]
}

// title returns "" if there is none, or if it can't be read.
func (c *Client) title(ctx context.Context, p Pane) string {
	var out struct {
		Title string `json:"title"`
	}
	c.block(ctx, p, "title", &out)
	return strings.TrimSpace(out.Title)
}

func (c *Client) Processes(ctx context.Context, p Pane) (Processes, error) {
	var out Processes
	err := c.block(ctx, p, "process", &out)
	return out, err
}

type Status struct {
	ID        string    `json:"id"`
	App       string    `json:"app"`
	State     string    `json:"state"`
	Kind      string    `json:"kind"`
	Owner     *Process  `json:"owner"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (c *Client) Status(ctx context.Context, p Pane) ([]Status, error) {
	var out struct {
		Records []Status `json:"records"`
	}
	err := c.block(ctx, p, "program_status", &out)
	return out.Records, err
}

type ResumeRecord struct {
	Owner           Process  `json:"owner"`
	Command         []string `json:"command"`
	CWD             string   `json:"cwd"`
	Env             []string `json:"env"`
	Chosen          bool     `json:"chosen"`
	Trusted         bool     `json:"trusted"`
	UntrustedReason string   `json:"untrusted_reason"`
}

func (c *Client) ResumeRecords(ctx context.Context, p Pane) ([]ResumeRecord, error) {
	var out struct {
		Records []ResumeRecord `json:"records"`
	}
	err := c.block(ctx, p, "program_resume_records", &out)
	return out.Records, err
}

// HasMode says whether the terminal knows a private mode, such as 1004.
func (c *Client) HasMode(ctx context.Context, p Pane, number int) (bool, error) {
	var out struct {
		Modes []struct {
			Number int `json:"number"`
		} `json:"modes"`
	}
	if err := c.block(ctx, p, "modes", &out); err != nil {
		return false, err
	}
	for _, m := range out.Modes {
		if m.Number == number {
			return true, nil
		}
	}
	return false, nil
}

// Screen returns the scrollback and screen with their styling, as escape
// sequences.
func (c *Client) Screen(ctx context.Context, p Pane) (string, error) {
	if c.conn != nil {
		var out struct{ Content string }
		err := c.conn.call(ctx, terminalBlock+".format", map[string]any{
			"session_id": p.SessionID, "block_id": p.BlockID,
			"args": map[string]any{"format": "vt", "trim": true},
		}, &out)
		if err == nil {
			return out.Content, nil
		}
		// One message holds 1 MB at most. The CLI copes with longer scrollback.
	}
	out, err := c.call(ctx, "capture", "-s", p.SessionID, "-b", p.BlockID, "--trim", "--format=vt")
	return string(out), err
}

func (c *Client) Send(ctx context.Context, p Pane, text string) error {
	_, err := c.call(ctx, "send", "-s", p.SessionID, "-b", p.BlockID, "--", text)
	return err
}

func (c *Client) Key(ctx context.Context, p Pane, key string) error {
	_, err := c.call(ctx, "send-key", "-s", p.SessionID, "-b", p.BlockID, key)
	return err
}

// Focus makes a pane the focused one in its session. The app may not follow. See
// Show.
func (c *Client) Focus(ctx context.Context, p Pane) error {
	_, err := c.call(ctx, "focus", "-s", p.SessionID, p.BlockID)
	return err
}

// Mark adds or removes SleepMark in the name of a pane's tab.
func (c *Client) Mark(ctx context.Context, p Pane, on bool) error {
	label := p.Label
	if on {
		label = SleepMark + label
	}
	_, err := c.call(ctx, "window", "rename", "-s", p.SessionID, "--", p.WindowID, label)
	return err
}

// Show asks the Rex app to switch to a pane's tab. It needs Remote Control,
// which is off by default, and a single connected app.
func (c *Client) Show(ctx context.Context, p Pane) error {
	_, err := c.call(ctx, "do", "session.select", "session_id="+p.SessionID, "window_id="+p.WindowID)
	return err
}

// OpenShell opens a tab with a shell in it and returns its pane.
func (c *Client) OpenShell(ctx context.Context, sessionID, label, cwd string, focus bool) (Pane, error) {
	args := []string{"window", "new", "-s", sessionID, "-c", cwd, "--json", "--focus=" + strconv.FormatBool(focus)}
	if label != "" && !strings.HasPrefix(label, "-") {
		args = append(args, label)
	}
	out, err := c.call(ctx, args...)
	if err != nil {
		return Pane{}, err
	}
	var made struct {
		WindowID string   `json:"window_id"`
		Blocks   []string `json:"block_ids"`
	}
	if err := json.Unmarshal(out, &made); err != nil {
		return Pane{}, errors.New("rex window new: " + err.Error())
	}
	if len(made.Blocks) == 0 {
		return Pane{}, errors.New("rex window new: no pane in the answer")
	}
	return Pane{SessionID: sessionID, WindowID: made.WindowID, BlockID: made.Blocks[0], Tab: label}, nil
}

// OpenProgram opens a tab that runs a program, without switching to it.
func (c *Client) OpenProgram(ctx context.Context, sessionID, label, cwd string, command ...string) error {
	args := []string{"window", "new", label, "-s", sessionID, "-c", cwd, "--focus=false", "--"}
	_, err := c.call(ctx, append(args, command...)...)
	return err
}

// ClosePane ends whatever runs in it. The tab goes with its last pane.
func (c *Client) ClosePane(ctx context.Context, p Pane) error {
	_, err := c.call(ctx, "block", "close", "-s", p.SessionID, p.BlockID)
	return err
}

// ReadOnly refuses every command that could change a pane or a server.
func ReadOnly(run Runner) Runner {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		rest := args
		if len(rest) > 2 && rest[0] == "-S" {
			rest = rest[2:]
		}
		allowed := len(rest) > 0 && slices.Contains([]string{"ls", "capture", "whoami"}, rest[0])
		if len(rest) > 1 {
			pair := rest[0] + " " + rest[1]
			allowed = allowed || slices.Contains([]string{"window ls", "hosts list", "config check"}, pair)
		}
		if len(rest) > 6 && rest[0] == "block" && rest[1] == "call" {
			allowed = slices.Contains([]string{"process", "program_status", "program_resume_records", "modes", "title"}, rest[6])
		}
		if !allowed {
			return nil, errors.New("refused in read-only mode: rex " + strings.Join(rest, " "))
		}
		return run(ctx, args...)
	}
}
