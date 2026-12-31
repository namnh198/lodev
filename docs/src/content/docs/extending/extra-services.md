---
title: "Extra services"
description: "Add your own compose services to a project."
sidebar:
  label: Extra services
  order: 1
---

Add your own containers to one project, next to its web container.

## Adding a service

- Any `.lodev/*.compose.yml` (or `.yaml`) is merged into the project's compose stack.
- The merged file is `.lodev/lodev.compose-full.yml`. It is generated and git-ignored.

```yaml
# .lodev/redis-commander.compose.yml
services:
  redis-commander:
    image: rediscommander/redis-commander
    environment: [REDIS_HOSTS=local:redis:6379]
    networks: [lodev, default]   # lodev: reach redis/mysql; default: talk to web
```

- Do not name an extra service `mysql`, `redis`, `valkey`, `opensearch`, `mailpit` or `phpmyadmin`. It would collide with the shared ones on the `lodev` network.
- `lodev create` scaffolds `example.compose.yml.example`.

## Restarting a service

- `lodev restart -s redis-commander` recreates only that service, after you change its compose file or image. Web keeps running, and no hooks run.
- Name several with commas: `lodev restart -s solr,worker`. It works with a project name too: `lodev restart shop -s solr`.
- A list with `web` in it runs the full `lodev restart`, hooks included.
- A shared service name (`mysql`, `redis`...) fails: those restart with `lodev service start`. An unknown name fails with the project's service names.
- `-s` cannot be combined with `--all`.

## Reaching the web container

- On the `lodev` network, the web container is `lodev-<name>-web`.
- `web` also works from a service on the `lodev` network: lodev points it at its own project's web container.

## Same service name in two projects

- Service names always mean the project's own services: with a `solr` in two running projects, each reaches its own. lodev links them in the merged file (`external_links`), so this works on every Docker Engine.
- While a project's own `solr` is stopped, the name is not found. It never falls back to the other project's.
- Each project needs one `lodev restart` for this if an older lodev started it, and after you add a service.
- Exceptions:
  - A project without a `solr` of its own that asks for `solr` still reaches another project's.
  - `aliases:` you set yourself on the `lodev` network can clash with another project's.
  - With `deploy.replicas`, the name reaches the first replica only.
- From another project, use the container name: `lodev-<project>-solr-1`.

## HTTPS route

An extra service gets an HTTPS route with `VIRTUAL_HOST` and `VIRTUAL_PORT`, set in its `environment:`:

- `VIRTUAL_HOST`: one host, or a comma-separated list. Each ends in your TLD.
- `VIRTUAL_PORT`: the container port. Default 80.
- `networks: [lodev, default]` is required. Traefik reaches the service on `lodev`, as `lodev-<project>-<service>-1` (or its `container_name`).

```yaml
# .lodev/adminer.compose.yml
services:
  adminer:
    image: adminer
    networks: [lodev, default]
    environment:
      VIRTUAL_HOST: adminer.test          # one host, or several: a.test,b.test
      VIRTUAL_PORT: "8080"                # container port; default 80
```

What `lodev start` does with those hosts:

- Adds them to the project's certificate, `/etc/hosts` and the web container's `extra_hosts`.
- Fails if another project or a shared service already uses one.
- Writes the project's routes to `~/.lodev/traefik/p-<project>.yaml`.
- `stop`, `remove` and `poweroff` delete that file.
- `traefik.*` labels are ignored, because Traefik reads route files, not the Docker socket. Use `VIRTUAL_HOST` and `VIRTUAL_PORT` instead.
