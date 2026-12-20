---
title: "Cron and daemons"
description: "Scheduled jobs and long-running daemons in the web container."
sidebar:
  label: Cron and daemons
  order: 4
---

Two ways to run background work in the web container: scheduled cron jobs, and long-running daemons.

## Cron

`cron: true` runs cron jobs with [supercronic](https://github.com/aptible/supercronic).

- Runs as your user, in `working_dir`.
- Uses the container's environment.
- Without `cron_jobs`, the project type picks the job:

| type | default job |
|---|---|
| magento | `* * * * * php bin/magento cron:run 2>&1 \| grep -v "Ran jobs by schedule" >> var/log/magento.cron.log \|\| true` |
| laravel | `* * * * * php artisan schedule:run >> storage/logs/schedule.log 2>&1` |
| wordpress | `* * * * * wp cron event run --due-now >> wp-content/cron.log 2>&1` |
| php | none: set `cron_jobs` |

To turn it on:

1. Run `lodev config --cron=true`. For your own jobs, edit `cron_jobs` in the file.
2. Run `lodev restart`.

- `lodev start` writes the jobs to `.lodev/crontab` (generated, git-ignored).
- `lodev logs` shows when each job runs.

## Daemons

`web_extra_daemons` runs long-lived dev processes, such as a Vite dev server or a queue worker.

- They run in the web container under supervisor, as your user, in `directory` (default `working_dir`).
- A crashed process is retried with a growing backoff, up to 100 times. `lodev restart` starts it afresh.
- Daemons are not health-checked: a crashing one never fails `lodev start`.
- `lodev start` writes `.lodev/daemons/` (generated, git-ignored).
- Output appears in `lodev logs`.
- Changes apply on `lodev restart`.
