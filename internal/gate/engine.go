// Package gate decides one agent tool call against a merged policy: it finds the hard gates a command line reaches,
// the exempt and standing forms that pass, and the confirmed read-only forms that need no decision.
package gate

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/queone/gard/internal/policy"
	"github.com/queone/gard/internal/shell"
)

// Decisions.
const (
	Allow = "allow"
	Ask   = "ask"
	Deny  = "deny"
	None  = "none"
)

// Fields names the tool-input fields an exempt, standing, or confirmed form may carry.
var Fields = set("command", "description", "timeout", "run_in_background")

// Request is one shell tool call.
type Request struct {
	Tool       string
	Command    string
	Background bool
	Fields     []string
	Cwd        string
}

// Result is the decision for one call, with its reason, the gates that applied, and the programs it names.
type Result struct {
	Decision string
	Reason   string
	Gates    []string
	Programs []string
}

type finding struct {
	gate string
	text string
}

type engine struct {
	p     *policy.Policy
	found []finding
}

func (e *engine) add(gate, text string) {
	e.found = append(e.found, finding{gate, text})
}

// Decide answers the decision for a shell tool call. Only Bash may use an exemption, a standing form, or a
// confirmed form; a Monitor call is checked against the gates alone.
func Decide(p *policy.Policy, req Request) Result {
	file, err := shell.Parse(req.Command)
	if err != nil {
		return Result{Decision: Ask, Gates: []string{"parser"},
			Reason: fmt.Sprintf("the parser rejects this command, so gard cannot read it (%s).", firstLine(err.Error()))}
	}
	e := &engine{p: p}
	programs := Programs(p, file)
	fields := true
	for _, field := range req.Fields {
		if !Fields[field] {
			fields = false
		}
	}
	bash := req.Tool == "Bash"
	shortcuts := bash && fields && !e.addedGates(file)
	if shortcuts {
		if name, ok := e.exemption(req, file); ok {
			return Result{Decision: Allow, Gates: []string{"exemption:" + name}, Programs: programs,
				Reason: fmt.Sprintf("this repository's own script in its exact form matches the exemption %q.", name)}
		}
		if !req.Background && e.standing(req.Command, file) {
			return Result{Decision: Allow, Gates: []string{"standing"}, Programs: programs,
				Reason: "this exact standing-tool or cloud-read form matches the policy."}
		}
		if e.confirmedLine(file.Stmts) {
			return Result{Decision: None, Gates: []string{"confirmed"}, Programs: programs}
		}
	}
	exempt := e.quiet(file)
	if shortcuts {
		for _, stmt := range file.Stmts {
			for _, part := range e.unconfirmed(stmt) {
				e.walk(part, exempt, false)
			}
		}
	} else {
		e.walk(file, exempt, false)
	}
	if len(e.found) == 0 {
		return Result{Decision: None, Programs: programs}
	}
	var seen []string
	var gates []string
	for _, f := range e.found {
		if !slices.Contains(seen, f.text) {
			seen = append(seen, f.text)
		}
		if !slices.Contains(gates, f.gate) {
			gates = append(gates, f.gate)
		}
	}
	lines := []string{""}
	for i, text := range seen {
		if i == 4 {
			lines = append(lines, fmt.Sprintf("- and %d more", len(seen)-4))
			break
		}
		lines = append(lines, "- "+text)
	}
	background := "no"
	if req.Background {
		background = "yes"
	}
	lines = append(lines, "Background: "+background+".")
	return Result{Decision: Ask, Reason: strings.Join(lines, "\n"), Gates: gates, Programs: programs}
}

// addedGates answers whether a call in a command line meets a command or variable gate that a user or repository
// policy added. Such a command never passes as exempt, standing, or confirmed, since an added gate only tightens.
func (e *engine) addedGates(file *syntax.File) bool {
	if len(e.p.Gates) == 0 && len(e.p.Variables) == 0 {
		return false
	}
	probe := &engine{p: e.p}
	syntax.Walk(file, func(node syntax.Node) bool {
		switch n := node.(type) {
		case *syntax.Assign:
			if n.Name != nil {
				probe.variable(n.Name.Value)
			}
		case *syntax.CallExpr:
			if start, how := probe.unwrap(n.Args, probe.variable); how == runs && start < len(n.Args) {
				words, plain := shell.Words(n.Args[start:])
				probe.gates(words, plain, "")
			}
		}
		return true
	})
	return len(probe.found) > 0
}

// Programs answers the command names a command line runs, past plain wrappers, each once, in order. A name that is
// not plain text shows as three dots.
func Programs(p *policy.Policy, file *syntax.File) []string {
	e := &engine{p: p}
	var out []string
	syntax.Walk(file, func(node syntax.Node) bool {
		call, ok := node.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		start, how := e.unwrap(call.Args, nil)
		if how != runs || start >= len(call.Args) {
			return true
		}
		name, ok := shell.Plain(call.Args[start], true)
		if ok {
			name = path.Base(name)
		} else {
			name = "..."
		}
		if !slices.Contains(out, name) && len(out) < 20 {
			out = append(out, name)
		}
		return true
	})
	return out
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	if line == "" {
		return "no message"
	}
	return line
}

// base answers the last part of a command word's path, lowercased.
func base(word string) string {
	if i := strings.LastIndex(word, "/"); i >= 0 {
		word = word[i+1:]
	}
	return strings.ToLower(word)
}
