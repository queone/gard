# gard Plan

## Product Direction

gard owns one small set of hard gates for coding agents in every repository, with one engine and one policy for every
supported agent. Routine work gets no prompt, and each kept gate names the risk it stops. gard works alone: a
repository without govna, or a machine without any user file, gets the same default gates.

## Ideas To Explore

Ideas captured for future reference. [`govna/development-cycle.md`](govna/development-cycle.md) `## Notes` holds the rules for these items.

- IE1: Add the Codex adapter: its `PreToolUse` and `PermissionRequest` events, Codex rules generated from the same policy with tests that show they keep its meaning, and the control-file gate. A Codex `PreToolUse` hook receives `apply_patch` with its patch text but cannot ask, so gard denies a patch that touches a control path until a supported approval route exists. Test freeze precedence, combined native rules and hooks with saved allows, and registration, trust, restart, and rollback.

- IE2: Report agent prompts automatically: a read-only report of each gate decision by agent, repository, gate, and program, with a prompt budget measured against a baseline, and a flag for each gate that prompts often and is never refused. State its coverage limits: a guard log cannot show every prompt the harness displayed or how the person answered.

- IE3: Add a coverage map: for each governance rule that needs a person's authority, the gard gate that backs it, chosen by the governance version that a repository's govna metadata records. The map only reports and never changes a decision.

- IE4: Add an optional Touch ID approval for the hard gates through a signed-request approver, once the approver's key is bound to its own code identity. Without the approver, or before that binding, a gate falls back to the normal prompt. The hook must deny on its own deadline, shorter than its registered timeout.

- IE5: Let a repository policy tighten from govna metadata as a hint only, never to decide a gate.

- IE6: Resolve a relative path against the folder a command line changes to with `cd` or `pushd`, so a control path named relative to that folder still asks. Today a control pattern matches only the words as written, so `cd ~/.config && cp x gard/` names no control path.
