---
title: "Quick start"
description: "Create and start your first lodev project, then open its site and reach its database."
sidebar:
  label: Quick start
  order: 2
---

Create a project, start it, open the site and reach the database.

## First run

The first `lodev` command (except `help`, `version`, `completion` and `self-upgrade`) sets lodev up in `~/.lodev`:

- `config.yaml` with the defaults
- `projects.json`
- `data/`
- the pinned `docker-compose` and `docker-buildx` in `bin/`, checked against the sha256 lodev ships (not a checksum file fetched next to them)
- the local CA in `rootCA/`, only without mkcert and with Docker running

Without Docker, these commands stop with `Docker is not running: start Docker Desktop (or the docker service) and try again`:

- `start`, `stop`, `restart`, `remove`, `ssh`, `exec`, `logs`, `xdebug`
- `service …`, `poweroff`, `clean`
- `db-export`, `db-import`, `snapshot create|restore`

## 1. Start the shared services

```bash
lodev service start          # Traefik, MySQL, Redis, OpenSearch, Mailpit, phpMyAdmin
```

## 2. Create and start the project

```bash
cd ~/Sites/myshop
lodev create                 # detects Laravel, WordPress, Magento, Next.js or plain PHP
lodev start                  # → https://myshop.test
```

The steps for each project type are in [CMS Quickstart](./cms-quickstart.md).

- `lodev create` lists the commands the repo runs and asks you to approve them. See [commands the repo runs](../extending/repo-commands.md).
- `lodev start` asks for your sudo password when `/etc/hosts` needs the project's `.test` names: the first time, and when a domain changes.
- Name the project to run from any folder: `lodev start myshop`. Also works for `stop`, `restart`, `remove` and `ssh`.
- Run a tool in the web container with `lodev magento setup:upgrade`, or any command with `lodev exec <cmd>`.

Long steps print in their own collapsing block:

- Steps: each `docker compose` step of `lodev start` (`up`, `down`), each image pull or build, each database dump or import (`db-export`, `db-import -f -`, `snapshot`, seeding), Magento's `cache:flush` after an import, `lodev clean`'s build cache prune (which keeps its "Total reclaimed space" line), and each hook.
- A block also holds what the database client prints.
- On a terminal it shows the last 5 output lines under a header counting the elapsed seconds, then collapses to `◇ compose up lodev-myshop [12s]`.
  - A compose block keeps one line per container: `started` or `running` after `up`, `removed` after `down`.
- A failure shows `■` and the full output.
- `LODEV_DEBUG=1` prints the raw output instead.
- Blocks go to stderr, so `lodev exec … > file` keeps only the command's output.

## 3. Open the site and the tools

- `lodev url` prints the project's URL.
- `lodev open` opens it in the browser.
- `lodev describe` lists the project's URLs, services and credentials.

Shared tools:

- Traefik dashboard: <http://localhost:10999>
- phpMyAdmin: <https://phpmyadmin.test>
- Mailpit: <https://mailpit.test>
- RabbitMQ: <https://rabbitmq.test> (guest/guest), once RabbitMQ is enabled
- Mongo Express: <https://mongo.test>, once it is enabled
  - MongoDB login is `root/root`
  - Web containers get `MONGODB_URI`

All ports listen on `127.0.0.1` only.

## 4. Reach the database

- The database is named after the project, `-` replaced by `_`: `myshop` → `myshop`, `my-shop` → `my_shop`.
- Login: `root`, password `root`. `lodev describe` prints both.

Inside the project container, the connection is already set:

- `DB_HOST=mysql` (`mariadb` for a project that uses MariaDB)
- `DB_PORT=3306`
- `DB_DATABASE=<database>`
- `DB_USERNAME=root`
- `DB_PASSWORD=root`

Load or save a dump. No port has to be published:

```bash
lodev db-import -f dump.sql  # into the project's database
lodev db-export              # writes myshop-<time>.sql
```

`lodev tableplus` (also `sequelace`, `dbeaver`, `mysqlworkbench`, `tablepro`) opens the project's database in that app:

- On OrbStack and Linux it connects to the database container directly, with no port to publish.
- On Docker Desktop it starts a temporary forwarder container (`lodev-mysql-forward`, `lodev-mariadb-forward`) that publishes the database on a random `127.0.0.1` port.
- The next command reuses the forwarder. It exits after 30 minutes without a connection, or at `lodev service stop`.

To connect a GUI client by hand, use the `Host:` address `lodev describe` prints for the database (on OrbStack, `lodev-mysql.orb.local:3306`). Docker Desktop has none; for a fixed address:

1. Publish the MySQL port and apply it:

```bash
lodev config-global --mysql-port=3306
lodev service start
```

2. Connect to `127.0.0.1`, port `3306`, user `root`, password `root`.

## Other services in the project container

- `REDIS_HOST=redis` (`valkey` when the project uses that service)
- `OPENSEARCH_HOST=opensearch` (`elasticsearch` when the project uses that service)
- `MAIL_HOST=mailpit`, `MAIL_PORT=1025`. PHP `mail()` goes to Mailpit.

If something does not start or answer, see [troubleshooting](./troubleshooting.md). For every key of
the project's config, see [project config](../configuration/project.md).
