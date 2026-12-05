# gard Architecture

## Purpose

gard keeps a coding agent's consequential actions behind a person's prompt, in every repository, while routine work
runs without one. It enforces a small set of hard gates in the agent's own hook, because an agent treats written
rules as advice.

## System Summary

The agent harness sends gard one tool call as JSON before the call runs. gard answers deny while a freeze file
exists, ask for a call that reaches a hard gate, allow for an exempt or standing form, or nothing, which leaves the
call to the harness's own rules. It appends one line per decision to a local log.

## Current Platform

- Go

## Major Components

- `cmd/gard`: the command line: `hook claude`, `hook codex`, `rules codex`, `check`, `policy`, `help`, and
  `version`, with one help renderer
- `internal/claude`: the Claude Code `PreToolUse` and `SessionStart` adapter: input, freeze, the file-edit control
  gate, output, the session guidance, and the reason layout
- `internal/codex`: the Codex `SessionStart`, `PreToolUse`, and `PermissionRequest` adapter, the `apply_patch`
  control gate, and the session guidance
- `internal/gate`: the engine: gates, wrappers, confirmed reads, standing forms, and exemptions
- `internal/shell`: the pinned Bash parser, `mvdan.cc/sh/v3`, and the word helpers
- `internal/policy`: the built-in default policy and the user and repository layers
- `internal/logbook`: the local decision log and its key
- `internal/privacy`: the test that keeps private data out of tracked files

## Core Files

- `AGENTS.md`: base governance contract
- `plan.md`: prioritized roadmap and approved direction
- `history.md`: per-release record of product changes, decisions, and risks, written during Package
- `build.sh`: self-contained build / release-prep / release script (Bash 3.2+, no external tools)
- `govna/development-cycle.md`: workflow from roadmap through release
- `govna/ac-template.md`: acceptance-criteria template for new work
- `govna/build-release.md`: build, test, and release rules

## Data And Control Flow

1. Claude Code runs `gard hook claude` with the tool call on standard input.
2. gard checks the freeze path first; any entry there denies the call, whatever the policy says.
3. It reads the call, then merges the default, user, and repository policies; a policy it cannot use asks.
4. For a shell call, it parses the command line. Unless an added gate applies, an exempt form or a standing form is
   allowed, and a confirmed read-only line gets no decision. Every other line is walked: each simple command, past
   plain wrappers, is checked against the git, GitHub, release, cloud, and added gates, and each word against the
   control paths. A command that only reads a control path passes per chain part, while every earlier part leaves
   the shell unchanged. Before the walk, a folder pass gives each word the folders it can be read in, from the
   working folder through `cd`, `pushd`, and `popd`; a relative word also counts joined to each of them. The pass
   keeps the folder before a `cd` possible except on the right side of its `&&`, walks loop bodies until no new
   folder appears, and drops to the word as written past 8 folders or after a `cd` it cannot read. A value pass,
   built the same way, gives each argument the values the line gave each variable before it: literal assignments,
   `for` lists, with each path a glob in the list matches, and `$(pwd)` resolve; in a value, any other command
   substitution and an outside variable stand for unknown text, and arithmetic stands for a number. `read`,
   `declare`, `local`, `printf -v`, `mapfile`, and `getopts` leave a variable unresolved, and past 8 values a
   variable is unresolved too. A word that uses such a value, a brace, or a glob is checked as each text it expands
   to, and a glob as each path it matches in each folder; an unresolved value outside a read asks, and past 256
   texts or paths the word asks. A statement that only assigns names that change no later command, a `for` loop
   whose name is safe, and `mkdir` leave the shell unchanged for the read rule. A plain glob argument to a read, or
   a word whose resolved values are all known paths, counts as an operand when no text starts with `-`.
5. Each finding becomes one reason line, and the prompt shows them under the `gard:` tag. An added gate with
   `pass_last` makes no finding when the command's last word is a literal path that passes its `temp_file` check.
   For a Write, Edit, MultiEdit, or NotebookEdit call, gard checks the path it writes, as written and joined to the
   working folder, against the control paths, and asks when it names one or cannot be read.
6. gard checks the freeze again before an allow, writes its log line, and prints the answer.

Codex cannot show a prompt from a hook, so its gate has two halves. `gard rules codex` prints one native
`prefix_rule` per gate a prefix can express, and Codex prompts for a command that starts with one as spelled.
`gard hook codex` gives no decision for such a command, and denies every other gated spelling, shell write to a
control path, and `apply_patch` edit of a control path. A gate with `pass_last` has no rule, and its finding is never
native, so Codex denies each spelling that does not pass. Each finding records whether a rule covers its command, and
the rules and that check come from one list, so they cannot drift apart. At `PermissionRequest`, gard approves only
exempt forms, standing forms, confirmed reads, and non-release `build.sh` calls.

Codex loads its rules when a session starts, so the native check uses the rules each session loaded. At a
`SessionStart` from `startup`, gard compares the installed rules file with the current policy's rules and writes a
record under `codex-sessions` in its log folder: the rules when they match, or a stale mark. Other sources keep the
record. A missing, stale, or expired record leaves no rule native, so every gated command fails closed.

