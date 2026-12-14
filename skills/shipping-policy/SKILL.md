---
name: shipping-policy
description: Review, test, and approve changes before shipping them to production.
model: inherit
connectors: []
---

# Shipping policy

- Have someone other than the author review every change, and test it in staging before deploying to production.
- Put risky behavior changes behind a feature flag. Roll them out in stages and check for regressions before expanding access.
- Record an administrator's approval on the change card before shipping changes that loosen security, privacy, or billing controls, or that involve infrastructure, secrets, money, or data deletion.
