---
title: "Customizing the shared services"
description: "Tune the shared MySQL, Redis, OpenSearch, Elasticsearch and other services."
sidebar:
  label: Shared services
  order: 8
---

Change the shared services' settings, add services, and give them HTTPS routes.

## MySQL and MariaDB settings

- The files are `~/.lodev/services/mysql/lodev.cnf` and `~/.lodev/services/mariadb/lodev.cnf`.
- They are mounted as `/etc/mysql/conf.d/zz-lodev.cnf`.
- Nothing is set in them: the server's defaults apply. They hold commented-out examples. Defaults worth knowing:
  - MySQL 8.0: `sql_mode` includes `ONLY_FULL_GROUP_BY`, `max_allowed_packet` is 64M, `caching_sha2_password`, binary logs rotate at 1G and are kept 30 days.
  - MariaDB 11.4: `sql_mode` without `ONLY_FULL_GROUP_BY`, `max_allowed_packet` is 16M.
- The first line, `# lodev-generated: delete this line to manage this file yourself`, lets lodev rewrite the file on every `lodev service start`.
- To change a setting:
  1. Delete that first line, or lodev overwrites your edit.
  2. Uncomment an example, or add your own under `[mysqld]`.
  3. Run `docker restart lodev-mysql` (or `lodev-mariadb`).
- A file an older lodev wrote, with its settings (`sql_mode` without `ONLY_FULL_GROUP_BY`, `max_allowed_packet=500M`, 8-hour timeouts, `mysql_native_password`, 10-day binlogs), is replaced on the next `lodev service start` if you never edited it.
  - It is kept as `lodev.cnf.bak-<time>` next to it, and lodev prints a warning naming it.
  - To keep those settings, copy them into the new file and delete its first line.
  - The database keeps the old settings until its container restarts.
- An older lodev's file you edited is yours: it is left as it is, and lodev warns on each `lodev service start`. To take the new file, move yours aside and run `lodev service start`.

## Elasticsearch for older apps

- OpenSearch 2 rejects typed mappings (`include_type_name`, `/<index>/<type>/_mapping`). Magento 2.4.4 sends them with both its `elasticsearch7` and `opensearch` engines, so its reindex fails with `no handler found for uri [.../document/_mapping]`.
- Such a project uses the opt-in `elasticsearch` service instead: Elasticsearch `7.17.28`, with the same analysis-icu and analysis-phonetic plugins as OpenSearch.
- Put `elasticsearch` in the project's `services` in place of `opensearch` (not both), then `lodev restart`. In Magento, set the engine's host to `elasticsearch`, port `9200`. `lodev db-import` does it for you.
- `OPENSEARCH_HOST` in the project container follows: it is `elasticsearch` for such a project.
- They run side by side: projects on OpenSearch are unaffected.
- `lodev create` picks `elasticsearch` for a Magento project when the global config has `opensearch` off and `elasticsearch` on.
- Settings: `versions.elasticsearch` (a full version, Docker Hub has no `7` tag), `memory.elasticsearch`, `mount_paths.elasticsearch`.
- Keep it on 7.x: Elasticsearch 8 rejects typed mappings too. `lodev service enable`, and `lodev start` when it starts the service for a project, warn when `versions.elasticsearch` is 8 or newer, or `versions.opensearch` is 2 or newer.

## Extra compose files

- Put compose files in `~/.lodev/services/`, named `*.compose.yml` (or `.yaml`).
- `lodev service start` merges them in name order, over the generated `services.compose-base.yaml`.
- The result is `services.compose-full.yaml`. Every `lodev service` command uses it.
- If a file does not merge, `service start` fails. It keeps the last good `services.compose-full.yaml`.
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
