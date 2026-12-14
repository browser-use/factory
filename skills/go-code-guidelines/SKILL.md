---
name: go-code-guidelines
description: General guidelines for writing, changing and cleaning up Go code in the product repo. Covers no-behaviour-change proofs, dead code, structure, idiom, linters, performance, external contracts, customer guarantees, capacity limits, build and testing. Use for any non-trivial Go change, refactor or cleanup.
model: opus
connectors: [github]
---

# Go code guidelines

A Go change is finished when behaviour, latency and billing are unchanged except where the change intends otherwise, and the module test and lint scripts pass. Legacy code is maintenance-only (see AGENTS.md); these guidelines cover the Go modules.

## 1. Prove "no behaviour change" claims

- When a change claims to preserve behaviour (refactor, consolidation, dependency or hot-path swap) and tests don't cover the affected outputs, diff old against new on real and fuzzed inputs before merging (`go test -fuzz` against a copy of the old implementation works well); equal values and equal accept/reject decisions are the bar. Such harnesses are temporary (section 11).
- Features and bug fixes change behaviour on purpose; they need tests of the new behaviour.

## 2. Delete before restructuring

- Remove dead code, unused exports and single-caller wrappers before reorganising what remains.
- Remove a compatibility shim only when no supported caller needs it, legacy customers and previous billing paths included; retiring a supported interface is an intentional behaviour change.
- Find dead code with tools, then confirm by reading:
  - `deadcode -test ./...` (`golang.org/x/tools/cmd/deadcode`), in each module, lists functions unreachable from any `main` or test; it sees only the current build configuration, so check build tags, interface satisfaction and `go:linkname` first.
  - The lint config's `unused` linter finds unused identifiers; `unparam` finds parameters and results that never vary.
  - Before deleting exported names, JSON files or routes, grep the whole repo (frontend, workflows, SQL, tools); tools miss reflection, `init` registration and HTTP route tables.

## 3. Structure

- One package per domain; merge sibling packages that serve one purpose under a common parent.
- One source of truth per fact: a list of models, providers, limits or prices lives in one data file and the rest derives from it. Policy decisions are small named lists there, not inferred rules.
- Copies of a source file elsewhere in the repo need a committed check that fails when they go stale.
- Generated Go files carry the `// Code generated ... DO NOT EDIT.` header, which the formatter and linters skip. Never hand-edit them: regenerate with the repo's generate script.
- Every Go project with a database uses versioned migrations and generated queries.

## 4. Idiom

- Use typed values over stringly typed maps, and error types over string matching. Use named constants for domain values.
- Split a function only where it reads better; restructure on cognitive complexity above about 100 (`gocognit -over 100 ./...`), not line count.
- Comments are one or two lines and explain constraints, never history.

## 5. Linters and formatting

- Run the repo's lint script for every module; it also checks formatting and runs the repository guards.
- Format with the repo's format script (`--write`; `--check` only reports).
- The style linters apply only to the paths the lint config lists. When you clean an area, add it there.
- Test files are not linted. Fix findings rather than suppressing them.

## 6. Performance

- Hot paths (per request, per stream chunk, per byte) need a benchmark on production-sized inputs, run on the old and new code, before merge.
- A "simpler" replacement of a decoder, encoder or other hot-path code is a performance change, not a refactor.
- Add complexity for speed only when profiling and a representative benchmark show a substantial gain; microbenchmarks are not enough.

## 7. External contracts

- Field names and error text that clients or providers see stay as written. Use literals for wire field names.
- Public schemas and enums must stay byte-identical unless the change intends otherwise. Diff the produced bytes, not just parsed values.

## 8. Customer guarantees

- When a change touches routing, provider selection or data handling, show per-customer guarantees hold (zero-data-retention projects and region-routed traffic keep the same provider and data handling), with an explicit test for each guarantee it could affect.

## 9. Capacity limits

- Admission must stay bounded and deadline-aware. Keep each limiter's overload contract: a full queue rejects immediately by design, while a request waiting in the queue waits as long as that limiter allows within the request deadline.
- A permit lasts as long as the work it bounds; never release it early. Do not hold a preparation permit across unrelated downstream waits.
- When code gets slower, check queue waits and rejections, not only CPU time.

## 10. Build

- Use the module's pinned Go toolchain and documented build and test commands. Keep any required test services and data isolated.
- Run failing tests on unmodified main too, and report only new failures.

## 11. Testing

- Test the behavior customers and operators rely on, not incidental implementation details. Follow the module's test conventions, including explicit promise checks where it defines them.
- Test at the customer-facing boundary (HTTP responses, events, upstream requests, billing), not internal helpers.
- Fix bugs red-green (skill `bug-fix`). Add coverage for changed guarantees at the appropriate boundary.

## 12. Review and verify

Follow `config/AGENTS.md`, `bug-fix` and `ship-pr`. Verify the changed behavior in staging. Compare latency, load or billing with a representative baseline when the change affects them.

## Cleanup

Use dead-code and duplication reports as leads, not proof. Check callers and configuration in every supported environment before deleting. Keep each cleanup isolated and verify the affected modules still build and pass their tests. Use the pinned generator for generated code.

## Pitfalls

- Applied migration SQL is append-only: never edit or delete migration files.
- Name counts miss dead methods with common names (Load, Search); trace by hand.
- Regenerating generated code with another tool version rewrites headers; check no valid generated file was deleted and no removed source came back.
- Workspace builds change the `go.work.sum` file; never commit it.
- Lazily configured shared caches race; configure once (`sync.Once`).
