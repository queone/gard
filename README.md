# gard

gard guards a coding agent's tool calls with a small set of hard gates.
It runs as Claude Code's `PreToolUse` hook, and as Codex's `PreToolUse` and `PermissionRequest` hooks.
It denies every tool call while a freeze file exists.
It sends each hard-gated shell command to your permission prompt, and it leaves every other call to the agent's own
rules.

## Why

An agent treats written rules as advice, and a rule added after a miss can be broken again within days.
A hook that refuses holds.
gard keeps that hook small: a few gates that always reach a person, and no prompt for routine work, because a gate
that prompts all day trains a reflex yes.

## Hard gates

The built-in default policy holds these gates:

- **Freeze**: while any entry exists at `~/.local/state/agents/freeze`, every tool call is denied.
  Clear it from a terminal.
- **Git writes**: `commit`, `push`, `tag`, `reset`, and the other subcommands that change a repository, after any
  global options; `stash drop` and `stash clear`; branch deletion; and remote changes.
- **GitHub writes**: the `gh` actions that write, such as `pr create` or `release create`, and every `gh api` call
  other than one plain `GET` of one REST path.
- **Release**: a path that ends in `build.sh`, run directly or through `bash` or `sh`, with a version first argument.
- **Cloud**: an `aws` or `az` call other than a read with literal options.
  A read that reveals a secret or writes a file still asks.
- **Control paths**: a word that names an agent control file, such as a Claude settings or hooks file, the freeze
  folder, or a gard policy, outside a command that only reads it.
  Control files include every instruction file an agent loads: `AGENTS.md`, `AGENTS.override.md`, `CLAUDE.md`,
  `CLAUDE.local.md`, the `rules`, `agents`, `skills`, `commands`, and `output-styles` folders under `.claude` or the
  Claude config folder, Codex skills under `.agents/skills` or `/etc/codex/skills`, and Codex's `prompts` and `agents`
  folders. A name that continues past `.md`, such as `AGENTS.md.tmpl`, is not one.
  When `CODEX_HOME` or `CLAUDE_CONFIG_DIR` moves an agent's home, the same files under it count too.
  Each part of a `;`, `&&`, or `||` chain counts on its own while no earlier part can change what a command
  does, so `cat AGENTS.md && git status` reads, but `alias cat=sd; cat AGENTS.md` asks.
  A `mkdir`, a statement that only assigns a variable, or a `for` loop changes nothing for this rule, so
  `mkdir -p /tmp/x && cat AGENTS.md` and `for f in *.md; do wc -l "$f"; done` read; an assignment or loop name
  that is a shell setting such as `PATH`, `IFS`, `CDPATH`, `HOME`, or `LD_*`, a name already in gard's
  environment, or a name a policy gates still counts.
  The gard policy paths include the folder of the user policy gard loads, wherever `XDG_CONFIG_HOME` points.
  A relative word also counts in each folder the command can run in: the working folder, as changed by `cd`,
  `pushd`, and `popd`, so `cd ~/.config && cp x gard/` asks. A `cd` may fail, so the folder before it stays
  possible, except on the right side of its `&&`. A `cd` alone no longer asks; the writes after it do.
  A read with a plain glob argument, such as `wc -l *.md`, still counts as a read when gard knows the folder and
  no match starts with `-`.
  A word built from pieces counts as each text it can expand to: braces, the values a variable got earlier in the
  same command line, and a glob matched against the files in each folder, so `C=AGENTS; cat > $C.md`,
  `cp x {AGENTS,x}.md`, and `cp x A*S.md` ask. In a value, a command substitution other than `$(pwd)` and an
  outside variable stand for unknown text, a glob in a `for` list holds each path it matches, and arithmetic
  stands for a number, so `C=$(cat list); cp x "$C"` passes and `C=$(cat list); cp x "$C/AGENTS.md"` asks. A variable set by `read`, `declare`, `local`, `printf -v`,
  `mapfile`, or `getopts`, or given more than 8 values, asks where it is used outside a read.
  A word that expands to more than 256 texts or paths asks.
- **Unreadable commands**: a command word that is not plain text, a syntax form gard does not know, or a command
  the parser rejects.
  So does a wrapper word or a `git` action that is not plain text, such as `timeout "$T" git push`, and
  `env -S`.

gard looks through plain wrappers such as `timeout`, `env`, and `nohup`, and checks every part of a chain, pipe,
substitution, subshell, and loop.
It treats a few read-only forms as confirmed, such as `git tag -l`, `git config --get KEY`, `go version`, and
`gh run view`.

A script or an interpreter can still run a gated action that gard never sees.
A variable from outside the command line, such as an inherited one, is checked as written.
A file that an instruction file imports, such as `@docs/x.md` in a `CLAUDE.md`, or that a protected name links to,
is not a control path.
A relative path or glob is checked as written only after a `cd` that gard cannot read, such as `cd "$DIR"` or `cd -`.
gard does not follow `CDPATH` or symlinks, and checks a function body where it is declared, not where a later `cd`
calls it.
gard narrows what an agent does by accident; it is not a sandbox.

