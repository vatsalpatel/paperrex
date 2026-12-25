package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vatsalpatel/paperrex/internal/doctor"
	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/rex"
)

// setup makes the changes a new install needs. It asks before each one.
func (a *app) setup(ctx context.Context) error {
	if err := a.ready(); err != nil {
		return err
	}
	if check := doctor.CheckPath(a.executable); check.Level != doctor.OK {
		return errors.New(check.Text + ". " + strings.Join(check.Fix, " "))
	}
	in := bufio.NewReader(os.Stdin)
	if err := a.setupRules(ctx, in); err != nil {
		return err
	}
	if err := a.setupSkill(in); err != nil {
		return err
	}
	if err := a.setupDaemon(ctx, in); err != nil {
		return err
	}
	fmt.Println()
	return a.doctor(ctx)
}

func (a *app) setupRules(ctx context.Context, in *bufio.Reader) error {
	file, missing, err := doctor.MissingRules(ctx, a.run)
	if err != nil {
		return err
	}
	if len(missing) == 0 {
		fmt.Println("Rex already trusts prx.")
		return nil
	}
	fmt.Println("Rex needs these lines to bring sleeping tabs, the daemon and the dashboard back after a restart:")
	fmt.Println()
	for _, rule := range missing {
		fmt.Println("  " + rule)
	}
	fmt.Println()
	if !ask(in, "Add them to "+human.Path(file, a.home)+" and reload Rex's config?") {
		fmt.Println("Left it as it is.")
		return nil
	}
	if err := appendLines(file, missing); err != nil {
		return err
	}
	if _, missing, err = doctor.MissingRules(ctx, a.run); err != nil {
		return err
	}
	if len(missing) > 0 {
		return errors.New("added the lines to " + file + ", but Rex doesn't use them. Does something above them end the file early?")
	}
	servers, err := rex.Servers(ctx, a.run)
	if err != nil {
		return err
	}
	for _, s := range servers {
		if !s.Local() {
			fmt.Println(human.OneLine(s.Label) + " is another machine. paperrex only works on the one it runs on, so set it up there too.")
			continue
		}
		if _, err := a.run(ctx, "-S", s.Endpoint, "config", "reload"); err != nil {
			fmt.Println("Couldn't reload " + human.OneLine(s.Label) + ": " + err.Error())
			continue
		}
		fmt.Println("Reloaded " + human.OneLine(s.Label) + ".")
	}
	return nil
}

func (a *app) setupDaemon(ctx context.Context, in *bufio.Reader) error {
	if a.store.DaemonRunning() {
		fmt.Println("The daemon is running already. Restart it once, so that it comes back after a Rex restart.")
		return nil
	}
	block := os.Getenv("REX_BLOCK")
	if block == "" {
		fmt.Println("This isn't a Rex tab. Open one and run prx daemon in it.")
		return nil
	}
	if !ask(in, "Start the daemon in a new tab? Agents idle for "+human.Duration(a.config.NapAfter())+" will nap.") {
		fmt.Println("Run prx daemon when you want it. prx daemon --dry-run only shows what it would do.")
		return nil
	}
	here, err := a.paneOf(ctx, block)
	if err != nil {
		return err
	}
	prx, err := exec.LookPath("prx")
	if err != nil {
		return err
	}
	if err := here.Client.OpenProgram(ctx, here.Pane.SessionID, "prx", a.home, prx, "daemon"); err != nil {
		return err
	}
	fmt.Println("The daemon runs in the tab called prx. Ctrl-C there stops it.")
	return nil
}

func (a *app) paneOf(ctx context.Context, block string) (napper.PaneRef, error) {
	clients, _, err := a.napper.AllClients(ctx, a.run)
	if err != nil {
		return napper.PaneRef{}, err
	}
	for _, c := range clients {
		panes, err := c.Panes(ctx)
		if err != nil {
			continue
		}
		if i := slices.IndexFunc(panes, func(p rex.Pane) bool { return p.BlockID == block }); i >= 0 {
			return napper.PaneRef{Client: c, Pane: panes[i]}, nil
		}
	}
	return napper.PaneRef{}, errors.New("no Rex server knows this pane")
}

func ask(in *bufio.Reader, question string) bool {
	fmt.Print(question + " [y/N] ")
	answer, _ := in.ReadString('\n')
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

// appendLines keeps what is there. Opening the file to append also follows a
// symlink, which dotfile managers use.
func appendLines(file string, lines []string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	text := "-- paperrex: lets Rex start prx again after a restart\n" + strings.Join(lines, "\n") + "\n"
	if size, err := f.Seek(0, io.SeekEnd); err == nil && size > 0 {
		end := make([]byte, 1)
		if _, err := f.ReadAt(end, size-1); err == nil && end[0] != '\n' {
			text = "\n" + text
		}
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}
