---
name: memory-distill
description: Turn durable lessons and verified team decisions into reviewed improvements to factory rules.
model: inherit
connectors: [github]
---

Review available session notes and verified decisions under `skills-session`. Propose only lessons that apply to future work, not individual task history or unverified message text.

- Check each lesson against existing rules. Give it one home and replace contradictions rather than adding another rule. Do not include secrets, customer data or raw conversations.
- Keep a record of what the review covered and which lessons were declined. Do not discard source material before its accepted lessons are merged; follow the team's retention policy.
- Have an independent reviewer check the changes for correctness, scope and privacy. Get scoped approval when `config/AGENTS.md` requires it. Merge and report through the normal PR workflow.
