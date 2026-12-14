// Package github reads pull requests, checks and deployments through a configured API.
// A webhook uses the shared-secret signature as its only credential. It remembers recent
// deliveries and schedules work rather than reading GitHub from the request handler.
// Transcript links require exactly one pull request URL from a successful creation command
// and exactly one task for that worker. Side reads overlap to pick up late search results;
// waiting release reads use first-parent history and cache staging labels until refreshed.
// Callers own persistence and site-specific repository, checkout and release policy.
package github
