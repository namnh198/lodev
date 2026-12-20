---
title: "Next.js"
description: "Run a Next.js front end next to the PHP back end."
sidebar:
  label: Next.js
  order: 6
---

Runs a Next.js app behind its own domain, next to the PHP back end.

## Setup

- `type: nextjs` serves the app at `https://<name>.test`, without `:3000`.
- `lodev create` picks it when the project root has `next.config.ts`, `next.config.js` or `next.config.mjs` (checked after Magento, Laravel and WordPress).
  - It gives the project no shared services, and asks no PHP version or docroot.
- It needs `webserver: nginx`.
- `nextjs` is reserved: not usable as a `web_extra_daemons` name.

## Package manager

The lockfile picks the package manager, on every start. The first file present wins:

- `pnpm-lock.yaml` → pnpm
- `yarn.lock` → yarn
- `package-lock.json` → npm
- none → pnpm

With `performance_mode: bind`, `node_modules` (when there is a `package.json`) and `.next` live in the `lodev-<name>-cached` volume and start empty ([Performance mode](./performance.md)). The container's Linux packages never land in your host folders.

## The `nextjs` daemon

On start, lodev adds a [daemon](../configuration/cron-daemons.md#daemons) named `nextjs`; its output is in `lodev logs`. It installs the dependencies, then runs your `dev` script on `container_port` (default 3000).

| Lockfile | Install | Then |
|---|---|---|
| `pnpm-lock.yaml` | `pnpm install --frozen-lockfile` | `PORT=3000 exec pnpm run dev` |
| `yarn.lock` | `yarn install` | `PORT=3000 exec yarn run dev` |
| `package-lock.json` | `npm ci` | `PORT=3000 exec npm run dev` |
| none | `pnpm install` | `PORT=3000 exec pnpm run dev` |

### When the install is skipped

The install is skipped when none of these changed since the last successful install:

- the lockfile, `package.json`, `pnpm-workspace.yaml`, `.npmrc` or `.yarnrc.yml`
- the Node version or the install command
- the package manager's record of its last install: `node_modules/.modules.yaml`, `.package-lock.json`, `.yarn-integrity`, `.yarn-state.yml`, yarn PnP's `.pnp.cjs`, or `.yarn/install-state.gz`

The log then says `lodev: dependencies unchanged since the last install; skipping …`.

The install state lives in `node_modules/.lodev-install`, so a new or emptied `node_modules`, or an install run on the host, installs again.

To force an install (e.g. after deleting part of `node_modules`):

1. Delete `node_modules/.lodev-install`.
2. Run `lodev restart`.

### Production mode

Set `NODE_ENV=production` through `environment:` or `.lodev/.env`, then `lodev restart`. The daemon then builds and serves:

- `<pm> run build && PORT=3000 exec <pm> run start`
- `preview` replaces `start` when `package.json` has no `start` script.
- The install still runs with `NODE_ENV=development`, so `next build` has its devDependencies (TypeScript, `@types/*`).
- A build can outlast the default `container_timeout` (120s). Raise it in `~/.lodev/config.yaml` when `lodev start` reports the container not healthy in time.

## Port and proxy

- `PORT` is `container_port`, e.g. `lodev config --container-port=4000`, then `lodev restart`.
- `container_port` must not be 80, and no `web_extra_exposed_ports` entry may use it. Other project types accept only 80.
- nginx keeps listening on 80. The generated `.lodev/nginx-webserver.conf` proxies every request to the port, websockets included (HMR).
  - Delete its marker line to take it over.

## Taking over the script

- `.lodev/daemons/nextjs.sh` starts with `# lodev-generated: delete this line to manage this file yourself`.
- Delete that line to run your own command, e.g. `exec bun dev`. It must serve `container_port`.
- lodev then prints `.lodev/daemons/nextjs.sh is user-managed; not regenerating` on start.
- lodev never rewrites or deletes the file, and stops git-ignoring it so you can commit it.

## Environment

- The web container gets `NODE_EXTRA_CA_CERTS=/etc/lodev/rootCA.pem`, so server-side `fetch` trusts other lodev projects' https domains (e.g. `https://magento2.test/graphql`).
- `environment:` or `.lodev/.env` can override it.

## Repo commands

The [commands the repo runs](../extending/repo-commands.md) list the nextjs entry as:

- `nextjs: <install> && <pm> run dev, or with NODE_ENV=production <pm> run build && <pm> run start`
- It shows the `dev`, `build` and `start` scripts from `package.json`; a missing one shows as `none`.
- `preview` replaces `start` when only that script exists.

## Start-time warnings

`lodev start` warns when:

- `performance_mode` is `none`, the host is not Linux, and the project has `node_modules` or `.next`: the container installs Linux packages into them.
- The root `next.config.*` does not mention the first domain: Next.js blocks its dev assets on other hosts. Add `allowedDevOrigins: ["<name>.test"]` to it.

lodev never edits `next.config.*` or `package.json`.
