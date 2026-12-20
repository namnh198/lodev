---
title: "PhpStorm"
description: "Write PhpStorm interpreter, debug server and path mapping into .idea/."
sidebar:
  label: PhpStorm
  order: 7
---

`lodev phpstorm` writes the project's PhpStorm settings into `.idea/`, then opens PhpStorm.

## Steps

1. Start the project with `lodev start`.
2. Close the project in PhpStorm, if it is open.
3. Run `lodev phpstorm` in the project folder.

## What it writes

- `php.xml`: a Docker Compose CLI interpreter named `lodev`.
  - Configuration file `.lodev/lodev.compose-full.yml`, service `web`, connecting to the running container.
  - PHP executable `/usr/bin/php<php>`.
- `workspace.xml`:
  - A server for the first domain, named after `php_ide_config` (default: the project name). The container sets `PHP_IDE_CONFIG` to it.
  - A path mapping: the project folder → `working_dir` (default `/app`).
  - `lodev` as the project's interpreter.

Every other setting in `.idea/` is kept.

## Running it again

- It only refreshes lodev's entries.
- Run it after changing `php:`, `working_dir`, `php_ide_config` or domains.

## Opening PhpStorm

- It then opens PhpStorm on the project folder: `open -a PhpStorm` on macOS, `phpstorm` elsewhere.
- If that fails, it warns; open the project yourself.
- PhpStorm may overwrite `workspace.xml` when it saves, so close the project first.
- The command asks while PhpStorm runs. `--yes` skips the question.

## Ports

- PhpStorm listens on ports 9000 and 9003 by default.
- Xdebug (after `lodev xdebug on`) connects to `host.docker.internal:9003`.
  - The web container maps that name to the host (`host-gateway`), so it also works on native Docker Engine on Linux.
- `lodev xdebug info` prints `xdebug_info()` to check the settings.
- `lodev doctor` warns, per running project with Xdebug on, when nothing listens on `host.docker.internal:9003` as seen from its web container. Start listening in PhpStorm (the phone icon), then run it again.

## Docker interpreter

A plain **Docker** interpreter on the `lodev/webserver` image gets the newest PHP. Set its PHP executable to `/usr/bin/php<version>`, e.g. `/usr/bin/php8.4`.
