---
paths:
  - "**/*.go"
  - "internal/dotlodev_assets/**"
---

# Go

- Errors are lowercase, plain sentences that name the thing and the next step the user can
  take (`run lodev create in a terminal to review them, or pass --yes`). Tests compare them
  exactly, so a wording change updates its test.
- User-facing output goes through `internal/ui` (`ui.Info`, `ui.Warn`, `ui.Success`); tests read
  it with `ui.Capture`.
- Comments: one line on the why the code cannot show.
- Code that writes into a folder a running container bind-mounts replaces the folder's
  contents in place (`snapshotTree`, `os.WriteFile` truncation): a new inode leaves the container
  on a deleted directory.
- Paths under `~/.lodev` come from helpers (`config.Home()`, `g.DataPath()`, `projectHome`),
  never string concatenation in callers.
- Platform code is split by build tag (`lock_unix.go` / `lock_windows.go`); `make build` cross-
  compiles windows/darwin/linux, so a unix-only call outside those files breaks the release.
- Test helpers for a project in a temp dir already exist (`newShop`, `writeShop`, `hookProject`,
  `writeRepoFile`, `writeFile`, `mustContain`, `runRoot`, `runConfig`): reuse them.

## Commands from the project's repo

- A cloned repo can make lodev run code: hooks (and the scripts and `.d` files they name), cron,
  `web_extra_daemons`, a nextjs project's `dev`, `build` and `start`/`preview` scripts (or a taken-over `.lodev/daemons/nextjs.sh`), `.lodev/*.compose.yml`, `.lodev/web-images/`, `.lodev/homeadditional/`,
  `.lodev/commands/web/` and `host/`, `environment:`, `.lodev/.env` (names only: it holds secrets), and apache config. `trustItems`
  in `cmd/trust.go` lists every one of them.
- A new config key or `.lodev/` folder that lodev executes, mounts or copies into the container
  gets an entry in `trustItems` and a `TestTrustItems*` case in the same change.
- `confirmRepoCommands` asks once, at `lodev create`; nothing is stored, and `start`, `restart`
  and hooks never ask (the accepted risk is in `docs/src/content/docs/extending/repo-commands.md`).
- `*.example` files are scaffolding: never listed, copied or executed.
- `scaffold` runs on every `start`: it must be idempotent, keep user edits, and leave a
  symlinked `.lodev/<dir>` alone.
