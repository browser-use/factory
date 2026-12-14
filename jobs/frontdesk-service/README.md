# Front desk service

This module contains the Front desk service and its open alerts, crosstalk,
exe.dev VM, GitHub, Slack, and usage integrations. Build and verify it from
this directory:

```sh
go build -p 2 ./...
go vet -p 2 ./...
go test -p 2 ./...
```

`go run ./cmd/frontdesk-service` prints the available commands. Use `serve` to
run the service. Configure your own gate verifier and integration credentials;
the example names below are not live services or credentials.

## Deployment settings

Lists accept commas or whitespace; mappings use `key=value` entries. Unless a
default is listed, an integration target is unset.

| Area | Environment variables |
| --- | --- |
| Identity | `FRONTDESK_ADMIN_LOGIN` (`admin`), `FRONTDESK_EXTRA_ADMINS` (verified logins), `FRONTDESK_STAFF_DOMAIN` (`staff.example.com`), `FRONTDESK_PUBLIC_ORIGIN` (`https://factory.example.com`), `FRONTDESK_HEALTH_VIEWER` (optional read-only staff identity), `FRONTDESK_ADMIN_NAME` (Slack display name, defaults to the admin login) |
| Gate | `FRONTDESK_GATE_PUBLIC_KEY_FILE`, `FRONTDESK_GATE_ENV`, `FRONTDESK_GATE_STAGING_PUBLIC_KEY_FILE` |
| Cards | `CARD_ROOT` points to the checkout containing `templates/artifacts` (defaults to `~/factory-live`); set it for `serve`, `ask`, and `card-page` if you use a different checkout. |
| Repositories | Use `owner/repo` names. `FRONTDESK_PRODUCT_REPOS` and `FRONTDESK_FACTORY_REPOS` are empty by default. Optional `FRONTDESK_INFRA_REPO` adds a product repo; `FRONTDESK_FACTORY_REPO` and `FRONTDESK_OBSERVABILITY_REPO` add factory repos. `FRONTDESK_CLOUD_REPO` identifies a split repo whose `internal-dashboard/` changes count as factory work. |
| GitHub | Set both `FRONTDESK_GITHUB_ORG` and `GH_TOKEN` (or `GITHUB_TOKEN`) to enable GitHub reads. For GitHub Enterprise, set `GH_HOST` and `GH_ENTERPRISE_TOKEN` (or `GITHUB_ENTERPRISE_TOKEN`). `GITHUB_API_URL` overrides the API base; `FRONTDESK_GITHUB_PULL_HOST` sets an alternate PR link host. |
| Slack | `FRONTDESK_SLACK_BOT_API` and `FRONTDESK_SLACK_READ_API` (API base URLs), `FRONTDESK_SLACK_WORKSPACE`, `FRONTDESK_SLACK_TEAM_ID`, `FRONTDESK_SLACK_BOT_USER`, `FRONTDESK_SLACK_BOT_ID`, `FRONTDESK_SLACK_PRIMARY_USER`; mappings `FRONTDESK_SLACK_ADMINS` (user ID to desk), `FRONTDESK_SLACK_CHANNELS` (channel ID to name), `FRONTDESK_SLACK_DESK_CHANNELS` (desk ID to channel ID) |
| VM inventory | `FRONTDESK_VM_INVENTORY_SSH`, `FRONTDESK_VM_LOCAL`, `FRONTDESK_VM_SWEEP`, `FRONTDESK_VM_BUILD`, `FRONTDESK_VM_DISK_HOSTS`, `FRONTDESK_VM_PROTECTED`, `FRONTDESK_VM_PROTECTED_PATH_PARTS`, `FRONTDESK_VM_PINNED_SOURCE_PATH`, `FRONTDESK_VM_PINNED_SOURCE_URL` |
| Metrics | `FRONTDESK_METRICS_URL`, `FRONTDESK_METRICS_VMS`, `FRONTDESK_METRICS_DASHBOARD` |
| Services | `FRONTDESK_BLOB_URL`, `FRONTDESK_CHANNEL_URL`, `FRONTDESK_CROSSTALK_URL` (also needs the local broker token file), `FRONTDESK_DASHBOARD_API_URL`, `FRONTDESK_LLM_URL`, `FRONTDESK_OPENAI_VOICE_URL`, `FRONTDESK_GEMINI_VOICE_URL`, `FRONTDESK_STEP_UP_URL`, `FRONTDESK_RENDER_SSH`, `FRONTDESK_SIDE_CHAT_BLOCKED_HOSTS` |
| Backups | Scheduled backups require `FRONTDESK_BLOB_URL`. `FRONTDESK_BACKUP_SSH` is an optional remote SQLite source; `FRONTDESK_BACKUP_REMOTE_DB` defaults to `review-worker/state.db` relative to the remote account's home. |
| APNs | `FRONTDESK_APNS_POST_TOPIC` (`com.example.post`), `FRONTDESK_APNS_APP_TOPIC` (`app.example.personal`) |

VM maintenance is opt-in and needs GitHub access. Set the inventory host and explicitly list any
machines to protect before enabling maintenance. The local, sweep, and build
VMs are protected automatically. Metrics can be configured independently of
maintenance.

Automatic alert investigations and reviews require `claude` on `PATH`, a checkout at
`~/software-factory`, and `~/factory-live/jobs/worker-settings-no-work-access.json`.
Alerts and their configured checks still run without investigation workers.
