---
name: release-watch
description: How the factory judges production health after a release - the health signal, the baseline, the comparison with past releases, and when a regression is confirmed and rolled back. Read before changing the watcher, adding a health adapter or calling a metric alarming.
model: inherit
connectors: []
---

# Release watch

`frontdesk-service release deploy` watches every release it ships (`jobs/frontdesk-service/plugins/release`).

## The signal
- Every signal returns one shape for a window: error rate (failed share, 0-1), p95 latency, and volume.
- Releases need a `health` section; without one `release check` and `release deploy` refuse. The usual signal is `health.url`: a GET every 30 seconds; a network error, a timeout (10 s) or a status outside 2xx is a failure. It measures availability and the health endpoint's own latency, not real traffic, so volume is the probe count.
- `health.datadog` reads metric queries from the install's Datadog account over each window: requests and errors (required, summed) and p95 latency (optional, the largest point), after waiting out a 2-minute ingestion delay, so each judged window is complete. Windows follow each other with no gap, starting afresh after the deploy. A window whose requests query has no data is no evidence, so the watch stops there for a person (exit 1); an errors query with no points counts as zero errors, which is how Datadog reports a count with no events. `release check` runs both queries over the last week and says if the errors query never found anything.
- More signals (Grafana, CloudWatch, Sentry) are adapters behind the same `Signal` interface, one small file each (`datadog.go` is the model), added when an install needs one.

## The judgement
- Baseline: one 5-minute window sampled right before the deploy hook runs.
- After the deploy: 5-minute windows for `health.watch_minutes` (30 by default, at least 15 so three windows fit), rounded up to whole windows: 19 minutes watches 20.
- A window is bad when it is clearly worse than the baseline (error rate up by at least 2 points and at least doubled, or p95 up by at least 200 ms and at least doubled, or traffic halved where there were at least 100 requests) and, where any of the last 5 healthy releases has that window, also worse than their median there, so a dip every deploy shows is not a regression. With no history yet (an install's first release) the baseline alone decides.
- A regression is confirmed after 3 bad windows in a row. Then the rollback hook runs back to the last healthy release, unless `release.auto_rollback` is false or there is no rollback hook. An install's first release has no healthy release to go back to, so it is left to a person (exit 3).
- Each release's baseline, windows and verdict go to `~/.local/state/factory/releases.jsonl`; the next release compares with them.

## Reporting
- Before calling any metric alarming, compare it with the same hours on earlier days and with past releases, and quote the numbers. A short window alone is never critical.
- A confirmed regression is an incident: post it (skill `slack`), keep the thread until it is resolved, and post the resolution.
