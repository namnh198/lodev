---
title: "Customizing the shared services"
description: "Tune the shared MySQL, Redis, Valkey, OpenSearch, Elasticsearch and other services."
sidebar:
  label: Shared services
  order: 8
---

Change the shared services' settings, add services, and give them HTTPS routes.

## MySQL and MariaDB settings

- The files are `~/.lodev/services/mysql/lodev.cnf` and `~/.lodev/services/mariadb/lodev.cnf`.
- They are mounted as `/etc/mysql/conf.d/zz-lodev.cnf`.
- They set nothing, so the server's defaults apply; they hold commented-out examples. Defaults worth knowing:
  - MySQL 8.0: `sql_mode` includes `ONLY_FULL_GROUP_BY`, `max_allowed_packet` is 64M, `caching_sha2_password`, binary logs rotate at 1G and are kept 30 days.
  - MariaDB 11.4: `sql_mode` without `ONLY_FULL_GROUP_BY`, `max_allowed_packet` is 16M.
- While the first line is `# lodev-generated: delete this line to manage this file yourself`, lodev rewrites the file on every `lodev service start`.
- To change a setting:
  1. Delete that first line, or lodev overwrites your edit.
  2. Uncomment an example, or add your own under `[mysqld]`.
  3. Run `docker restart lodev-mysql` (or `lodev-mariadb`).
- A file an older lodev wrote (`sql_mode` without `ONLY_FULL_GROUP_BY`, `max_allowed_packet=500M`, 8-hour timeouts, `mysql_native_password`, 10-day binlogs):
  - Never edited: the next `lodev service start` replaces it, keeps it as `lodev.cnf.bak-<time>` next to it, and warns naming it. To keep those settings, copy them into the new file and delete its first line. The database keeps them until its container restarts.
  - Edited: it is yours and left as it is; lodev warns on each `lodev service start`. To take the new file, move yours aside and run `lodev service start`.

## Elasticsearch for older apps

- OpenSearch 2 rejects typed mappings (`include_type_name`, `/<index>/<type>/_mapping`). Magento 2.4.4 sends them with both its `elasticsearch7` and `opensearch` engines, so its reindex fails with `no handler found for uri [.../document/_mapping]`.
- Such a project uses the opt-in `elasticsearch` service instead: Elasticsearch `7.17.28`, with the same analysis-icu and analysis-phonetic plugins as OpenSearch.
- Put `elasticsearch` in the project's `services` in place of `opensearch` (not both), then `lodev restart`.
- In Magento, set the engine's host to `elasticsearch`, port `9200`. `lodev db-import` does it for you.
- `OPENSEARCH_HOST` in the project container is then `elasticsearch`.
- Both run side by side: projects on OpenSearch are unaffected.
- `lodev create` picks `elasticsearch` for a Magento project when the global config has `opensearch` off and `elasticsearch` on.
- Settings: `versions.elasticsearch` (a full version, Docker Hub has no `7` tag), `memory.elasticsearch`, `mount_paths.elasticsearch`.
- Keep it on 7.x: Elasticsearch 8 rejects typed mappings too.
- `lodev service enable`, and `lodev start` when it starts the service for a project, warn when `versions.elasticsearch` is 8 or newer, or `versions.opensearch` is 2 or newer.

## Valkey instead of Redis

- From 2.4.8 on, Magento's system requirements list Valkey, not Redis: Valkey 8 for 2.4.8, Valkey 9 for 2.4.9. Redis keeps working and stays lodev's default.
- Valkey speaks the Redis protocol on the same port, `6379`.
- Put `valkey` in the project's `services` in place of `redis` (not both), then `lodev restart`: `lodev config --remove-services=redis --add-services=valkey`.
- `REDIS_HOST` in the project container is then `valkey`. Laravel reads it, unless the project's `.env` sets its own.
- Both run side by side: projects on Redis are unaffected.
- `lodev create` picks `valkey` instead of `redis` when the global config has `redis` off and `valkey` on.
- Settings: `versions.valkey` (default `8`, one version for every project), `mount_paths.valkey`.
- Valkey starts empty. It cannot read the data of `redis:7`, so do not point `mount_paths.valkey` at a Redis folder. Sessions and queued jobs left in Redis do not move.

lodev does not edit Magento's `app/etc/env.php`. Point it at Valkey yourself, with Magento's `redis` options and the host `valkey`:

```bash
lodev magento setup:config:set \
  --cache-backend=redis --cache-backend-redis-server=valkey --cache-backend-redis-db=0 \
  --page-cache=redis --page-cache-redis-server=valkey --page-cache-redis-db=1 \
  --session-save=redis --session-save-redis-host=valkey --session-save-redis-db=2
```

Magento 2.4.9 also has `valkey` options (2.4.8 has none). Do not use `--session-save=valkey`: 2.4.9 ignores its `--session-save-valkey-host` and writes `127.0.0.1`.

## Extra compose files

- Put compose files in `~/.lodev/services/`, named `*.compose.yml` (or `.yaml`).
- `lodev service start` merges them in name order, over the generated `services.compose-base.yaml`.
- The result is `services.compose-full.yaml`. Every `lodev service` command uses it.
- If a file does not merge, `service start` fails and keeps the last good `services.compose-full.yaml`.
- `service start` writes `example.compose.yml.example` there. It never overwrites it.
- Services your files add show in `lodev list` and `lodev service status` once `service start` has merged them.

Example, `~/.lodev/services/opensearch.compose.yml`:

```yaml
services:
  opensearch:
    mem_limit: 3g
```

## HTTPS routes

To give a service an HTTPS route:

- Set `VIRTUAL_HOST` in its `environment:`. It is comma-separated, and each host ends in your TLD.
- If the service does not listen on port 80, set `VIRTUAL_PORT` too.
- Add `networks: [lodev, default]` to the service.

What `lodev service start` does with the routes:

- It writes the routes of the running services to `~/.lodev/traefik/lodev-services.yaml`.
- It adds the hosts to the certificate and to `/etc/hosts`.
- It fails if a project already uses one of the hosts.
- `traefik.*` labels are ignored, because Traefik no longer reads the Docker socket.

Example, `adminer`:

```yaml
services:
  adminer:
    image: adminer
    networks: [lodev, default]
    environment: {VIRTUAL_HOST: adminer.test, VIRTUAL_PORT: "8080"}
```

## Files in `~/.lodev/traefik/`

- lodev owns `certs.yaml`, `lodev-services.yaml` and `p-*.yaml`.
- Any other `*.yaml` there is yours, e.g. middlewares or path rules.
- Traefik loads your files. lodev never writes or deletes them.
