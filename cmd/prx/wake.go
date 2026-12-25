package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
	"github.com/vatsalpatel/paperrex/internal/termproto"
	"github.com/vatsalpatel/paperrex/internal/ui"
)

func (a *app) sleep(id string) error {
	nap, err := a.store.Load(id)
	if err != nil {
		return err
	}
	// Rex's trust rule and its restart both go by the bare name.
	cwd, err := os.Getwd()
	if err != nil {
		cwd = nap.CWD
	}
	screen := ui.Sleep{Nap: nap, Home: a.home, Auto: a.configErr == nil && a.config.Wake.Mode == "auto"}
	wakeFailed := false
	report := func() {
		app := termproto.PlainApp
		if a.config.Nap.MarksIcon() {
			app = termproto.SleepApp
		}
		status := "idle"
		if nap.Unread {
			status = "done"
		}
		emit(termproto.Status(app, status, "asleep since "+nap.NappedAt.Format("15:04")))
	}
	screen.Seen = func() {
		nap.Unread = false
		report()
		// If this fails, the mark is back after a Rex restart.
		a.store.Update(nap.ID, func(n *state.Nap) { n.Unread = false })
	}
	watch := config.Watch(a.configPath)
	screen.Minute = func(s *ui.Sleep) {
		// The daemon reports what's wrong with a config.
		cfg, changed, _ := watch.Next(time.Now())
		if !changed {
			return
		}
		a.config = cfg
		s.Auto = cfg.Wake.Mode == "auto" && !wakeFailed
		report()
	}
	for {
		screen.Nap = nap
		token := os.Getenv(termproto.TokenEnv)
		emit(termproto.Resume(token, os.Getpid(), time.Now(), cwd, []string{"prx", "sleep", id}))
		// A tab without a name shows this.
		emit(termproto.Title(nap.Tab))
		report()
		choice, err := screen.Run()
		if err != nil {
			return err
		}
		if choice != ui.Closed {
			a.unmarkHere()
		}
		switch choice {
		case ui.Closed:
			return nil
		case ui.Wake:
			screen.Error = a.resume(nap).Error()
			// Otherwise every visit would try again.
			screen.Auto, wakeFailed = false, true
			continue
		case ui.Quit:
			err = a.store.Delete(id)
		}
		stopReporting()
		return err
	}
}

// unmarkHere takes the sleep mark off this pane's tab. It only has a moment,
// because someone is waiting for the agent. The daemon catches what it misses.
func (a *app) unmarkHere() {
	here := os.Getenv("REX_BLOCK")
	if here == "" || a.rexErr != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var clients []*rex.Client
	if endpoint := os.Getenv("REX_SERVER"); endpoint != "" {
		clients = append(clients, rex.NewClient(a.run, rex.Server{Endpoint: endpoint}))
	} else {
		// Only servers that the Rex app started set the variable.
		clients, _, _ = a.napper.AllClients(ctx, a.run)
	}
	for _, c := range clients {
		c.Connect(ctx)
		defer c.Close()
		panes, _ := c.Panes(ctx)
		for _, p := range panes {
			if p.BlockID == here {
				if p.Marked {
					c.Mark(ctx, p, false)
				}
				return
			}
		}
	}
}

// comeBack asks Rex to run this command again after a restart. Rex forgets it
// when the program ends.
func comeBack(command string) {
	if !term.IsTerminal(os.Stdout.Fd()) {
		return
	}
	cwd, _ := os.Getwd()
	emit(termproto.Resume(os.Getenv(termproto.TokenEnv), os.Getpid(), time.Now(), cwd, []string{"prx", command}))
}

func emit(sequence string) { os.Stdout.WriteString(sequence) }

func stopReporting() {
	emit(termproto.ClearResume(os.Getenv(termproto.TokenEnv), os.Getpid(), time.Now()))
	emit(termproto.ClearStatus())
}

// resume replaces this process with the agent, so it only returns on failure.
func (a *app) resume(nap state.Nap) error {
	err := become(nap.Command, nap.CWD, nap.Env, func() error {
		if err := a.store.Delete(nap.ID); err != nil {
			return err
		}
		stopReporting()
		return nil
	})
	err = errors.New("can't wake: " + err.Error())
	if _, missing := a.store.Load(nap.ID); missing != nil {
		return errors.Join(err, a.store.Save(nap))
	}
	return err
}

