# paperrex

paperrex puts idle Claude Code tabs to sleep and wakes them when you need them. The command is `prx`. It works inside [Rex](https://superlogical.com/rex/docs), a terminal that keeps your tabs running in a background server.

I had 14 Claudes open on a 16 GB MacBook Air. Seven of them hadn't done anything in 14 hours, and the Mac was 2.2 GB into swap. I didn't want to close the tabs, because then I'd have to remember which conversation was in which one.

So `prx` keeps the tab and quits the Claude inside it. A small screen takes its place and shows the last reply:

```
💤  infra
    ~/code/infra
    asleep 2h 14m · freed 134 MB

    last reply:
    PR #412 is ready for review. CI is green, waiting on one approval.

    enter wake   s shell   q quit (forget this nap)
```

Press Enter and the same conversation comes back, through `claude --resume`. My Claudes use 80 to 180 MB each. A sleeping tab uses about 5.

paperrex is unofficial. Superlogical and Anthropic have nothing to do with it.

## Install

You need a Mac with [Rex](https://superlogical.com/rex/docs), Claude Code, and Go 1.27 or newer (`brew install go`).

1. Install `prx`:

   ```sh
   go install github.com/vatsalpatel/paperrex/cmd/prx@latest
   ```

2. Go puts it in `~/go/bin`. If your shell says `command not found: prx`, that folder isn't on your PATH yet. In zsh, which is the default on a Mac:

   ```sh
   echo 'export PATH="$HOME/go/bin:$PATH"' >> ~/.zprofile
   ```

   In fish, it's `fish_add_path ~/go/bin`. Open a new tab after that.

3. Let Claude Code report to Rex, if you haven't done that yet:

   ```sh
   rex skill setup
   ```

   Then restart the Claudes you have open. `prx` leaves a Claude alone if Rex doesn't know how to bring it back.

4. Set up `prx`, in a Rex tab:

   ```sh
   prx setup
   ```

It shows you each change and asks first:

- It adds two lines to `~/.config/rex/init.lua`, so that Rex brings back sleeping tabs, the daemon and the dashboard after a restart.
- It offers a skill for Claude Code. You only need it if you want [a Claude to look after the others](#let-a-claude-look-after-the-others).
- It offers to start the daemon. Say no if you want to see what would nap first.

At the end it checks everything. `prx doctor` runs the same checks again later.

To update, run the `go install` line again. Then stop the daemon with Ctrl-C and start it again.

## Quick start

If you said no to the daemon, do a dry run first. It doesn't touch any tab. It prints which tabs it would put to sleep, and why it's leaving the others alone.

```sh
prx daemon --dry-run
```

If the list looks right, start it for real in its own tab:

```sh
rex window new prx --focus=false -- prx daemon
```

It checks once a minute and naps any Claude that has been idle for an hour. Ctrl-C stops it. Tabs that are already asleep stay asleep, and Enter still wakes them.

## When a tab stays awake

- **Working.** Claude is in the middle of something.
- **Waiting on you.** It asked for a permission, showed you a question to answer, or needs a login.
- **Background job.** A dev server, a subagent, or any other process `prx` doesn't recognise.
- **Scheduled task.** Quitting would drop it, so Claude asks first when `prx` types `/exit`. `prx` cancels and leaves the tab awake.
- **Unsent draft.** You typed something and didn't send it.
- **Selected.** It's the current tab of its Rex session.
- **Recently used.** Looking at a tab resets its clock.
- **Can't be resumed.** For example, you opened Claude and never sent a prompt.
- **On your list.** You put it in `keep_awake`.

A finished reply you haven't read can still go to sleep. The tab stays marked as unread. If Claude ends a normal reply with "want me to do X?", that counts as finished too.

## Commands

| Command | What it does |
|---|---|
| `prx` or `prx top` | Dashboard. Shows who needs you, CPU, memory, and what naps when. `/` searches your tabs and old conversations |
| `prx daemon` | Puts idle tabs to sleep |
| `prx ls` | Lists every Claude and every sleeping tab |
| `prx wake <tab>` | Wakes one tab. `prx wake all` wakes all of them |
| `prx nap <tab>` | Puts tabs to sleep now. Busy ones stay awake |
| `prx peek <tab>` | Prints a Claude's whole last reply |
| `prx r` | Searches all your old conversations. Enter resumes one, or jumps to its tab if it's open |
| `prx find <words>` | Finds a conversation from a description |
| `prx setup` | Sets everything up. Safe to run again |
| `prx doctor` | Checks the setup |
| `prx version` | Prints the versions to put in a bug report |

I added search after it took me a dozen commands to find one closed tab by a word in its last message. In the dashboard, press `/`, type what you remember, and press Enter. If the tab is gone, the conversation opens in a new one. So you can close tabs.

In the dashboard, `p` shows a Claude's whole last reply without waking it. `x` closes a tab. It asks first, and tells you if you'd lose a draft or a running job.

On the sleeping screen, `s` gives you a shell and keeps the nap, so `prx wake` still works from there. `q` gives you a shell and forgets the nap. The conversation stays on disk both ways, and `prx r` can find it.

## Config

The file is `~/.config/paperrex/config.yaml`. You only need the keys you want to change. The daemon picks up edits within a minute.

```yaml
nap:
  after_minutes: 60      # how long a Claude has to be idle
  mode: idle             # pressure: only nap while swap is high. both: nap sooner while swap is high
  mark: icon             # icon, name (puts 💤 in the tab's name), or both
wake:
  mode: prompt           # auto wakes a tab when you switch to it
keep_awake:
  - notes                # a tab name, on any server
  - work/*/deploys       # or server/session/tab
servers: all             # or a list of Rex server names
```

It can also nap everything in the evening and wake it in the morning, or send you a notification when a Claude has been blocked for too long or uses too much memory. All of that is off by default. [SPEC.md](SPEC.md) has all the keys.

## Limits

- **One tab per session always stays awake.** Rex tells me which tab is selected in each session. It doesn't tell me which one is on your screen, so I leave them all alone.
- **Jumping to a tab needs Remote Control.** It's a setting in the Rex app, and it's off by default. Without it, `prx` tells you where the tab is.
- **macOS only, as far as I know.** I haven't run it on Linux.
- **Claude Code only.** I looked into Codex and left it out. See below.
- **It can break when Claude Code updates.** It reads Claude's own files, and their format isn't documented. I built it against Claude Code 2.1.358, and Rex 1.0.1 and 1.0.2.
- **Some Claudes don't report to Rex.** After a server restart, 8 of my 12 had no status there. I never found out why. `prx` uses Claude's own session file for those.

## Why not Codex?

I tried it. A Claude tab is a whole process of 80 to 180 MB. A normal Codex tab was 20 MB, and 37 MB after five minutes of real work, because Codex keeps all its conversations in one shared background process. That process didn't shrink when I closed the tabs. So a nap would free 15 to 30 MB, and `prx` couldn't tell which tab a running job belongs to. [SPEC.md](SPEC.md#why-not-codex) has the numbers.

## Let a Claude look after the others

I keep one Claude around that looks after my other tabs. `prx setup` offers to add a skill for that. Then you can ask it things like "who needs me?", "put the docs tabs to sleep" or "find the chat about Stripe and open it".

It uses `prx ls --json`, `prx peek`, `prx nap`, `prx wake`, `prx find --json` and `prx open`. A nap it asks for follows the same rules as any other, so it can't put a working tab to sleep. It can't close tabs with `prx` either. `prx skill` prints the guide it gets.

## Uninstall

1. Run `prx wake all`, so that no tab is left asleep.
2. Press Ctrl-C in the daemon's tab.
3. Delete the lines with `resume.trust.prx` from `~/.config/rex/init.lua`.
4. Delete the files:

   ```sh
   rm -r ~/go/bin/prx ~/.config/paperrex ~/.local/state/paperrex ~/.claude/skills/prx
   ```

   It's fine if some of them don't exist.

Your conversations belong to Claude Code, and they stay.

## What it reads and sends

It reads:

- **Claude's files:** the session files and your conversations in `~/.claude`.
- **Your lists of MCP servers:** `~/.claude.json`, the `.mcp.json` in each Claude's folder, and the ones that came with plugins. That's how it tells an MCP server from a job you started.
- **Your tabs:** what Rex says about them, and the text on a Claude's screen, to check for an unsent draft.
- **The list of running processes,** with their CPU and memory.

It keeps its own notes in `~/.local/state/paperrex`, and those include the last reply of each sleeping tab.

It sends nothing anywhere by default. If you set `find.agent: true`, `prx find` can ask Claude to pick a match when the local search isn't clear, and so can ⌃A in the dashboard's search. That sends your question and short summaries of up to 20 conversations, using your own Claude login. It says so each time.

A Claude that looks after your other tabs sees whatever `prx peek` and `prx find --json` print, which is text from your other conversations. That goes to Anthropic like anything else it reads.

## Tests

```sh
go test ./...          # needs rex on your PATH
go test -short ./...   # doesn't
```

The full run starts throwaway Rex servers with a fake `claude`. It never touches your real ones.

## License

MIT
