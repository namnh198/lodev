---
title: "Git worktrees and copies"
description: "Run several copies of one project side by side."
sidebar:
  label: Worktrees
  order: 9
---

A git worktree, second clone or plain copy of a project needs its own name before lodev runs it.

## A copy without its own name

Containers and databases are named after the project's `name`, so a copy with the same name would act on the original's.

- In such a folder, commands that use the project of the current folder stop: `this folder is a copy of project shop (...)`.
- That covers `exec`, `ssh`, `logs`, `stop`, `remove`, `db-export`, `db-import`, `snapshot`, `describe`, `xdebug`, `dotenv`, `phpstorm`, `url` and every [custom command](../extending/custom-commands.md) (`lodev composer`, `lodev magento`, `lodev tableplus`...).
- A project you name on the command line still works: `lodev stop other`.
