---
title: "Environment variables"
description: "Environment variables lodev reads and passes to the web container."
sidebar:
  label: Environment
  order: 3
---

Which variables the web container gets, in what order, and how to keep secrets out of git.

## Order

The web container gets four layers. A later layer wins:

1. lodev's own variables, e.g. `DB_HOST`, `REDIS_HOST`.
2. `~/.lodev/.env`, for every project.
3. `environment:` from `.lodev/config.yaml`.
4. `.lodev/.env`.

So any of the last three can override `DB_HOST`, and a project overrides your global values.

## Rules

- `LODEV_*` names are reserved.
- `.lodev/.env` is for secrets. It is local, git-ignored, and mode 0600.
- The generated `.lodev/lodev.compose-*.yml` files carry its values, so they are 0600 too.

```bash
lodev dotenv set --app-key=abc --mage-run-code=default   # APP_KEY=abc, MAGE_RUN_CODE=default
lodev dotenv get --app-key                                # abc
```

## The global `.env` file

`~/.lodev/.env` holds variables every project gets, such as your own tokens.

- Same format as `.lodev/.env`, and the same `LODEV_*` rule.
- An error names the line: `~/.lodev/.env:2: environment: LODEV_UID is reserved for lodev`.
- Keep it mode 0600. lodev warns when other users can read it: `chmod 600 ~/.lodev/.env`.
- Changes apply on each project's next `lodev restart`.

## The `.env` file

- It is a plain `KEY=value` file. Comments, quotes and `export` are allowed.
- You can also edit it by hand.
- Changes apply on `lodev restart`.
- Cron jobs, `lodev ssh` and `lodev exec` see them too.
