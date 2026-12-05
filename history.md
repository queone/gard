# gard History

One section per release, newest first: what the release added, changed, removed, or deferred in the product, its design, and its code, and why. Governance, toolchain, and release mechanics stay in `CHANGELOG.md` and git. Settled design is in `arch.md`. Search it to learn why a release changed the product.

## v0.5.0

Added:
- Every instruction file each agent loads is a control path: `AGENTS.md`, `AGENTS.override.md`, `CLAUDE.md`,
  `CLAUDE.local.md`, and the rules, skills, agents, commands, prompts, and output-styles folders.
- The Codex and Claude homes count wherever `CODEX_HOME` and `CLAUDE_CONFIG_DIR` point.
- gard asks before a Claude Write, Edit, MultiEdit, or NotebookEdit call that writes a control path.
- At every `SessionStart`, gard gives the agent short guidance on the files it protects, as model context.
- gard checks each text a word can expand to: braces, values set earlier in the line, and globs matched per folder.
- A word past 256 texts or paths asks.
- A value from `read`, `declare`, `local`, `printf -v`, `mapfile`, or `getopts`, or past 8 values, asks outside a read.
- An added gate can take `pass_last` with a `temp_file` check, so a literal temporary target passes.
  Such a gate gets no Codex rule.

Changed:
- A name followed by a letter, digit, `.`, `_`, or `-`, such as `AGENTS.md.tmpl`, is no longer a control path.
- `mkdir`, an assignment to a safe name, and a `for` loop with a safe name no longer make a later read ask.
- A read with a glob argument, or with a resolved variable, counts as a read when no value starts with `-`.
- In a value, a command substitution other than `$(pwd)` and an outside variable stand for unknown text.
  Arithmetic stands for a number.
- A glob that ends in `/` matches folders only.

Deferred:
- Files that an instruction file imports or links to stay unprotected; the cost of reading them on each call is unclear.

Decisions:
- The Director chose unknown text for substitutions over asking, since asking added 966 prompts in a replay.
- The start of an instruction-file name stays unanchored, so `answer-claude.md` still asks.
- `pass_last` accepts only a literal path; a variable never passes.

Risks:
- `C=$(echo AGENTS); cp x "$C.md"` gets no decision, as an outside variable does.
- About 190 replayed calls still ask for unresolved values, mostly `while read` loops and long `for` lists.
- A glob sees only files that exist when gard decides.

## v0.4.0

Added:
- At every Codex `SessionStart`, gard warns when the project instruction files Codex would load
  reach 90 percent of `project_doc_max_bytes`, one file alone or all together.
- From the repository root down to the working folder, each folder counts its non-empty `AGENTS.override.md`,
  or else its non-empty `AGENTS.md`.
- The limit comes from the top-level `project_doc_max_bytes` in `$CODEX_HOME/config.toml`, or 32768.
- A limit gard cannot read, or an unreadable file, gives a message that the check is unverified.
- The session log adds gate `size-warning` or `size-unverified`.

Changed:
- The previous Codex guard's `SessionStart` entry is no longer needed.

Decisions:
- The Director reopened the v0.2.0 decision that kept the size warning with the previous Codex guard.
- gard reads only top-level `key = value` lines of `config.toml` and adds no TOML library.
- gard checks the combined size too, since Codex may count the files against one limit.

Risks:
- Profiles, launch overrides, fallback file names, and root markers set in Codex's config are not checked.

## v0.3.0

Added:
- At a Codex `SessionStart` from `startup`, gard records the rules the session loaded,
  so its native check uses them instead of the current policy's rules.
- gard compares `$CODEX_HOME/rules/gard.rules` with the current rules, ignoring comment lines,
  and shows a message naming the fix when they differ.
- In a Codex session without a current record, gard denies every hard-gated command,
  and the reason says to start a new session.
- Session records live in `codex-sessions` under gard's log folder, with mode 0600, and expire after 30 days.
- `examples/codex-hooks.json` registers `SessionStart`.
- gard tracks the folders a command can run in, from the working folder through `cd`, `pushd`, and `popd`,
  and checks each relative word in each of them.

Changed:
- A `cd`, `pushd`, or `popd` into a control folder no longer asks by itself; the writes after it do.
- `pushd` and `popd` count as commands that change nothing else, so reads after them stay reads.
- The session-record folder is a control path, so no agent writes a record.

Decisions:
- Only a `startup` writes a record, since Codex loads rules when its process starts;
  a resume, clear, or compact keeps the record.
- A session without a current record fails closed rather than trusting the current rules.
- gard starts from the request's working folder, so a write relative to the session's own folder counts.
- After a `cd` gard cannot read, words are checked as written only.
- After `cd X;`, both folders stay possible; only the right side of `&&` uses the new folder alone.
- A loop body is walked again until no new folder appears; past 8 folders, the folder is unknown.
- The Director accepted the replay differences against v0.2.0.

