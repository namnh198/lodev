---
title: "Hooks"
description: "Run commands at lifecycle points of a project."
sidebar:
  label: Hooks
  order: 2
---

Runs steps in the web container at five moments in a project's life.

- Runs as your user, in `working_dir`.
- Needs the web container running (see the last section).

| Event | When |
|---|---|
| `post-start` | after `lodev start` / `restart`, once the web container is healthy |
| `pre-stop` | before `lodev stop` / `restart` stops the project (a failure keeps it running) |
| `pre-remove` | before `lodev remove` tears the project down (a failure keeps it); skipped when the project is stopped or its folder is gone |
| `post-db-import` | after `lodev db-import` into the project's own database |
| `post-snapshot-restore` | after `lodev snapshot restore`, and after `lodev start` / `restart` loads the `seed` snapshot or the one `--seed-snapshot` names (before `post-start`) |

`post-remove` is different: it runs on your machine, not in the container. See [post-remove](#post-remove).

## Defining steps

Steps come from three places, in this order:

1. Every file in `~/.lodev/hooks/<event>.d/`, for every project (see [global hooks](#global-hooks)).
2. Config steps in `.lodev/config.yaml`.
3. Every file in `.lodev/hooks/<event>.d/`, in name order.

```yaml
hooks:
  post-start:
    - composer install
    - script: .lodev/hooks/warm-cache.sh
```

- A step is a shell command, or a script in the project (`script:`).
- A file in `.lodev/hooks/<event>.d/` runs after the config's steps, e.g. `.lodev/hooks/post-start.d/10-composer.sh`.
- Skipped in `.d/`: dot files and `.example` files.
- A script needs no `chmod +x`. An executable script runs as is. One that is not executable runs through the interpreter its shebang names (`#!/usr/bin/env bash` runs `/usr/bin/env bash <script>`), or `sh` when it has no shebang.
- A command step runs with `sh -c`.

## Global hooks

Scripts in `~/.lodev/hooks/<event>.d/` run for every project on that event, before the project's own steps.

- Same rules as a project's `.d/` folder: name order, dot and `.example` files skipped, no `chmod +x` needed, shebang picks the interpreter.
- `lodev start` creates `~/.lodev/hooks` and mounts it read-only in the web container at `/etc/lodev/hooks/global`. A script runs from there, e.g. `/etc/lodev/hooks/global/post-start.d/10-notify.sh`.
- They are yours, not the repo's: `lodev create` does not list them among the commands the repo runs.
- `--no-hooks` skips them too.
- On a stopped project (`db-import`, `snapshot restore`), they are skipped with a line saying so, unless the project has hooks of its own for the event: then the hook fails as below.
- A new script or event folder works at once. A project started by an older lodev lacks the mount: run `lodev restart` once.

## post-remove

Runs after `lodev remove` has removed the project. The web container is gone by then, so the scripts run on your machine.

- Only scripts in `~/.lodev/hooks/post-remove.d/` run. A project cannot define this event, so a cloned repo never runs commands on your machine:
  - `hooks: post-remove` in `.lodev/config.yaml` is an error.
  - A project's `.lodev/hooks/post-remove.d/` is ignored, and `lodev create` does not list it.
- Same file rules as the [global hooks](#global-hooks): name order, dot and `.example` files skipped, no `chmod +x` needed, shebang picks the interpreter.
- They run in `~/.lodev/hooks`, with `LODEV_HOOK`, `LODEV_PROJECT` and `LODEV_PROJECT_ROOT` (the project folder, which may no longer exist).
- They also run for `lodev remove <name>` when the project folder is gone.
- The project is already removed when they run: a failing script prints a warning, stops the scripts after it, and `remove` still succeeds.

```bash
#!/bin/sh
# ~/.lodev/hooks/post-remove.d/10-notify.sh
echo "removed $LODEV_PROJECT ($LODEV_PROJECT_ROOT)" >> ~/lodev-removed.log
```

## Running

- Steps get `LODEV_HOOK` and `LODEV_PROJECT`.
- Each step runs in its own block titled `<event>: <step>`. On a terminal the block shows the step's last 5 output lines while it runs, then collapses to `◇ <event>: <step> [<elapsed>]`.
- A failing step shows `■ <event>: <step> [<elapsed>]` followed by its full output.
- Piped output, CI, and `LODEV_DEBUG=1` print the step's raw output as it comes, between its title and its `◇`/`■` line.
- The block and the step's output go to stderr, so a command's stdout stays its own.
- A failing step stops the remaining ones, and lodev exits with an error.
- The command itself is not undone.
- A hook needs the web container running. Without it, the step fails with `hook <event>: lodev-<name>-web is not running`.

## Skipping hooks

`--no-hooks` skips them:

- `start`: `post-start` (and `post-snapshot-restore` first when it loaded a seed snapshot)
- `stop`: `pre-stop`
- `restart`: both
- `remove`: `pre-remove` and `post-remove`
- `db-import`: `post-db-import`
- `snapshot restore`: `post-snapshot-restore`