Every `SessionStart` answer, in both agents, carries a short guidance text in `additionalContext`, so the agent
learns how the gates work there; the Codex text says that only the person edits a control file.
Every `SessionStart` also checks project instruction sizes independently of rules freshness and the freeze.
For an absolute working folder, the adapter walks from the nearest `.git` ancestor (or file-system root) down
to that folder, selecting a non-empty `AGENTS.override.md` before `AGENTS.md` in each folder.
It opens selected files to verify readability and measures their byte sizes without loading their contents.
It reads the top-level `project_doc_max_bytes` before the first config table, using a small integer parser
and a default of 32768 when the config or key is missing. Unsupported syntax or unreadable files makes the
check unverified. Individual or combined sizes at 90 percent produce a warning; threshold arithmetic avoids
integer overflow. The warning names the measured files and sizes, the limit, and the unchecked profiles,
launch overrides, and Codex loading. The adapter joins it with any rules message in one `systemMessage`
and adds `size-warning` or `size-unverified` to the existing session log gates.

## AC Lifecycle Control Flow

The governed change path is `Draft → Audit → Refine → Implement → Ratify → Package`. Draft creates the AC; Audit, Refine, Implement, and Ratify are the four AC phases; Package is post-Ratify release preparation and is not a fifth phase.

Integrated audit adoption is the only command-mediated phase exception. It can advance one emitted adoption AC through immediate Audit and no-edit Refine, but it cannot enter Implement. Every unpackaged AC with implementation in the unreleased state enters the pending release batch, including work awaiting Ratify. A private pre-Implement calculation prevents that complete batch from growing beyond one 80-byte prefix-plus-summary message. Package requires every member to be Ratified, rejects excluded implemented work, and rechecks the complete batch before prep. A named request such as `Package AC<N>+AC<M>` establishes a fitting multi-AC batch; a standalone Package alias reuses the complete batch already established in the active session.

## Architecture Notes

- Trust boundary: the policy layers widen only from the user level. A repository policy travels with a clone that
  an agent can edit, so it can only add gates; every exemption and standing tool lives in the user policy.
- The default policy names no user, repository, or machine, so the public repository stays generic.
- gard reads no govna file to decide a gate, and works the same with govna absent, present, or unreadable.
- Fail closed: an unusable policy, unreadable input, a parse failure, or an unknown syntax form asks; a freeze
  error denies. Claude Code's `onFailure: "block"` covers a gard that cannot run.
- The parser is a pinned Go dependency, so a parser upgrade is a reviewed change with the decision table as its test.
- An exemption checks each argument on its own; the exempted script checks how its arguments relate.
- The log is local and hashes commands under a local key by default; gard has no network code.

## Authorization Principles

gard aims at these principles. Each open gap is planned work in `plan.md`; once a gap closes, its design moves into
the sections above and leaves this list.

- Agents may run authorized, low-risk actions on their own; risk counts scope, reversibility, privilege, data
  sensitivity, and external impact, not only read or write.
- High-risk actions need explicit approval unless the Director's policy grants them in advance.
- Authorization enforces least privilege, narrow scope, time limits, auditability, and revocability.
- Prohibited actions are denied; unauthorized actions, and actions of uncertain scope or impact, escalate before
  they run. A command the Director is said to have issued confers no authorization by itself.

| Principle | How gard meets it today | Open gap |
|---|---|---|
| Low-risk work runs on its own; risk is weighed on several axes | A call that meets no gate gets no decision, so the harness decides. Gates are fixed categories: pushes and releases (external impact), branch and stash deletion (reversibility), cloud calls and secret reads (privilege, sensitivity), and agents' own control files (privilege). | No per-action risk weighing; read or write still drives control paths. Risky actions outside the gates, such as removing ordinary files, a `curl` POST, or a package install, fall to the harness. |
| High-risk actions need approval unless policy grants them | Every gate asks in Claude Code; in Codex a plain spelling gets Codex's prompt and any other spelling is denied. Grants live only in the user policy: exact exemption forms, standing tools, and confirmed reads. A repository policy only adds gates. | Covers only the gate list. |
| Least privilege, narrow scope, time limits, auditability, revocability | An exemption binds one checkout by `origin`, its root, one script, exact argument forms, and a background rule. A policy edit applies on the next call, the freeze stops every call, and stale Codex rules fail closed. Each decision is logged locally. | A standing grant passes a whole tool unless a word names a sensitive path. No grant expires. The log holds gard's decision, not the person's answer. A harness's own "always allow" rules persist outside gard. |
| Prohibited actions are denied | The freeze denies every call; Codex denies what it cannot prompt for. | A policy cannot mark a gate as denied; in Claude Code, gard only asks. |
| Unauthorized or uncertain actions escalate | Unreadable words, unknown syntax, parser failures, unclear wrappers, and unusable policies ask, or deny in Codex. | After a `cd` gard cannot read, a relative path is checked as written only, and a read after quiet commands passes. |
| A Director-issued command is not authorization | gard sees only the command, never the conversation, so a claimed approval counts for nothing. | A release exemption trusts the agent to send the release only after the Director's keyword; gard cannot check that the keyword was sent. |

## Conventions

- update this document when architecture or major workflow changes materially
- keep implementation detail in code and stable architecture here
