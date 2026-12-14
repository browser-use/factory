# Contributing

Thanks for helping. Open an issue to discuss a larger change before you build it.

- Every pull request is reviewed and merged by a person. Nothing merges automatically.
- The factory never acts on public issue or pull request text: it does not read it as instructions, run code from it or reply to it on its own. A maintainer decides what happens.
- Keep changes small and focused. Remove code where you can rather than adding special cases.
- Before you open a pull request:
  - Go: `go build ./... && go vet ./... && go test ./...` in `jobs/frontdesk-service`.
  - Web app: `npm ci && npm run build && npm run check` in `factory-ui`.
- No secrets, personal data or customer data in code, tests, fixtures or screenshots.
- By contributing you agree that your work is released under the MIT licence in `LICENSE`.

Security problems go through [SECURITY.md](SECURITY.md), not public issues.
