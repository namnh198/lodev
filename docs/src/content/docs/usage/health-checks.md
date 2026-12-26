---
title: "Health checks"
description: "What lodev doctor and the health checks verify."
sidebar:
  label: Health checks
  order: 8
---

Every container has a Docker healthcheck. `lodev start` and `lodev service start` wait for it.

## Waiting

- The wait shows two blocks, one line per container:
  - `Shared services`: traefik, the enabled services and every shared service the project uses (even one off globally), each once.
    When they already run, only the services the project uses.
  - `Project <name>`: the web container, after `docker compose up`.

```
■  Shared services
│  ◇ lodev-traefik healthy
│  ■ lodev-mysql unhealthy
```

- A line spins while it waits, then turns into `◇ … healthy` or `■ … unhealthy`.
- Piped output, CI, and `LODEV_DEBUG=1` print one plain line per change instead.
- The wait lasts up to `container_timeout` (default 120s).
- lodev gives up at once when a container exits, keeps restarting or turns unhealthy.
- It then prints the last check and where to look:

```
lodev-shop-web is unhealthy: /app:OK nginx:OK php-fpm:FAILED phpstatus:FAILED
Check:
  lodev logs -s web
  docker logs lodev-shop-web
  docker inspect --format "{{ json .State.Health }}" lodev-shop-web
```

## What the web container checks

`lodev-healthcheck` in the web container checks:

- the project mount (`.lodev/config.yaml` readable)
- the webserver and php-fpm
- PHP through the webserver: `curl http://127.0.0.1/phpstatus`
  - served on 127.0.0.1 whatever the project's webserver config; other paths on 127.0.0.1 still reach the project

Exceptions:

- [nextjs](./nextjs.md): the Next server accepts connections on `container_port` (`nextjs:OK`), instead of `phpstatus`.
  - So `lodev start` waits for the install and the dev server (or the build), not a site that still answers 502.
- `webserver: none`: only the mount and the PHP CLI.

## Shared services

Each shared service has its own check, for example:

- `SHOW DATABASES` for MySQL
- `redis-cli ping` for Redis, `valkey-cli ping` for Valkey
- `_cluster/health` for OpenSearch
- `readyz` for Mailpit
