package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	description = "Guard coding agents' tool calls with hard gates"
	url         = "github.com/queone/gard"
	nameColor   = "\x1b[1;38;5;231m"
	descColor   = "\x1b[38;5;245m"
	urlColor    = "\x1b[38;5;242m"
	reset       = "\x1b[0m"
)

// row is one form and its meaning in a help section.
type row struct{ form, meaning string }

// page is one help page. Every page shares the header and gets the version and help rows in Options.
type page struct {
	usage    []string
	commands []row
	options  []row
	examples []string
}

var mainPage = page{
	usage: []string{"gard COMMAND [OPTIONS]"},
	commands: []row{
		{"hook claude", "Answer one Claude Code PreToolUse or SessionStart hook input on stdin; writes only the local log"},
		{"hook codex", "Answer one Codex hook input on stdin; writes only session records and the local log"},
		{"rules codex", "Print the Codex rules file for the default and user policies; changes no files"},
		{"check COMMAND", "Print the decision for one shell command; changes no files"},
		{"policy", "Print the merged policy that applies in a folder; changes no files"},
		{"help [COMMAND]", "Print this help, or the help of one command; changes no files"},
		{"version", "Print the version; changes no files"},
	},
	examples: []string{
		"gard check -- git push",
		"gard check -d ~/code/app -- ./build.sh v1.2.3 'Ship it'",
		"gard policy -d ~/code/app",
	},
}

var pages = map[string]page{
	"hook": {
		usage: []string{"gard hook claude", "gard hook codex"},
		examples: []string{
			`printf '%s' '{"tool_name":"Bash","tool_input":{"command":"git push"}}' | gard hook claude`,
			`printf '%s' '{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"env git push"}}' | gard hook codex`,
		},
	},
	"rules": {
		usage:    []string{"gard rules codex"},
		examples: []string{"gard rules codex > \"${CODEX_HOME:-$HOME/.codex}/rules/gard.rules\""},
	},
	"check": {
		usage: []string{"gard check [-d DIR] [-b] -- COMMAND"},
		options: []row{
			{"-d, --dir DIR", "Decide as if the command ran in DIR (default: the current folder)"},
			{"-b, --background", "Decide as if the command ran in the background"},
		},
		examples: []string{"gard check -- 'git status; git push'"},
	},
	"policy": {
		usage:   []string{"gard policy [-d DIR]"},
		options: []row{{"-d, --dir DIR", "Merge the policy that applies in DIR (default: the current folder)"}},
	},
	"help":    {usage: []string{"gard help [COMMAND]"}},
	"version": {usage: []string{"gard version"}},
}

// render answers a help page: the shared header, then Usage, Commands, Options, and Examples, each body indented two
// spaces and each meaning aligned two spaces past the longest form in its section.
func render(p page, color bool) string {
	var b strings.Builder
	paint := func(code, text string) string {
		if !color {
			return text
		}
		return code + text + reset
	}
	fmt.Fprintf(&b, "%s v%s\n", paint(nameColor, "gard"), programVersion)
	fmt.Fprintf(&b, "%s\n", paint(descColor, description))
	fmt.Fprintf(&b, "%s\n", paint(urlColor, url))
	heading := func(name string) { fmt.Fprintf(&b, "\n%s\n", paint(nameColor, name)) }
	heading("Usage")
	for _, line := range p.usage {
		fmt.Fprintf(&b, "  %s\n", line)
	}
	if len(p.commands) > 0 {
		heading("Commands")
		writeRows(&b, p.commands)
	}
	heading("Options")
	writeRows(&b, append(append([]row{}, p.options...),
		row{"-v, --version", "Print the version"},
		row{"-h, -?, --help", "Print this help"},
	))
	if len(p.examples) > 0 {
		heading("Examples")
		for _, line := range p.examples {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}
	return b.String()
}

func writeRows(b *strings.Builder, rows []row) {
	width := 0
	for _, r := range rows {
		width = max(width, utf8.RuneCountInString(r.form))
	}
	for _, r := range rows {
		fmt.Fprintf(b, "  %s%s  %s\n", r.form, strings.Repeat(" ", width-utf8.RuneCountInString(r.form)), r.meaning)
	}
}

// colorOutput answers whether output goes to a color terminal.
func colorOutput(w io.Writer, getenv func(string) string) bool {
	f, ok := w.(*os.File)
	if !ok || getenv("NO_COLOR") != "" || getenv("TERM") == "dumb" {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func absolute(dir string) (string, error) {
	return filepath.Abs(dir)
}
