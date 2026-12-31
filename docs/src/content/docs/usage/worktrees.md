---
title: "Git worktrees and copies"
description: "Run several copies of one project side by side."
sidebar:
  label: Worktrees
  order: 9
---

A git worktree, second clone or plain copy of a project needs its own name before lodev runs it.

## Set up a copy

```bash
git worktree add ../shop-feature feature
cd ../shop-feature
lodev create --from=shop                 # https://shop-feature.test, database shop_feature
lodev start --no-hooks                   # no vendor/ yet, so hooks would fail
lodev composer install
lodev snapshot create wt -p shop         # the original's data...
lodev restart --seed-snapshot=~/.lodev/snapshots/shop/wt   # ...loaded into the copy's database
```

- `--from` takes the name of a project in `lodev list`. Run it in the copy's top folder, which can be a worktree, a clone or a plain copy.
- The copy is named after its folder; `--name` picks another name.
- Its container, certificate, volumes and database are its own. Both projects run at once.
- Loading another project's snapshot points the data's URLs at the copy, as `lodev db-import` does. Do it after `composer install`: it runs `bin/magento` or `wp`. Magento store views on a subdomain keep it: `en.shop.test` becomes `en.shop-feature.test`.
- If you stop at a question or an error, run the same command again: it only adds what is missing.

To let a coding agent do this, give it the [worktree instructions](./ai-agents.md#working-in-git-worktrees).

## What `create --from` writes

- `.lodev/`: each file of the original's that this folder lacks. Files already there, such as the branch's own, are kept, and a branch with its own `.lodev/` does not get back files it deleted. Copied files point at the copy: the original's containers (`lodev-shop-web`, `lodev-shop-solr-1`) and first domain, with its subdomains, are replaced. Files git tracks are copied as they are, since a commit would reach the original; lodev warns about containers they name.
- `.lodev/config.local.yaml`: the copy's `name` and `domains`. Git ignores it, so the branch stays clean.
  - The first domain becomes `<name>.<tld>`; `en.shop.test` becomes `en.shop-feature.test`.
  - A domain that is not under the first one stays the original's, with a warning.
  - `domains` in another override file, such as `config.staging.yaml`, would win: lodev names the file to change.
- The app's config file, when this folder has none (one from `cp -R` is kept, with a warning about values it shares). The original's file is only read:

| Type | File | Changed values |
|---|---|---|
| Magento | `app/etc/env.php` | database name (another database in a second connection is kept), cache `id_prefix` (a warning when Redis is used without one) |
| WordPress | `wp-config.php` in the docroot, or one level up | `DB_NAME` |
| Laravel | `.env` | `APP_URL`, `REDIS_PREFIX`, the database in `DB_URL` (the container's `DB_DATABASE` already wins) |

The original's first domain is replaced in these files too, such as in `SESSION_DOMAIN` or `WP_HOME`.

`lodev start` and `restart` stop in a copy that would use another database, before any hook can change the original's data:

- `env.php` or `wp-config.php` names another one. In a committed `wp-config.php`, use `getenv('DB_DATABASE')`: it is right in every copy.
- `DB_DATABASE` in `environment:`, `.lodev/.env` or `~/.lodev/.env` is another one: `lodev dotenv set --db-database=shop_feature` sets the copy's own.
- `DB_URL` or `DATABASE_URL` in `.env` (Laravel, Symfony, Prisma; also `.env.local`, except for Laravel) names another one on lodev's MySQL or MariaDB. For a committed `.env`, set it in `.lodev/.env`, which wins.
- Laravel's `bootstrap/cache/config.php` was cached with another project's (`cp -R` after `artisan optimize`): delete it.

`vendor/`, `node_modules/` and media are not copied: install them in the copy.

## Remove a copy

```bash
lodev remove --db
cd .. && git worktree remove shop-feature
```

## Limits

- Git does not work in the copy's web container: a worktree's `.git` names a folder on your machine. Run git on the host.
- An [extra service](../extending/extra-services.md) keeps a fixed `container_name`, and a `VIRTUAL_HOST` that is not under the original's first domain. Only one project can use them: change them in the copy (lodev names them).
- Committed files that name a domain, such as an nginx `map $http_host`, do not know the copy's domains.
- RabbitMQ queues are shared, unless the app uses a virtual host of its own.
- Redis prefix constants in `wp-config.php` are copied as they are.
- Bedrock keeps its database name in its own `.env`: copy the file and change `DB_NAME` by hand. `lodev start` stops while it names another one.
- A `wp-config.php` that leaves `DB_NAME` to another file, and commands that name a database themselves (`mysql shop -e ...` in a hook), are not checked. lodev warns about the first.
- An extra service in both projects, such as `solr`: [each reaches its own](../extending/extra-services.md#same-service-name-in-two-projects), once this lodev has started both. lodev warns when an older one started the original: run `lodev restart shop`.
- While the original has a branch without `.lodev/config.yaml` checked out, a copy that never ran `lodev create --from` is not recognized as one.
- A worktree inside the original's folder that has no `.lodev/` counts as the original until you run `lodev create --from`.

## A copy without its own name

Containers and databases are named after the project's `name`, so a copy with the same name would act on the original's.

- In such a folder, commands that use the project of the current folder stop: `... is a copy of project shop (...)`. Run `lodev create --from` there.
- That covers `exec`, `ssh`, `logs`, `stop`, `remove`, `db-export`, `db-import`, `snapshot`, `describe`, `xdebug`, `dotenv`, `phpstorm`, `url` and every [custom command](../extending/custom-commands.md) (`lodev composer`, `lodev magento`, `lodev tableplus`...).
- Another project you name on the command line still works: `lodev stop other`.
- A copy that lost its `config.local.yaml` or `.lodev/` (`git clean -fdx` deletes them) has the original's name again, and the same commands stop, also with its name (`lodev stop shop-feature`). `lodev create --from` repairs it: same name, same database, also when the original is no longer in `lodev list`.