## Install

```sh
go install github.com/queone/gard/cmd/gard@latest
gard version
```

gard reads commands with its own pinned shell parser, so it needs no other program.

## Register with Claude Code

Merge [`examples/claude-settings.json`](examples/claude-settings.json) into your Claude Code user settings, and set
the hook command to the path of your `gard` binary.
The `PreToolUse` entry registers gard for every tool with `timeout` 10 and `onFailure` `"block"`, so Claude Code
blocks a call when gard cannot start, times out, or prints invalid output.
gard asks for a Write, Edit, MultiEdit, or NotebookEdit call whose path names a control file, and for one whose path
it cannot read.
The `SessionStart` entry, with `timeout` 10 and no `onFailure`, gives each session a short note on how the gates
work; a failure there blocks nothing.
Its `permissions.ask` entries keep Claude Code's own prompt on edits of the main control files as well.

Restart Claude Code, then check one gated and one ordinary command:

```sh
gard check -- git push
gard check -- ls -la
```

## Policies

gard merges up to three policy files, all in the schema `gard-policy-v1`:

1. The default policy, built into the binary, holds the gates above and no grant for any user.
2. The user policy, `$XDG_CONFIG_HOME/gard/policy.json` or `~/.config/gard/policy.json`, is optional.
   It may add standing tools, confirmed read forms, gates, control patterns, log settings, and exemptions.
   Its `confirmed.families` list turns on read families that the default leaves off, such as `curl-read` for a
   plain `https` curl read; an unknown family makes the policy unusable.
   [`examples/user-policy.json`](examples/user-policy.json) shows each part.
3. The repository policy, `.gard/policy.json` at a repository's root, is optional and can only add gates:
   command prefixes, variable-name prefixes, and control patterns.

A user or repository policy that is unreadable, invalid, or of an unknown schema makes every call ask, and the
reason names the file.
`gard policy -d DIR` prints the merged policy for a folder.

An exemption lets one script of one repository run without a prompt, in exact forms only.
It names the repository by a pattern for its `origin` URL, the script's path, each argument's accepted form, and
whether the call runs in the background.
The working folder must be the repository's root, the script and every folder on its path must not be symlinks,
and the command must carry no other word, wrapper, variable, redirect, or chain.
The origin check identifies a checkout; it does not authenticate one, since an agent can edit `.git/config`.

A standing tool runs without a prompt unless a word names a control path.
A gate that the user or repository policy adds applies before any exempt, standing, or confirmed form passes.
A gate may take `pass_last` with one `temp_file` check: the gate then lets a call through when its last word is a
literal path that passes the check, such as a fresh scratch folder.
For example, `{"words": ["govna", "render"], "pass_last": {"temp_file": {"roots": ["/private/tmp"],
"may_be_missing": true}}}` asks for `govna render .` but not for `govna render /private/tmp/x`.
A variable that holds the path does not pass; create the folder in one call, then name its literal path.
A gate with `pass_last` has no Codex rule, so Codex denies each call that does not pass.
An older gard rejects a policy with `pass_last` and asks on every call, so update gard on each machine first.

## Decision log

gard appends one JSON line per decision to `$XDG_STATE_HOME/gard/decisions.jsonl`, or
`~/.local/state/gard/decisions.jsonl`, and keeps the newest 10,000 lines.
A line holds the time, agent, event, tool, repository root, decision, gates, and program names.
By default the command shows only as an HMAC-SHA256 digest under a local key, `log.key`, beside the log.
Set `"log": {"command": "full"}` or `"none"` in the user policy to change that.
An `ask` line records that gard asked, never how you answered.
A failed write never changes a decision.
gard makes no network call and sends no telemetry.

## Privacy

This repository holds only generic code, a generic default policy, and placeholder test data.
A test fails on a home path with a user folder, an email address outside the example domains, a cloud account id in
an ARN, a GitHub owner other than the module's, and each word of an optional private word list,
`$XDG_CONFIG_HOME/gard/private-words.txt`, one word per line.
`./build.sh` and release validation run it before any tag or push.

## Register with Codex

A Codex hook cannot show a prompt, so gard guards Codex in two parts:

- Codex's native rules prompt for each hard-gated command in its plain spelling, such as `git push`.
  `gard rules codex` prints those rules from the default and user policies; save its output as
  `$CODEX_HOME/rules/gard.rules` (`~/.codex/rules/gard.rules` without `CODEX_HOME`), and print it again after each
  change of the user policy.
- gard's hook denies every hard-gated command spelled so that no rule matches it, such as `env git push` or
  `git -C x push`, every shell write to a control path, and every `apply_patch` edit that touches a control path.
  The reason says how to spell the command so Codex's own prompt applies.
  Codex makes no control-file edit; you make those edits yourself.
