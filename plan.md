# gard Plan

## Product Direction

gard owns one small set of hard gates for coding agents in every repository, with one engine and one policy for every
supported agent. Routine work gets no prompt, and each kept gate names the risk it stops. gard works alone: a
repository without govna, or a machine without any user file, gets the same default gates.

A gate's value is measured by whether it stops unwanted actions. Approval fatigue is a risk too: hundreds of
approvals in a row train a reflex yes. Few refusals show little filtering, not that a gate lacks value. The gates
answer a 2026-11-27 session that crossed a direct stop; the freeze answers that case without a prompt.

## Ideas To Explore

Ideas captured for future reference. [`govna/development-cycle.md`](govna/development-cycle.md) `## Notes` holds the rules for these items.

- IE11: Retire the previous Claude Code and Codex guards' user-level hooks, rules, and files through the user's config sync tool once gard gives the size warning, and record each step in the user-level status records that hold the recovery steps. Keep the previous shared policy file until its last reader switches.

- IE9: Review the user policy's standing grants: confirm the read forms of each standing tool that pass without a prompt, and narrow a grant to them where the tool's writes should prompt.

- IE10: Let a repository gate match a script run through a listed shell, such as `bash tools/run.sh`, and a command past its global options, such as `go -C dir test`, as the release gate does, so a repository can move its own validation gates into `.gard/policy.json`.

- IE12: Let a user or repository policy mark a gate as denied, so a prohibited command is refused in Claude Code instead of asked; a repository may use it, since a deny only tightens.

- IE13: Give exemptions, standing grants, and confirmed forms an optional expiry date, after which a grant stops matching; `gard policy` shows each expiry, and the decision log names an expired grant.

- IE14: Make each prompt reason lead with the concern: the action class in capitals, such as READ, WRITE, PUSH, RELEASE, or DELETE, then the target and the risk, so the person can answer at a glance. Test whether Claude Code and Codex render color in a hook's reason before using any; keep plain text where they do not. Where a narrower spelling or an exempt form would pass, name it, so a No can redirect the agent.

- IE15: Learn from repeated approvals: when the harness shows that an asked call then ran, such as a `PostToolUse` event for the same call, record the approval, and let `gard` propose a narrow policy entry for a command the person approved many times. The person applies each proposal; gard never changes a policy itself. Weigh approval fatigue against each proposal.

- IE16: Protect the files an instruction file imports, such as `@docs/x.md` in `CLAUDE.md`, recursively, and the ordinary files a protected name links to. gard would read the loaded instruction files to find them, so weigh the cost on every call against the risk, which covers only imports and links the person set up.

- IE2: Report agent prompts automatically: a read-only report of each gate decision by agent, repository, gate, and program, with a prompt budget measured against a baseline, and a flag for each gate that prompts often and is never refused. State its coverage limits: a guard log cannot show every prompt the harness displayed or how the person answered. Baseline: a 2026-12-03 tally counted 720 Claude Code prompts in five days, 43 per 100 shell calls, against 0.1 in the 31 days before; the person approved all 651 guard and hook prompts, and more than half came from repositories the rules were not written for. Sources: gard's decision log, Claude Code's hook records, a Claude Code permission-dialog hook if one can log each shown prompt and its answer, and Codex's approval logs, with the previous Codex guard's candidate-prompt log as Codex's baseline. An agent never sees whether a hook prompted or how the person answered, so a rule that asks an agent to report redundant prompts cannot work; once the report runs, propose retiring such rules.

- IE3: Add a coverage map: for each governance rule that needs a person's authority, the gard gate that backs it, chosen by the governance version that a repository's govna metadata records. The map only reports and never changes a decision.

- IE4: Add an optional Touch ID approval for the hard gates through a signed-request approver, once the approver's key is bound to its own code identity. Without the approver, or before that binding, a gate falls back to the normal prompt. The hook must deny on its own deadline, shorter than its registered timeout. Requirements: find which harness events can establish genuine user authorization without trusting agent-written files or agent claims; bind each approval to its scope, lifetime, and an audit record, and reject forgery, replay, and use after revocation; assess documented SDK user-intent mechanisms apart from shell hooks; propose custom machinery only for a demonstrated native gap. The agent is a conduit to the person's trust, not a trusted operator: policy approves routine work in advance, and the person's presence confirms each consequential action, so reads, builds, and work a policy already permits never go through Touch ID. Weigh the fixed-runner exemptions, which trust the agent to enforce a release keyword, against a Touch ID gate once one exists.

- IE5: Let a repository policy tighten from govna metadata as a hint only, never to decide a gate.
