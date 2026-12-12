# lodev

Go CLI (cobra, yaml.v3) that runs local PHP sites in Docker: a shared stack (traefik, mysql,
redis, mailpit...) plus one `lodev-<name>-web` container per project. `docs/src/content/docs/` (a Starlight
site, one page per topic) is the user manual and the spec of record for behaviour (config keys,
hooks, services, every command); `README.md` is only the landing page. `make help` lists build targets.

The docs site is https://lodev.namhoainguyen.com/: Cloudflare Workers Builds (Worker `lodev-docs`, root
`docs`) deploys it from the `docs` branch, which a stable tag moves (`release.yml`); a push to `main` that
changes `docs/` (build watch path `docs/*`) only uploads a preview, so docs for unreleased features stay off the site. A broken link
fails that build, so it is not deployed; setup is in `docs/src/content/docs/contributing/docs-site.md`.

## Verify

- `go vet ./... && go test ./...` is the gate (CI runs the same plus `make packages`).
- Run Go commands outside the sandbox with `GOCACHE=$TMPDIR/gocache`: inside, Go cannot reach
  its module cache or verify TLS, and `httptest` cannot bind a port.
- `gofmt -l cmd internal tools containers` prints nothing before a commit.
- Docs changes: `cd docs && pnpm install && pnpm run build` passes (it fails on a broken internal link or anchor).
- Golden files: `go test ./internal/templates/ ./internal/config/ -update`, then read the diff.

## Change discipline

- TDD: a test that fails for the right reason first, then the code. Tests stub the outside
  world through package vars (`dockerRun`, `containerRunning`, `userReady`, `execInWeb` via
  `stubHookExec`, `startStubs`) and isolate state with `t.Setenv("LODEV_HOME", t.TempDir())`.
- A docker query several tests stub is a named question in `internal/docker` (`docker.Running`,
  `docker.ProjectContainers`) behind one cmd package var; raw argv through `dockerOutput` or
  `dockerRun` is for one-off commands.
- A behaviour change updates its page under `docs/src/content/docs/` and `docs/src/content/docs/features/commands.md` in
  the same commit. `README.md` changes only when Getting Started, the pitch or the
  everyday-commands table stops being true.
- Commits: conventional prefix (`feat:`, `fix:`, `refactor:`, `chore:`), lowercase, the
  subject says what the user gets. One commit per logical change; stage files by name.
- Plans and specs live in `docs/superpowers/` and `.superpowers/` (git-ignored); never commit them.

## Real Docker checks (e2e)

`LODEV_HOME` isolates files, never container names, ports or `/etc/hosts`.

1. `docker ps` first; pick a scratch project name no container uses.
2. Back up `~/.lodev/projects.json`, `~/.lodev/config.yaml`, `/etc/hosts` to the scratchpad.
3. Build the branch binary into the scratchpad and run it from a scratch project folder.
4. Clean up: `lodev remove --yes`, delete the scratch data folder, restore the
   backups, run `~/.local/bin/lodev service start` (the installed lodev), then `cmp` each backup.

Done means every backup compares equal and the user's real sites answer as before.

## Topic rules

`.claude/rules/` holds rules scoped to the files they govern: Go code, the web container,
repo-supplied commands, and releases.
