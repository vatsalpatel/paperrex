package main

import (
	"bufio"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/vatsalpatel/paperrex/internal/claude"
	"github.com/vatsalpatel/paperrex/internal/human"
)

//go:embed guide.md
var guide string

const skillMark = `<!-- Installed by "prx setup". -->`

// skillStub only points to prx skill, so the guide always fits the version.
const skillStub = `---
name: prx
description: Look after the user's other Claude Code tabs in Rex. Use it to see which tabs need the user, are working, idle or asleep, to read a tab's last reply, to put tabs to sleep or wake them, and to find and reopen old conversations.
---
` + skillMark + `

Run ` + "`prx skill`" + ` and follow the guide it prints. If the command fails, run ` + "`prx help`" + `.
`

func (a *app) skillFile() string { return claude.New(a.home).SkillFile("prx") }

func (a *app) setupSkill(in *bufio.Reader) error {
	file := a.skillFile()
	shown := human.Path(file, a.home)
	old, err := os.ReadFile(file)
	switch {
	case err == nil && string(old) == skillStub:
		fmt.Println("Claude Code already has the prx skill.")
		return nil
	case err == nil && !strings.Contains(string(old), skillMark):
		fmt.Println(shown + " isn't from prx, so it stays as it is.")
		return nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return err
	}
	if !ask(in, "Add a skill to "+shown+", so that a Claude can look after your other tabs?") {
		fmt.Println("No skill added.")
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, []byte(skillStub), 0o644); err != nil {
		return err
	}
	fmt.Println("Added the skill. New Claude sessions can use it.")
	return nil
}
