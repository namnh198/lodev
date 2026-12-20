---
title: "User and permissions"
description: "Which user the web container runs as and how file permissions work."
sidebar:
  label: Users
  order: 7
---

Which user runs inside the web container, and who owns the files PHP writes.

## The container user

- `lodev ssh` and `lodev exec` run as the `user:` key. Its default is your host username.
- The name is sanitized:
  - lowercased
  - characters outside `a-z 0-9 _ -` become `_`
  - a leading digit or `-` gets a `_` prefix
  - `root` and `www-data` become `_user`
  - at most 32 characters
- `lodev start` and `restart` print one warning when the name had to change.
- The user has passwordless `sudo`.
- The hostname is `<name>-web`.
- The workdir is `working_dir`: default `/app`, as on Magento Cloud.
- nginx, apache and php-fpm workers run as that user too. Files PHP writes are owned by you on the host.
- `xdebug` toggling still runs as root.

## Moving from an older lodev

- Projects started by an older lodev ran in `/var/www/html`.
- The first start after the change warns about it. Then you can flush the caches that hold paths, and update the IDE's path mapping.
- After upgrading, the first `lodev start` rebuilds `lodev/webserver`. The base image no longer bakes the host UID into `www-data`.
- Run `lodev restart` in every project that was running before the upgrade. Otherwise `ssh` and `exec` won't find your user.

## Other services

- `-s` / `--service` picks another service of the project. The default is `web`.
  - `lodev ssh -s redis-commander`
  - `lodev exec -s redis-commander ls`
- Those use the image's default user and directory, and `bash` if the image has it, else `sh`.

## Another user or project

- `-u` / `--user` runs as another user, in any service. Without it, web runs as the `user:` key and other services as their image's default.
  - `lodev exec -u root apt-get install -y htop`
  - `lodev ssh -u root`
  - `lodev exec -s redis -u redis id`
- `-p` / `--project` names a registered project, so you can run from any folder. `lodev ssh -p shop` is the same as `lodev ssh shop`.
  - `lodev exec -p shop bin/magento cache:flush`
- For `exec`, `-s`, `-u` and `-p` only count before the command, in any order, as `-u root`, `-u=root` or `--user=root`. `--` ends them: `lodev exec -u root -- ls -la`.

## Running project required

The shortcuts (`php`, `composer`, `magento`...) and `xdebug status` / `info` need the project running. So do `ssh` and `exec` without a terminal.

- At a terminal, `ssh` and `exec` start a stopped project first, with its hooks, as `lodev start` does. The project must be registered (`lodev create`), so a repo you just cloned never runs its hooks unreviewed. They print `<name> is not running; starting it`.
- Otherwise, when the web container is down, they stop with `project is not running. run 'lodev start'`. A script without a terminal never starts a project.
