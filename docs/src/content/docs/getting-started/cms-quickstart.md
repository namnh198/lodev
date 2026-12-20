---
title: "CMS Quickstart"
description: "Get a Magento, Laravel, WordPress, Next.js or plain PHP project running with lodev."
sidebar:
  label: CMS Quickstart
  order: 3
---

The steps to get each project type running, from code to URL.

Each section assumes the shared services run (`lodev service start`) and the folder is named `myshop`. See [Quick start](./quick-start.md) for what each step does.

- `lodev create` picks the type from the files in the folder. `--type` overrides it.
- `lodev start` creates the project's database, named after the project.
- Run the framework's tools through lodev, not on the host: `lodev composer`, `lodev magento`, `lodev artisan`, `lodev wp`. See [Commands](../usage/commands.md).
- Database login, from the web container: host `mysql`, user `root`, password `root`. See [Reach the database](./quick-start.md#4-reach-the-database).

## Magento

```bash
git clone <your-repo> myshop && cd myshop
lodev create                         # detected by bin/magento
lodev start
lodev composer install
lodev db-import -f dump.sql          # also points the base URLs at myshop.test
lodev magento setup:upgrade
```

- Services: MySQL, Redis, OpenSearch. Docroot: `pub`.
- `app/etc/env.php` must use the hosts `mysql`, `redis` and `opensearch`.
- `db-import` rewrites the Magento settings listed in [Commands](../usage/commands.md#magento-settings-after-db-import).
- Cron: `lodev config --cron=true`, then `lodev restart`, runs `bin/magento cron:run`. See [Cron](../configuration/cron-daemons.md#cron).
- Open <https://myshop.test>.

## Laravel

```bash
git clone <your-repo> myshop && cd myshop
lodev create                         # detected by artisan
lodev start
lodev composer install
cp .env.example .env                 # set DB_CONNECTION=mysql and the database login
lodev artisan key:generate
lodev artisan migrate
```

- Services: MySQL, Redis. Docroot: `public`.
- Cron: `lodev config --cron=true`, then `lodev restart`, runs `artisan schedule:run`.
- Open <https://myshop.test>.

## WordPress

```bash
mkdir myshop && cd myshop
lodev create --type wordpress
lodev start
lodev wp core download
lodev wp config create --dbname=myshop --dbuser=root --dbpass=root --dbhost=mysql
lodev wp core install --url=https://myshop.test --title=myshop --admin_user=admin --admin_email=admin@example.com
```

- With an existing site, clone it instead and skip `core download`. `lodev create` detects it by `wp-login.php`, `wp-config.php` or `wp-includes`.
- Services: MySQL. Docroot: the project root.
- Cron: `lodev config --cron=true`, then `lodev restart`, runs `wp cron event run --due-now`.
- Open <https://myshop.test>.

## Next.js

```bash
git clone <your-repo> myshop && cd myshop
lodev create                         # detected by next.config.ts, .js or .mjs
lodev start                          # installs the packages, then runs the dev script
```

- No shared services, no PHP version, no docroot. Needs `webserver: nginx`.
- Add `allowedDevOrigins: ["myshop.test"]` to `next.config.*`, or Next.js blocks its dev assets.
- Open <https://myshop.test>. Package manager, port and production mode: see [Next.js](../usage/nextjs.md).

## PHP

```bash
cd myshop
lodev create                         # any folder that is none of the types above
lodev start
```

- Services: MySQL. Docroot: the project root; `--docroot` changes it.
- Cron has no default job: set `cron_jobs`. See [Cron](../configuration/cron-daemons.md#cron).
- Open <https://myshop.test>.
