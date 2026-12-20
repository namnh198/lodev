---
title: "Performance mode"
description: "Trade file-sync safety for speed on bind mounts."
sidebar:
  label: Performance
  order: 3
---

Keeps some project folders in a Docker volume, which is faster than the bind mount, on macOS.

## Setting the mode

- Default: `bind` on macOS (slow bind mounts), `none` on Linux.
- Per project: `lodev config --performance-mode=bind|none`. For all projects: `lodev config-global --performance-mode=...`.
- An empty value (`""`) falls back: project, then global, then the OS default.
- `bind` needs Docker Engine 26 or later. With an older engine `lodev start` stops: upgrade Docker or set the project to `none`.

## Folders kept in the volume

All of a project's folders share one volume, `lodev-<name>-cached`, one subfolder per folder (`pub/media` → `pub-media`).

| Type | Folders in the volume |
|---|---|
| magento | `var`, `generated`, `node_modules`* |
| nextjs | `node_modules`*, `.next` |
| laravel, wordpress, php | `node_modules`* |

\* only when `package.json` exists at the project root.

## Your own folders

- `volume_dirs` adds your own folders, e.g. `lodev config --add-volume-dirs=pub/media`.
- Laravel's `storage` holds real data, so it stays on the bind mount unless you add it to `volume_dirs`.
- Each `volume_dirs` entry must be:
  - a relative path of A-Z, a-z, 0-9, `.`, `_` and `-` segments
  - not `.lodev`
  - not inside another folder in the volume
  - the only one mapping to its subfolder, `<folder with / as ->`

## What to expect

- `lodev start` creates the volume before the containers, labelled `lodev.project=<name>`. A `lodev-<name>-cached` volume without that label stops the start.
- Each start fills the subfolders the volume lacks, from the first that applies:
  1. the folder's volume from an older lodev, `lodev-<name>-<folder with / as ->`, if it has the project's label
  2. the host folder, for `volume_dirs` folders only
  3. nothing: the type's folders (`var`, `generated`, `node_modules`, `.next`) start empty
- It prints what each filled folder got.
- A subfolder already in the volume is left alone.
- If filling fails, `lodev start` stops; the next start tries again.
- A folder that is a symlink on the host is skipped, with a warning.
- The host no longer sees what the container has in these folders:
  - Read logs with `lodev logs` or `lodev exec tail`.
  - Host-side `npm`, or IDE indexing of `generated/`, needs `performance_mode: none`.
  - Files the container writes into a seeded folder (e.g. uploads in `pub/media`) live only in the volume.
- `lodev describe` shows the effective mode and folders.

## Removing volumes

- `lodev remove` deletes the project's volumes, after asking. `--keep-data` keeps them.
- `lodev clean` deletes volumes of projects lodev no longer knows.
- Switching to `none` leaves the volume.
- An older lodev's per-folder volumes stay after their content is copied; `lodev start` lists them as unused volumes.
  - `lodev clean` deletes them once the project has its `lodev-<name>-cached` volume and no container mounts them. The cached volume stays.
- Dropping a folder from `volume_dirs` leaves its subfolder. `lodev start` lists it in `unused folders in lodev-<name>-cached: …`; nothing is deleted.
