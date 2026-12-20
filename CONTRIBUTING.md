# Contributing to lodev

Thanks for helping. This page covers how a change gets into lodev.

## How changes land

- `main` and `docs` are protected: nobody but the maintainer pushes to them.
- Fork the repository, push a branch to your fork, and open a pull request against `main`.
- A pull request merges once the maintainer approves it. CI runs on every pull request.
- Keep your branch current by rebasing on `main`, not by merging `main` into it.

## Before you open a pull request

Build with `make`, never `go build`; `make help` lists the targets.

- `make test` passes (`go vet` and `go test`).
- `gofmt -l cmd internal tools containers` prints nothing.
- A change to the release path (`Makefile`, `packaging/`, `install.sh`, `.github/workflows/`,
  self-upgrade) also passes `make packages`.
- A behaviour change updates its page under `docs/src/content/docs/` in the same pull request.
  `cd docs && pnpm install && pnpm run build` must pass.
- New behaviour comes with a test that fails without it.

## Commits

- A conventional prefix (`feat:`, `fix:`, `refactor:`, `docs:`, `chore:`, `test:`), lowercase, and a
  subject that says what the user gets.
- One commit per logical change.

## Docs

The user manual is at <https://lodev.namhoainguyen.com/>. Maintainer notes on releases and the docs
site are in `docs/src/content/docs/contributing/`.
