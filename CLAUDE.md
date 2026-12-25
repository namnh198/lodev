# lodev

Go CLI (cobra, yaml.v3) that runs local PHP sites in Docker: a shared stack (traefik, mysql,
redis, mailpit...) plus one `lodev-<name>-web` container per project. `make help` lists the build
targets; the user manual is `docs/src/content/docs/` (see the docs rule).

## Coding rules (`.claude/rules/`)

Rules load when you touch the files they govern. Read the one that matches before you change them.

| Rule | Governs | Covers |
|---|---|---|
| `go.md` | `**/*.go`, `internal/dotlodev_assets/**` | errors, `internal/ui` output, bind-mounted folders, `~/.lodev` paths, build tags, test helpers, what a cloned repo can make lodev run (`trustItems`) |
| `docs.md` | `docs/**`, `README.md` | docs as the spec of record, page conventions, docs build and deploy |
| `web-container.md` | `containers/webserver/**`, `internal/templates/**`, `cmd/project.go`, `cmd/mounts.go`, `cmd/hooks.go`, `cmd/volumes.go` | image tag hash, host → container mounts, entrypoint order |
| `releases.md` | `tools/sign/**`, `internal/update/**`, `cmd/selfupgrade.go`, workflows, `Makefile`, `packaging/**`, `install.sh`, `flake.nix` | signing key, `self-upgrade` verification, release checks |

## Building & Testing

Use `make`, never `go build`: it sets the version `-ldflags`, cross-compiles the way a release does,
and keeps artifacts in `dist/` (git-ignored) instead of a stray `lodev` binary in the repo root.

| Command | What it does |
|---|---|
| `make` | build every target plus the completion script for `$SHELL` (default goal) |
| `make build TARGETS=$(go env GOOS)/$(go env GOARCH)` | build only this machine: `dist/bin/<os>_<arch>/lodev` |
| `make test` | `go vet ./...` and `go test ./...`: the gate |
| `make packages` | `dist` + `deb` + `packaging`, what CI and `release.yml` run |
| `make help` / `make clean` | list targets / remove `dist/` |

- Before a commit: `make test`, and `gofmt -l cmd internal tools containers` prints nothing.
- A release-path change also needs `make packages`.
- Run `make` and `go` commands outside the sandbox with `GOCACHE=$TMPDIR/gocache`: inside, Go cannot
  reach its module cache or verify TLS, and `httptest` cannot bind a port.
- Golden files: `go test ./internal/templates/ ./internal/config/ -update`, then read the diff.
- Docs: `cd docs && pnpm install && pnpm run build`.

### Real Docker checks (e2e)

Test on a real project of the type the change touches, never an empty folder: `tests/` (git-ignored)
holds one checkout per type, each with its `.lodev/config.yaml`: today `tests/magento249` (Magento
2.4.9), `tests/laravel` (Laravel 13) and `tests/wordpress` (WordPress 7.2).
No project of that type there → ask for one before inventing a stand-in.

`LODEV_HOME` isolates files, never container names, ports, `/etc/hosts` or the shared databases (their Docker volumes are the user's real ones). Never isolate a run with `mount_paths`: it moves the data.

1. `docker ps` first; confirm no `lodev-<name>-web` of the `tests/` project is already running.
2. Back up `~/.lodev/projects.json`, `~/.lodev/config.yaml`, `/etc/hosts` to the scratchpad, and dump every project's shared database there (`lodev db-export -f <file>` from each project folder).
3. Build the branch binary with `make build TARGETS=...` (above) and run `dist/bin/<os>_<arch>/lodev` from the `tests/<project>` folder.
4. Clean up: `lodev remove --yes`, delete the scratch `LODEV_HOME` (keep the `tests/` project), restore the backups, run `~/.local/bin/lodev service start` (the installed lodev), then `cmp` each backup.

Done means every backup compares equal and the user's real sites answer as before.

## Architecture

`main.go` calls `cmd.Execute()`. The Go module is named `lodev`.

- `cmd/`: one cobra command per file (`start`, `stop`, `db`, `snapshot`, `selfupgrade`...), each with its `_test.go`. `root.go` runs first-run setup, syncs custom commands, pings Docker and starts the update check before any command that needs them. Platform code is split by build tag (`lock_unix.go`, `lock_windows.go`).
- `internal/config`: the global config (`~/.lodev/config.yaml`), the project config (`.lodev/config.yaml` plus the local-only `config.local.yaml`) and `Home()` (`$LODEV_HOME`, else `~/.lodev`: registry, certs, hooks, commands, snapshots, traefik routes).
- `internal/templates`: renders the embedded compose, nginx, apache, traefik and varnish templates; `testdata/` holds the golden files.
- `containers/`: Docker build contexts embedded in the binary (`webserver`, `mkcert`). The web image tag is a hash of their contents.
- `internal/dotlodev_assets`: the files `scaffold` copies into a project's `.lodev/` (examples, shipped commands, hooks). A new file also goes on its `go:embed` line.
- `internal/docker`, `internal/dockertools`: a thin wrapper over the docker CLI, with named queries (`docker.Running`, `docker.ProjectContainers`) the tests stub, and the pinned `docker compose` and `buildx` binaries lodev downloads.
- `internal/registry` (known projects, `projects.json`), `hosts` (`/etc/hosts` blocks), `certs` (mkcert), `commands` (custom `lodev <name>` scripts), `update` (releases, signature checks).
- Leaf helpers: `ui` (all user output; imports no other lodev package), `atomicfile`, `compress`, `dotenv`.
- `tools/` (`mkdeb`, `pkggen`, `sign`, `webimage`), `packaging/` and `install.sh`: release tooling, run through `make` and `.github/workflows/`.
- `docs/`: the Starlight site (Node, pnpm). `tests/` holds git-ignored real projects, one per type, for e2e checks.

A project's life: `lodev create` writes `.lodev/config.yaml` and registers it; `lodev start` scaffolds `.lodev/`, renders the compose files from the templates, runs `docker compose`, then the
`post-start` hooks.

## Coding style

- Go with `gofmt` (a hook formats each `.go` file you edit). Imports in three groups: standard library, third party, `lodev/...`.
- Match the surrounding code over your own taste. No new dependency, abstraction or option that the task does not need.
- Comments: one line on the why the code cannot show. Error and output wording is in `go.md`.
- TDD: a test that fails for the right reason first, then the code. Tests stub the outside world through package vars (`dockerRun`, `dockerRunTo`, `containerRunning`, `userReady`; the helpers `stubHookExec` and `startStubs` set them) and isolate state with `t.Setenv("LODEV_HOME", t.TempDir())`. A docker query several tests stub is a named question in `internal/docker` behind one cmd package var; raw argv through `dockerOutput` or `dockerRun` is for one-off commands.
- A behaviour change updates its docs page in the same commit (see `docs.md`).
- Commits: conventional prefix (`feat:`, `fix:`, `refactor:`, `docs:`, `perf:`, `build:`, `ci:`, `chore:`), lowercase, the subject says what the user gets. One commit per logical change; stage files by name.
- Never commit plans or specs.
