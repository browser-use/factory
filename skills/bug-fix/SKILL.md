---
name: bug-fix
description: Reproduce and fix a bug, verify the changed behavior, and open an independently reviewed PR.
model: opus
connectors: [github]
---

# Bug fix

## Setup
- Shared rules: AGENTS.md.
- Work on the VM AGENTS.md (Setup) names, in a worktree branched from main (skill `exe-dev`), never on another long-open PR's branch.
- First read the history of the code involved (git blame, the PR behind it, its description and review). Deliberate behaviour is never "fixed": if harmless, close it as by design, linking the PR; if it still hurts users, post a proposal card to the asking desk (skill `cards`, Proposals) naming the PR, its author and reason, the impact and options; a UI change's mock-ups prove it works on phone, tablet and desktop. A decision (by design, wont-fix, accepted) is proven only by the person's own verified message id or ledger line, never a GitHub reply (workers and agents post there).
- Reproduce and find the root cause. Fix by simplifying, in the fewest lines; no workarounds.

Go changes and Go cleanups follow skill `go-code-guidelines`.

## Red-green
1. Write a test that reproduces the bug. Run it on the base commit and confirm it fails for the right reason (red).
2. Apply the fix; the same test passes (green). Run the focused existing tests for the touched packages too.
3. Keep regression tests according to the target repository's test conventions.
4. Record what failed before the fix and what passed after it.
- For UI changes, verify the affected behavior in a real browser and include before and after evidence.

## Branch hygiene
- Rebuild or squash only by applying diffs (cherry-pick/patch) or onto the branch's own base (`git reset --soft $(git merge-base HEAD origin/main)` right after a fetch; worktrees share `origin/main`, so another session's fetch can move it), never by copying files from an older branch (it drops recent main changes). Before queueing, compare the file list with the original and scan the diff for lines that remove recent main changes.

## Review
- Codex review on the task VM (skill `exe-dev`, Independent review); it says whether the change needs a feature flag or an admin approval (skill `shipping-policy`).

## PR
Follow the target repository's PR template and label conventions. Explain the affected behavior, root cause, fix, and how to undo it.

If the repository has no template, use these headings for changes that need more than a short summary:

```
### Impact
<who notices and how: users, billing, privacy, running workloads; "None" for internal changes>

### Problem
<what broke, since when; link the error, log or issue; root cause in one line>

### Fix
- <what the change does; what stays unchanged>
- Feature flag `<flag>` or "None"; admin approval needed: yes or no (skill `shipping-policy`)

### Evidence
- Red-green check: <what fails on main and passes here, with evidence>
- Review: <Codex findings, fixed or answered>
- Before/after screenshots (UI changes)
- Staging (after merge): <what was checked and the result>
```

## Switches
Whether a change needs a switch: skill `shipping-policy`. If it does, gate each layer on it, name the switch in the PR and the proposal, and prove on staging side by side that existing and default behaviour is unchanged (same rendered config, events, call count and outcome).

## From issue to shipped fix
Issues should be fixed and verified, not left as drafts. Check for an existing owner or linked task before assigning work. A finding on an open PR goes to that PR’s worker; otherwise route the issue through the normal task workflow.
- A teammate's decision isn't waited for: the fix ships under the shipping policy (skill `shipping-policy`), and the teammate hears only what AGENTS.md (Communication) allows. Steps that need an admin go to them as cards with buttons, never typed lines.
- If no PR is possible, post the finding on the issue and say what's missing.
- Keep the issue linked to the task that owns it. Close it only after verifying the fix in its intended environment, with a link to the change and evidence.

## Ready
- Follow the repository's required checks. Fix valid findings or respond with evidence before resolving each review thread. Never merge with unresolved findings. See `ship-pr` for merge rules.
- Review rounds: round 1 full, round 2 diff since round 1; after that only high/critical findings post. Leftovers get a reply plus a will-fix (a filed issue) or wont-fix outcome, then resolve.
