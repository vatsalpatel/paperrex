// Package trustrule holds the init.lua lines that let Rex start prx again.
package trustrule

const (
	// Line covers sleeping screens. Without it a restart loses them.
	Line = `rex.set("resume.trust.prx", { command = { "prx", "sleep", rex.match.id } })`
	// Start covers the daemon and the dashboard.
	Start = `rex.set("resume.trust.prx-daemon", { command = { "prx", { "daemon", "top" } } })`
)
