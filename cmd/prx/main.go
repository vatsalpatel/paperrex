package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/vatsalpatel/paperrex/internal/agent"
	"github.com/vatsalpatel/paperrex/internal/claude"
	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/doctor"
	"github.com/vatsalpatel/paperrex/internal/mem"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/proc"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
)

const usage = `prx puts idle Claude Code tabs in Rex to sleep.

  prx daemon [--dry-run]   nap idle agents. A dry run only prints what it would do
  prx ls                   list agents and sleeping tabs
  prx, prx top             watch every tab: who needs you, CPU, memory, naps
  prx r                    find any conversation and resume it, or jump to its tab
  prx find WORDS           find a conversation by describing it
  prx wake [TAB | all]     wake a sleeping tab, or the one in this pane
  prx nap TAB...           nap tabs now. Tabs that are busy stay awake
  prx peek TAB             print an agent's whole last reply
  prx setup                set everything up. It asks before each change
  prx doctor               check the setup and say what to fix
  prx version              print versions for a bug report
  prx sleep RECORD         the sleeping screen, started by the daemon

For an agent that looks after the other tabs:

  prx skill                print the guide
  prx ls --json            every agent and sleeping tab
  prx find --json WORDS    the best matching conversations
  prx open [--background] ID
                           go to a conversation, wake it, or resume it in a new tab`

// onlyUnder is set in the build that tests use, so that it can never act on
// real tabs. A restarted Rex can start programs with the user's own home.
var onlyUnder string

var errUsage = errors.New(usage)

type app struct {
	home       string
	executable string
	stateDir   string
	configPath string
	config     config.Config
	configErr  error
	run        rex.Runner
	rexErr     error
	store      *state.Store
	napper     *napper.Napper
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := dispatch(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"top"}
	}
	a, err := newApp()
	if err != nil {
		return err
	}
	command, rest := args[0], args[1:]
	switch {
	case command == "help" || command == "-h" || command == "--help":
		fmt.Println(usage)
		return nil
	case command == "sleep" && len(rest) == 1:
		return a.sleep(rest[0])
	case command == "setup" && len(rest) == 0:
		return a.setup(ctx)
	case (command == "version" || command == "--version") && len(rest) == 0:
		return a.version(ctx)
	case command == "doctor" && len(rest) == 0:
		return a.doctor(ctx)
	case command == "wake" && len(rest) <= 1:
		target := ""
		if len(rest) == 1 {
			target = rest[0]
		}
		return a.wake(ctx, target)
	case (command == "r" || command == "resume") && len(rest) == 0:
		return a.pick(ctx)
	case command == "top" && len(rest) == 0:
		return a.top(ctx)
	case command == "skill" && len(rest) == 0:
		fmt.Print(guide)
		return nil
	case command == "ls" && len(rest) == 1 && rest[0] == "--json":
		return a.lsJSON(ctx)
	case command == "peek" && len(rest) == 1:
		return a.peek(ctx, rest[0])
	case command == "nap" && len(rest) > 0 && !slices.ContainsFunc(rest, isFlag):
		return a.napTabs(ctx, rest)
	case command == "open" && len(rest) == 1 && !isFlag(rest[0]):
		return a.openID(ctx, rest[0], false)
	case command == "open" && len(rest) == 2 && rest[0] == "--background":
		return a.openID(ctx, rest[1], true)
	case command == "open" && len(rest) == 2 && rest[1] == "--background":
		return a.openID(ctx, rest[0], true)
	case command == "find" && len(rest) > 1 && rest[0] == "--json":
		return a.findJSON(ctx, strings.Join(rest[1:], " "))
	case command == "find" && len(rest) > 0 && !isFlag(rest[0]):
		return a.find(ctx, strings.Join(rest, " "))
	case command == "ls" && len(rest) == 0:
		return a.ls(ctx)
	case command == "daemon" && len(rest) == 0:
		return a.daemon(ctx, false)
	case command == "daemon" && len(rest) == 1 && rest[0] == "--dry-run":
		return a.daemon(ctx, true)
	}
	return errUsage
}

func isFlag(arg string) bool { return strings.HasPrefix(arg, "-") }

func newApp() (*app, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(home, onlyUnder) {
		return nil, errors.New("this is a test build, and " + home + " isn't a test's home folder")
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	a := &app{
		home:       home,
		executable: executable,
		stateDir:   state.DefaultDir(home),
		configPath: config.DefaultPath(home),
	}
	a.config, a.configErr = config.Load(a.configPath)
	a.store = state.NewStore(a.stateDir)
	bin, err := exec.LookPath("rex")
	if err != nil {
		a.rexErr = errors.New("rex isn't on PATH")
	}
	a.run = rex.CLI(bin)
	a.napper = &napper.Napper{
		Adapters:   []agent.Adapter{claude.New(home)},
		Config:     a.config,
		Store:      a.store,
		Executable: executable,
		Processes:  proc.Snapshot,
	}
	return a, nil
}

// ready stops commands that need Rex and a valid config.
func (a *app) ready() error { return errors.Join(a.configErr, a.rexErr) }

// useFewCores saves about 2 MB, because Go sets memory aside for every core.
func useFewCores() {
	if os.Getenv("GOMAXPROCS") == "" {
		runtime.GOMAXPROCS(min(2, runtime.NumCPU()))
	}
}

func (a *app) daemon(ctx context.Context, dryRun bool) error {
	if err := a.ready(); err != nil {
		return err
	}
	if !dryRun {
		unlock, err := a.store.Lock()
		if err != nil {
			return err
		}
		defer unlock()
	}
	useFewCores()
	if !dryRun {
		comeBack("daemon")
	}
	d := napper.Daemon{
		Napper: a.napper, Run: a.run, DryRun: dryRun, Out: os.Stdout,
		Notify: term.IsTerminal(os.Stdout.Fd()), Swap: mem.SwapUsed, Clock: time.Now,
		Watch: config.Watch(a.configPath),
	}
	return d.Loop(ctx)
}

func (a *app) doctor(ctx context.Context) error {
	checks := doctor.Run(ctx, doctor.Input{
		Run:        rex.ReadOnly(a.run),
		RexError:   a.rexErr,
		Executable: a.executable,
		ConfigPath: a.configPath,
		ConfigErr:  a.configErr,
		Config:     a.config,
		StateDir:   a.stateDir,
		Napper:     a.napper,
		Skill:      a.skillFile(),
	})
	marks := map[doctor.Level]string{doctor.OK: "✓", doctor.Warn: "⚠", doctor.Fail: "✗"}
	failed := false
	for _, c := range checks {
		fmt.Println(marks[c.Level], c.Text)
		for _, line := range c.Fix {
			fmt.Println("   ", line)
		}
		failed = failed || c.Level == doctor.Fail
	}
	if failed {
		return errors.New("\nsome checks failed")
	}
	return nil
}
