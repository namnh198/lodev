<!-- The title is what the user gets, with a prefix: feat:, fix:, refactor:, docs:, chore: or test:. -->

## What and why

<!-- What changes for someone using lodev, and the problem it solves. Link the issue: Fixes #123. -->

## How it was tested

<!-- The tests you added, and what you ran by hand: the project type, your OS and Docker setup. -->

## Checklist

See [CONTRIBUTING.md](https://github.com/namnh198/lodev/blob/main/CONTRIBUTING.md) for the details. Strike out what does not apply.

- [ ] `make test` passes and `gofmt -l cmd internal tools containers` prints nothing
- [ ] New behaviour has a test that fails without it
- [ ] A behaviour change updates its page under `docs/src/content/docs/`, and the docs build
- [ ] A release path change (`Makefile`, `packaging/`, `install.sh`, workflows, self-upgrade) passes `make packages`
- [ ] The branch is rebased on `main`, with one commit per logical change
