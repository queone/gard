# gard History

One section per release, newest first: what the release added, changed, removed, or deferred in the product, its design, and its code, and why. Governance, toolchain, and release mechanics stay in `CHANGELOG.md` and git. Settled design is in `arch.md`. Search it to learn why a release changed the product.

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