// become replaces this process with a command. ready runs once nothing but the
// exec itself can fail.
func become(command []string, cwd string, env []string, ready func() error) error {
	bin, err := exec.LookPath(command[0])
	if err != nil {
		return err
	}
	if bin, err = filepath.Abs(bin); err != nil {
		return err
	}
	if err := os.Chdir(cwd); err != nil {
		return err
	}
	if err := ready(); err != nil {
		return err
	}
	return syscall.Exec(bin, command, withEnv(os.Environ(), append([]string{"PWD=" + cwd}, env...)))
}

// withEnv replaces variables instead of adding a second copy, because most
// programs read the first one.
func withEnv(env, changes []string) []string {
	for _, c := range changes {
		name, _, _ := strings.Cut(c, "=")
		env = slices.DeleteFunc(env, func(e string) bool { return strings.HasPrefix(e, name+"=") })
		env = append(env, c)
	}
	return env
}

func (a *app) wake(ctx context.Context, target string) error {
	naps, err := a.store.List()
	if err != nil {
		fmt.Fprintln(os.Stderr, "warning:", err)
	}
	here := os.Getenv("REX_BLOCK")
	if target == "" {
		for _, nap := range slices.Backward(naps) {
			if here != "" && nap.BlockID == here {
				if where, ok := a.runningIn(ctx, nap); ok {
					return errors.New("it's running already, in " + where)
				}
				return a.resume(nap)
			}
		}
		return errors.New("nothing is asleep in this pane, name a tab or use all")
	}

	scan, err := a.scan(ctx, a.run)
	if err != nil {
		return err
	}
	naps = slices.DeleteFunc(naps, func(n state.Nap) bool { return scan.Running(n.ConversationID) })
	for i, nap := range naps {
		if ref, ok := scan.Panes[nap.BlockID]; ok {
			naps[i].Session, naps[i].Tab = ref.Pane.Session, ref.Pane.Tab
		}
	}
	if target != "all" {
		if naps, err = match(naps, target); err != nil {
			return err
		}
	}
	if len(naps) == 0 {
		fmt.Println("nothing is asleep")
		return nil
	}
	var errs []error
	for _, nap := range naps {
		if err := wakeElsewhere(ctx, scan, nap); err != nil {
			errs = append(errs, errors.New(human.OneLine(nap.Tab)+": "+err.Error()))
			continue
		}
		fmt.Println("woke", human.OneLine(nap.Tab))
	}
	return errors.Join(errs...)
}

// runningIn finds a tab that has the conversation open. If Rex doesn't answer it
// finds none, because waking has to work without Rex too.
func (a *app) runningIn(ctx context.Context, nap state.Nap) (string, bool) {
	if a.rexErr != nil {
		return "", false
	}
	scan, err := a.scan(ctx, rex.ReadOnly(a.run))
	if err != nil {
		return "", false
	}
	for _, t := range scan.Tabs {
		if strings.EqualFold(t.Conversation(), nap.ConversationID) {
			return t.Where(), true
		}
	}
	return "", false
}

func match(naps []state.Nap, target string) ([]state.Nap, error) {
	var found []state.Nap
	for _, nap := range naps {
		if target == nap.ID || target == nap.BlockID || strings.EqualFold(target, nap.ConversationID) {
			return []state.Nap{nap}, nil
		}
		if names(target, nap.Server, nap.Session, nap.Tab) {
			found = append(found, nap)
		}
	}
	switch len(found) {
	case 0:
		return nil, errors.New("no sleeping tab matches " + target)
	case 1:
		return found, nil
	}
	lines := []string{"several sleeping tabs match " + target + ", use a record ID:"}
	for _, nap := range found {
		lines = append(lines, "  "+nap.ID+"  "+nap.Server+"/"+human.OneLine(nap.Session)+"  "+nap.CWD)
	}
	return nil, errors.New(strings.Join(lines, "\n"))
}

func wakeElsewhere(ctx context.Context, scan napper.Scan, nap state.Nap) error {
	err := napper.WakeScreen(ctx, scan, nap)
	if errors.Is(err, napper.ErrTabClosed) {
		return errors.New("its tab is closed, resume it with: cd " + quote(nap.CWD) + " && " + quoteAll(nap.Command))
	}
	return err
}

func quoteAll(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = quote(a)
	}
	return strings.Join(quoted, " ")
}

func quote(s string) string {
	plain := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-=:@", r)
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
