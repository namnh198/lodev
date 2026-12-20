---
title: "Performance mode"
description: "Trade file-sync safety for speed on bind mounts."
sidebar:
  label: Performance
  order: 3
---

Keeps some project folders in a Docker volume, which is faster than the bind mount, on macOS.

## Setting the mode

- `performance_mode: bind` is the default on macOS, where bind mounts are slow. Linux defaults to `none`.
- Set it per project: `lodev config --performance-mode=bind|none`.
- Or for all projects: `lodev config-global --performance-mode=...`.
- An empty value (`""`) goes back to the next level: project, then global, then the OS default.
- `bind` needs Docker Engine 26 or later. With an older engine, `lodev start` stops: upgrade Docker or switch the project to `none`.

## Folders kept in the volume

All of a project's folders share one volume, `lodev-<name>-cached`, one subfolder per folder (`pub/media` → `pub-media`).

| Type | Folders in the volume |
|---|---|
| magento | `var`, `generated`, `node_modules`* |
| nextjs | `node_modules`*, `.next` |
| laravel, wordpress, php | `node_modules`* |

\* only when `package.json` exists at the project root.

## Your own folders

- Laravel's `storage` stays on the bind mount, because it holds real data. Add it to `volume_dirs` to put it in the volume.
- `volume_dirs` adds your own folders, e.g. `lodev config --add-volume-dirs=pub/media`.
- Rules for `volume_dirs`:
  - relative paths made of A-Z, a-z, 0-9, `.`, `_` and `-` segments
  - not `.lodev`
  - no folder inside another one in the volume
  - no two that map to the same subfolder, `<folder with / as ->`

## What to expect

- Every `lodev start` fills the subfolders the volume does not have yet, each from the first that applies:
  1. the folder's volume from an older lodev, `lodev-<name>-<folder with / as ->`, if it carries the project's label
  2. the host folder, for `volume_dirs` folders only
  3. nothing: the type's folders (`var`, `generated`, `node_modules`, `.next`) start empty
- A subfolder already in the volume is left alone. If filling one fails, `lodev start` stops and the next start tries again.
- The host no longer sees what the container has in these folders.
  - Read logs with `lodev logs` or `lodev exec tail`.
  - Host-side `npm`, or IDE indexing of `generated/`, needs `performance_mode: none`.
- `lodev start` creates the volume before the containers. It is labelled `lodev.project=<name>`; a `lodev-<name>-cached` volume without that label stops the start.
- `lodev start` prints what each folder it filled got.
- A folder that is a symlink on the host is skipped, with a warning.
- Files the container writes into a seeded folder (e.g. uploads in `pub/media`) live only in the volume.
- `lodev describe` shows the effective mode and folders.

## Removing volumes

- `lodev remove` deletes the project's volumes, after asking. `lodev remove --keep-data` keeps them.
- `lodev clean` deletes volumes of projects lodev no longer knows.
- Switching to `none` leaves the volume, and older lodev's per-folder volumes stay after their content is copied. `lodev start` lists those as unused volumes.
- `lodev clean` deletes those per-folder volumes once the project has its `lodev-<name>-cached` volume and no container mounts them. The cached volume stays.
- Dropping a folder from `volume_dirs` leaves its subfolder. `lodev start` lists it in `unused folders in lodev-<name>-cached: …`; nothing is deleted.
