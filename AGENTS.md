1. Use TDD
2. Avoid em dashes
3. Never commit/push/open PRs on my behalf/reply to PR comments
4. Always make sure tests pass
5. Use a modernize linter for modern Go
6. If developing a CLI, always show a progress bar (github.com/schollz/progressbar/v3) for long running commands.
7. Interface and struct names shouldn't start with the package name as that creates stutter.
8. Always add a newline before each return statement unless the body is a oneliner.
9. Comments/reply suggestions should be plain text or markdown without block quote character, for simple copy-paste.
10. Always complete a code implementation with a suggested one-liner commit message.

## Working on jellyseen

- Write the failing test first. `compact` tests run against a real SQLite database in `t.TempDir()` with fake Jellyfin, Sonarr and Radarr clients; the clients are tested with `net/http/httptest`.
- After you change a query, a template or a class name, run `make generate` and commit the output (sqlc, templ, CSS). CI fails when generated code is stale.
- Gates before you propose a commit: `go build ./...`, `make lint` (0 issues), `make test`.
- A change that touches Sonarr or Radarr calls must keep dry run free of writes: dry run only reads.
- Keep `README.md` true when behaviour or settings change.
