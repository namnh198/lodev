---
title: "How lodev works"
description: "The shared stack, the web container, the path of a request, where files live and a project's life."
sidebar:
  label: How lodev works
  order: 1
---

How the parts of lodev fit together, in one read; each section links to the page with the detail.

```mermaid
flowchart LR
  browser["Browser<br/>https://shop.test"] -->|"/etc/hosts: 127.0.0.1"| traefik
  subgraph stack["Shared stack (network lodev)"]
    traefik["lodev-traefik<br/>HTTPS, mkcert cert"]
    db[("lodev-mysql / lodev-mariadb")]
    other["lodev-redis, lodev-opensearch,<br/>lodev-mailpit, ..."]
  end
  subgraph project["Project shop"]
    web["lodev-shop-web<br/>nginx or apache + PHP-FPM"]
  end
  traefik -->|"http :80"| web
  web --> db
  web --> other
  folder[/"Project folder"/] -. bind mount .-> web
```

## Shared stack and web container

- One shared stack runs for all projects: `lodev-traefik`, plus by default `lodev-mysql`, `lodev-redis`, `lodev-opensearch`, `lodev-mailpit` and `lodev-phpmyadmin`. Others (MariaDB, RabbitMQ, MongoDB, ...) are opt-in.
- Each project gets one web container, `lodev-<name>-web`, with PHP and nginx or apache.
- They all join the Docker network `lodev`, so a project reaches `mysql`, `redis` and the others by name.
- `lodev start` starts the shared services a project needs when they are not running.
- Details: [shared services](../configuration/shared-services.md), [PHP and the web image](../configuration/php.md).

## Request path

1. `lodev start` adds the project's domains to `/etc/hosts`, pointing at `127.0.0.1`.
2. Traefik listens on `127.0.0.1` ports 80 and 443. Port 80 redirects to HTTPS.
3. Traefik serves the project's mkcert certificate and forwards to `lodev-<name>-web` on port 80 (or to [Varnish](./varnish.md) first).
4. nginx or apache in the web container hands PHP requests to PHP-FPM.

- A stopped project has no route: Traefik answers 404.
- Details: [domains](../configuration/domains.md), [HTTPS routes](../configuration/shared-services.md#https-routes).

## Files and data

- Your project folder is bind-mounted into the web container (at `/app` by default): edit on the host, the site sees it.
- On macOS, [performance mode](./performance.md) keeps some folders (`node_modules`, Magento's `var` and `generated`, ...) in a Docker volume instead, for speed.
- Databases live in the shared MySQL or MariaDB, one database per project, in Docker volumes that outlive the containers.
- `.lodev/` in the project holds its config (`config.yaml`), hooks and the files lodev generates.
- `~/.lodev/` holds the global config, the project list, certificates, Traefik routes and snapshots.
- Details: [project config](../configuration/project.md), [global config](../configuration/global.md#project-homes-and-data-folders).

## Project lifecycle

```mermaid
flowchart LR
  create["lodev create"] --> start["lodev start"] --> stop["lodev stop"] --> remove["lodev remove"]
  stop -->|"lodev start"| start
```

- `lodev create` writes `.lodev/config.yaml` and registers the project in `~/.lodev/projects.json`.
- `lodev start` renders the compose files, sets up the certificate and `/etc/hosts`, runs `docker compose up`, adds the Traefik route, then runs the `post-start` [hooks](../extending/hooks.md).
- `lodev stop` removes the containers and the route. Volumes and databases stay.
- `lodev remove` removes the container, hosts entries and certificate, then asks before deleting the project's data.
- Details: [commands](./commands.md).