- At every `SessionStart`, gard adds a short note to the session's context on how the gates work in Codex.

Codex loads its rules when a session starts, so gard records the rules each session loaded.
At a `SessionStart` from `startup`, gard compares the rules file with the current policy's rules, ignoring comment
lines, and keeps a record in `codex-sessions` under its log folder; a mismatch shows a message that names the fix.
A resumed, cleared, or compacted session keeps the record it has.
In a session whose record is missing, stale, or older than 30 days, gard denies every hard-gated command, and the
reason says to regenerate the rules and start a new Codex session rather than resume one.
Register the `SessionStart` hook too: without it, no session has a record.

At every `SessionStart`, gard also warns when selected project instruction files reach 90 percent of the size
limit, individually or together. From the nearest ancestor with a `.git` entry down to the session's working
folder, each folder contributes its non-empty `AGENTS.override.md`, or otherwise its non-empty `AGENTS.md`.
Without a `.git` entry, the search starts at the file-system root. An empty or relative working folder skips
the size check. A freeze does not suppress this check.
The limit comes from top-level `project_doc_max_bytes` before the first table in `$CODEX_HOME/config.toml`
(`~/.codex/config.toml` by default); a missing file or key means 32768 bytes.
The simple parser accepts positive decimal integers with `_` separators and hexadecimal, octal, or binary
prefixes; it adds no TOML dependency. Unsupported values and unreadable config or instruction files produce
an unverified message with the reason. Comments and multiline string contents do not count as settings.
Warnings name the selected files, their byte sizes, the combined size when applicable, and the limit.
Profiles, launch overrides, Codex's own loading, user-level instructions, fallback file names, and configured
repository-root markers are outside this check. Size and rules messages share one `systemMessage`.
The session log adds `size-warning` or `size-unverified` when applicable.
The previous guard's `SessionStart` entry is no longer needed once this version of gard is installed and registered.

When Codex asks to run a command outside its sandbox, gard approves an exempt form, a standing form, a confirmed
read, and a `build.sh` call that is not a release, and leaves every other request to Codex.
An exempt form accepts Codex's `sandbox_permissions` and `justification` fields only when its `codex` object names
them.
A repository policy gate has no native rule, so Codex denies its command.

Merge [`examples/codex-hooks.json`](examples/codex-hooks.json) into Codex's `hooks.json`, set the hook command to the
path of your `gard` binary, and restart Codex. The entries cover `SessionStart`, `PreToolUse`, and
`PermissionRequest`.

## Rollback

To stop using gard, remove its entry from the `PreToolUse` hooks in your Claude Code settings, or point the entry
back at your previous guard, and restart Claude Code.
For Codex, do the same in `hooks.json`, remove the rules file that `gard rules codex` printed, and restart Codex.
Removing gard's files is optional: without the hook entry, nothing runs them.

## Governance

Govna makes recurring programming ceremonies more effective and efficient by keeping settled intent, authority, scope, and proof reusable across phases and sessions. It automates deterministic mechanics while leaving decision-bearing choices and every gate with the Director.

[`AGENTS.md`](AGENTS.md) states the working rules for human Directors and agent Operators.

## AC Workflow

An acceptance-criteria document defines one bounded change, its scope, and its tests. The short label AC refers both to that document and to the change it tracks.

Use `Draft → Audit → Refine → Implement → Ratify → Package` for an active AC. Draft writes the document. Audit challenges it without edits. Refine resolves findings in the document. Implement makes and verifies the settled change. Ratify performs final acceptance review. Package prepares the accepted change for release. Lowercase phase names and `package`, `pack`, or `prep` carry the same workflow meanings. Ordinary coding phrases such as `build`, `prepare the build`, and `package the binary` do not advance the workflow.

An explicit agent-mediated request to run `govna audit` also authorizes immediate Audit and Refine for one emitted or reused adoption AC. The executable performs only deterministic comparison and emission. The Operator pauses for every blocker, resumes Refine after each blocker is resolved, runs Pre-Implementation Verification, and stops before Implement. A clean result, a check-mode result, or a pre-emission failure enters no AC phase. A correction to the immutable AC requires a new audit emission.

Audit, Refine, Implement, and Ratify target one eligible AC. The pending release batch contains every unpackaged AC whose implementation is present, including work still awaiting Ratify. Before another AC enters Implement, the Operator privately checks that the projected plus-joined references and a brief result summary can fit one 80-byte message; that calculation does not start Package. Package requires every pending member to be Ratified and targets the complete batch. Use `Package AC<N>+AC<M>` to establish a fitting multi-AC batch. Use standalone `Package`, `package`, `pack`, or `prep` after a complete batch is known. Prep rejects an oversized batch, a partial batch, and a smaller batch that would leave implemented work outside the release.