Risks:
- The standing-tool check does not join relative words to the working folder.
- A folder name that resembles a control path can cause a false prompt, such as a scratch copy of Codex's layout.
- gard does not follow `CDPATH`, symlinks, or a function called after a later `cd`.

## v0.2.0

Added:
- `gard hook codex` answers the Codex `PreToolUse` and `PermissionRequest` hooks.
- A Codex hook cannot prompt, so gard leaves a gated command in its plain spelling to a Codex prompt rule,
  and denies every other spelling.
- `gard rules codex` prints Codex prefix rules that prompt for each gate a prefix can express.
- Each rule names its command bare and in `/usr/bin`, `/bin`, `/usr/local/bin`, and `/opt/homebrew/bin`.
- gard denies an `apply_patch` edit that touches a control path, or one it cannot read.
- On `PermissionRequest`, gard approves only an exempt form, a standing form, a confirmed read,
  or a `build.sh` call that is not a release.
- An exemption form may carry a `codex` object that names its accepted `sandbox_permissions` and `justification`.
- A user policy's `confirmed.families` list turns on read families that the default leaves off, such as `curl-read`.
- `nl` counts as a command that only reads.
- gard logs each Codex decision with agent `codex` and its event.

Changed:
- A read of a control path counts per part of a `;`, `&&`, or `||` chain,
  while every earlier part leaves the shell unchanged; Claude Code calls get this too.

Decisions:
- In Codex, gard denies a shell command that writes a control path, since the hook cannot ask.
- The session-start size warning stays with the previous Codex guard.
- The `codex` object stays inside `gard-policy-v1`, so every current policy stays valid.
- `gard rules codex` reads only the default and user policies, since the rules file is user-level.
- `curl-read` stays off in the default policy; the user policy turns it on.
- The Director accepted the replay differences against the previous Codex guard and Claude Code guard.

Deferred:
- Resolving a relative path after `cd` waits for a later release.

Risks:
- Codex denies a repository-policy gate in every spelling, since no generated rule covers it.
- Codex now denies `python3 -c` reads, reads after an unknown command, and `$HOME`-expanded control paths.
- A chain that reads a control path and then runs other quiet commands no longer asks in Claude Code.

## v0.1.0

Added:
- `gard hook claude` runs as the Claude Code `PreToolUse` hook for every tool,
  and acts on `Bash` and `Monitor` calls.
- Any entry at the freeze path denies every tool call; gard checks the freeze first and again before each allow.
- gard asks for git and GitHub writes, a release, cloud calls other than reads, and words that name control paths.
- A command word, wrapper word, or `git` action that is not plain text asks, since gard cannot tell what runs.
- gard parses commands with `mvdan.cc/sh/v3` at v3.15.0, so it needs no `shfmt` binary.
- Policy schema `gard-policy-v1` has three layers: a built-in default, an optional user policy,
  and an optional repository policy.
- A repository policy only adds gates; a user or repository gate applies before any exemption,
  standing form, or confirmed form.
- An exemption allows one repository script in exact forms, at the root of a checkout whose `origin` matches.
- An unusable user or repository policy makes every call ask, and the reason names the file.
- gard writes one local log line per decision, with an HMAC-SHA256 command digest by default.
- gard makes no network call; a test fails when the binary depends on a `net` package.
- A privacy test fails on home paths, outside email addresses, cloud account ids, other GitHub owners,
  and private words.
- `gard check` prints the decision for one command; `gard policy` prints the merged policy for a folder.

Decisions:
- Generic gates live in the default policy; standing tools and exemptions live only in the user policy.
- gard never reads the previous guards' policy file.
- An exemption checks each argument on its own; the exempted script checks how its arguments relate.
- gard's own policy locations are control paths, including the folder of the loaded user policy.
- The privacy test skips the GitHub-owner check in `go.sum`, since that file names dependency owners.
- An exemption script matches only as written relative to the repository root, with or without `./`.
- gard asks where the previous guard gave no decision for an unreadable wrapper or `git` action.
- No install command: the user registers gard in Claude Code settings.
- The license is MIT, held by The gard authors.

Deferred:
- The Codex adapter, its rules, and its control-file gate wait for a later release.
- The prompt report, the optional Touch ID approval, and the govna metadata hint wait for later releases.
- Resolving a relative path after `cd` waits for a later release.

Risks:
- A script or an interpreter can run a gated action that gard never sees.
- A control path named relative to a folder the command line changes to is not caught.
- The release-runner exemption no longer checks the message against the release batch.
- The privacy test cannot find names or hostnames until the user creates a private word list.
