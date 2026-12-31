---
title: "AI agents"
description: "Instructions that teach Claude Code, Codex and other coding agents to use lodev."
sidebar:
  label: AI agents
  order: 10
---

Give a coding agent these instructions, so it runs PHP, Composer and the database in lodev's containers instead of on your machine.

## Where to put them

| Agent | Every project on your machine | One repo |
|---|---|---|
| Claude Code | `~/.claude/CLAUDE.md` | `CLAUDE.md` |
| Codex | `~/.codex/AGENTS.md` | `AGENTS.md` |
| Others | see the agent's docs | usually `AGENTS.md` |

- Copy the first block. Add the second one if you use [git worktrees](./worktrees.md).
- Start a new agent session afterwards: most agents read the file only at the start.
- They are instructions, not a lock. Keep the agent's own permission prompts on for commands that delete data.

## Working in a lodev project

```md
## lodev projects (the folder contains `.lodev/config.yaml`)

Never run these on the host; run them in the project's container: `php`, `composer`, `artisan`, `wp`, `bin/magento`, `n98-magerun2`, `vendor/bin/*`, `node`, `npm`, `pnpm`, `yarn`, `mysql`, `mysqldump`.

- Run commands from the project folder: `lodev exec <cmd>`, or the shortcuts `lodev php|composer|node|npm|pnpm|yarn|artisan|wp|magento ...` (`lodev magento x` is `php bin/magento x`).
- Project info: `lodev describe --json` (type, PHP version, URLs, each service's status and credentials) and `lodev config --json` (the settings in effect). Read them with `jq`, never from the table output.
- Is it running? `lodev describe --json | jq -r '.services[] | select(.name=="web") | .status'`. If it is not `running`, ask before `lodev start`.
- Use `docker exec` only when lodev cannot do it. It runs as root by default and leaves root-owned files: pass `-u <user> -w <working_dir>`, from the JSON above.
- Database: `lodev exec mysql -e 'SELECT ...'` opens the project's own. The app's config (`.env`, `app/etc/env.php`, `wp-config.php`) says which one the app really uses.
- Ask before any command that changes or deletes data. Run `lodev snapshot create` first; `lodev db-export` and `lodev db-import -f dump.sql` handle dumps.
- `.lodev/lodev.compose-*.yml` are generated: change `.lodev/config.yaml` or a `.lodev/*.compose.yml`, then run `lodev restart`.
```

## Working in git worktrees

```md
## Git worktrees of a lodev project

A new worktree or clone has the original's project name until it gets its own, so lodev commands in it can act on the original's containers and database.

- For edits and git only, no lodev setup is needed. Run git on the host: it does not work in a worktree's web container. Until the worktree has its own name, run no `lodev` command in it except the setup below.
- To run the site, the tests or `composer`/`npm` there, ask me once before the setup: it creates containers and a database. If `lodev create --help` does not list `--from`, stop and tell me to upgrade lodev.
- Setup, for project `shop` (its name in `lodev list`) and branch `feature`:
  1. `git worktree add ../shop-feature feature`, next to the original, never inside it. Work from that folder.
  2. `lodev create --from=shop`. With no terminal it stops when the repo runs commands of its own (hooks, daemons...) and lists them: read them, then run it again with `--yes`. Act on its warnings.
  3. `lodev start --no-hooks`. If it fails at `Updating /etc/hosts (sudo)`, ask me to run it: it needs my password. Then install what git does not carry: `lodev composer install`, and `lodev npm ci` (`lodev npm install` when there is no `package-lock.json`).
  4. Only if the original's data is needed: `lodev snapshot create wt -p shop`, then `lodev restart --seed-snapshot=~/.lodev/snapshots/shop/wt`.
  5. Check that `lodev describe --json` shows the copy's name and URLs before any command that writes data.
- Clean up only when I ask:
  1. In the worktree, check that `lodev describe --json | jq -r .name` is the copy's name, never the original's.
  2. `lodev remove --db --yes` there drops the copy's database, volumes and containers. Without `--yes` and a terminal it keeps the data and still exits 0.
  3. From the original: `git worktree remove ../shop-feature`, never with `--force`, and `lodev snapshot delete wt -p shop` if step 4 made it.
```
