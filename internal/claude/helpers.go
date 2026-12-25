package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vatsalpatel/paperrex/internal/proc"
)

var languageServers = []string{
	"gopls", "typescript-language-server", "pyright-langserver", "basedpyright-langserver",
	"rust-analyzer", "clangd", "sourcekit-lsp", "jdtls", "lua-language-server", "csharp-ls",
	"intelephense", "kotlin-language-server", "kotlin-lsp", "ruby-lsp", "elixir-ls",
	"yaml-language-server", "terraform-ls", "zls",
}

func (a Adapter) IsHelper(child proc.Process, cwd string, env []string) bool {
	words := strings.Fields(child.Command)
	if len(words) == 0 {
		return false
	}
	// Bash tool calls and background shells source a snapshot. This comes first,
	// so that nothing inside the user's own command can pass for a helper.
	if strings.Contains(child.Command, "/shell-snapshots/") {
		return false
	}
	program := filepath.Base(words[0])
	switch {
	case program == "caffeinate":
		return true
	case isGitWatcher(program, child.Command):
		return true
	case slices.Contains(languageServers, program):
		return true
	case len(words) > 1 && isRuntime(program) && slices.Contains(languageServers, filepath.Base(words[1])):
		return true
	}
	return slices.ContainsFunc(a.mcpServers(cwd, env), func(m mcpServer) bool { return m.matches(words) })
}

func isGitWatcher(program, command string) bool {
	if !strings.HasSuffix(command, "fsmonitor--daemon run") {
		return false
	}
	return program == "git" || strings.HasPrefix(command, `/bin/sh -c exec 3<&0; "$@" & watcher=$!`)
}

func isRuntime(program string) bool {
	return slices.Contains([]string{"node", "bun", "deno", "python", "python3", "ruby", "java"}, program)
}

type mcpServer struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// matches compares plain arguments as well as the program, because npx and uvx
// show up under another name, such as "npm exec <package>".
func (m mcpServer) matches(words []string) bool {
	if m.Command == "" {
		return false
	}
	var plain []string
	for _, a := range m.Args {
		if !strings.HasPrefix(a, "-") {
			plain = append(plain, strings.Fields(a)...)
		}
	}
	sameProgram := slices.ContainsFunc(words[:min(2, len(words))], func(w string) bool {
		return filepath.Base(w) == filepath.Base(m.Command)
	})
	launcher := slices.Contains([]string{"npx", "bunx", "uvx", "pnpx"}, filepath.Base(m.Command))
	if !sameProgram && !(launcher && len(plain) > 0) {
		return false
	}
	for _, p := range plain {
		if !slices.Contains(words, p) {
			return false
		}
	}
	return true
}

func (a Adapter) mcpServers(cwd string, env []string) []mcpServer {
	dir := a.dir(env)
	var found []mcpServer

	mainFile := filepath.Join(a.home, ".claude.json")
	if dir != filepath.Join(a.home, ".claude") {
		mainFile = filepath.Join(dir, ".claude.json")
	}
	var main struct {
		Servers  map[string]mcpServer `json:"mcpServers"`
		Projects map[string]struct {
			Servers map[string]mcpServer `json:"mcpServers"`
		} `json:"projects"`
	}
	if data, err := os.ReadFile(mainFile); err == nil && json.Unmarshal(data, &main) == nil {
		for _, s := range main.Servers {
			found = append(found, s)
		}
		for path, p := range main.Projects {
			if path != cwd && !strings.HasPrefix(cwd, path+"/") {
				continue
			}
			for _, s := range p.Servers {
				found = append(found, s)
			}
		}
	}

	files := []string{filepath.Join(cwd, ".mcp.json")}
	plugins, _ := filepath.Glob(filepath.Join(dir, "plugins", "cache", "*", "*", "*", ".mcp.json"))
	for _, f := range append(files, plugins...) {
		found = append(found, readMCPFile(f)...)
	}
	return found
}

// readMCPFile takes both shapes in use: a map of servers, or that map under
// "mcpServers".
func readMCPFile(path string) []mcpServer {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	data = []byte(strings.ReplaceAll(string(data), "${CLAUDE_PLUGIN_ROOT}", filepath.Dir(path)))
	var wrapped struct {
		Servers map[string]mcpServer `json:"mcpServers"`
	}
	if json.Unmarshal(data, &wrapped) != nil {
		return nil
	}
	servers := wrapped.Servers
	if servers == nil && json.Unmarshal(data, &servers) != nil {
		return nil
	}
	var out []mcpServer
	for _, s := range servers {
		out = append(out, s)
	}
	return out
}
