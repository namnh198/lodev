---
title: "Install"
description: "Install lodev on macOS or Linux: script, Homebrew, apt, Arch, Nix or from source."
sidebar:
  label: Installing
  order: 1
---

Installs lodev, a DDEV-like CLI for local PHP development on macOS or Linux with Docker.

Unlike DDEV:

- Heavy services run once, shared by all projects: MySQL, Redis, OpenSearch, Mailpit, phpMyAdmin.
- MariaDB, Valkey, Elasticsearch, RabbitMQ and MongoDB + Mongo Express are opt-in.
- Each project runs one small PHP container (php-fpm with nginx or apache).
- Ten projects cost about ten php-fpm processes of RAM, not ten databases.

## Before you install

- You need macOS or Linux with Docker (Docker Desktop, OrbStack, ...).
- Windows binaries are built but not supported at runtime: lodev edits `/etc/hosts` with sudo, checks ports by connecting to `127.0.0.1`, and names a port's holder with `lsof`.
- [mkcert](https://github.com/FiloSottile/mkcert) is optional (`brew install mkcert`). Without it, lodev runs mkcert in Docker and tells you how to trust its CA.
- Every install method installs shell completions:
  - the install script and `make install`: your `$SHELL` only;
  - the packages: bash, zsh and fish.

## Install script (macOS, Linux)

```bash
curl -fsSL https://raw.githubusercontent.com/namnh198/lodev/main/install.sh | sh
```

- Picks the archive for your OS and CPU (x86_64 or arm64).
- Verifies its sha256 against the release's `checksums.txt`.
- Installs `lodev` and its completions under `/usr/local`, with sudo only if needed.
- Options: `VERSION=v1.2.3` (default: latest), `PREFIX` (default: `/usr/local`).

Install under your home folder, without sudo:

```bash
curl -fsSL https://raw.githubusercontent.com/namnh198/lodev/main/install.sh | PREFIX="$HOME/.local" sh
```

With a custom `PREFIX`, add the `PATH` and completion lines the script prints: shells read completions only from standard locations.

### macOS quarantine

- The script clears `com.apple.quarantine`, so Gatekeeper does not block lodev.
- Only a browser download sets it; `curl`, Homebrew and `lodev self-upgrade` never do.
- Unpacked a browser-downloaded archive yourself? Run `xattr -d com.apple.quarantine /path/to/lodev` once.

## Pre-release (nightly)

Every push to `main` that changes more than docs rebuilds the `nightly` pre-release.

```bash
curl -fsSL https://raw.githubusercontent.com/namnh198/lodev/main/install.sh | VERSION=nightly sh
```

Or run `lodev self-upgrade --version nightly`.

- It reports `nightly` and its commit, e.g. `nightly (8f81563)`.
- Its web images are tagged `lodev/webserver:nightly`.
- After a command, it says when the `nightly` tag has moved to a newer commit (asks GitHub at most every 4h).
- `lodev self-upgrade` keeps it on nightly, and stops when it already runs the newest nightly.
- It does not check `lodev_version_constraint`.
- Back to stable: `lodev self-upgrade --version v1.2.3`.
- Archives only: no `.deb`, Homebrew or `PKGBUILD`.

## Homebrew (macOS, Linux)

```bash
brew install namnh198/tap/lodev
```

## Debian / Ubuntu (apt)

1. Download `lodev_<version>_amd64.deb` (or `_arm64.deb`) from the [releases](https://github.com/namnh198/lodev/releases).
2. Install it:

```bash
sudo apt install ./lodev_<version>_amd64.deb
```

## Arch Linux

- lodev is not on the AUR.
- Each release ships the `lodev-bin` `PKGBUILD` (and its `.SRCINFO`) as release files.
- Build and install it with makepkg. Repeat the steps to upgrade:

```bash
mkdir lodev-bin && cd lodev-bin
curl -fLO https://github.com/namnh198/lodev/releases/latest/download/PKGBUILD
makepkg -si
```

## Nix

```bash
nix profile add github:namnh198/lodev
nix run github:namnh198/lodev -- version
```

- Both commands need flakes. To enable them, either:
  - add `experimental-features = nix-command flakes` to `~/.config/nix/nix.conf` (or `/etc/nix/nix.conf`);
  - or add `--extra-experimental-features 'nix-command flakes'` after `nix`.
- `flake.nix` builds from source. When `go.mod` changes, update its `vendorHash`:
  1. Run `nix build`.
  2. Copy the `got: sha256-…` value from the error into `vendorHash`.
  3. Commit it.

## From source

```bash
make && sudo make install                  # build as yourself, install to /usr/local
make && make install PREFIX=~/.local       # no sudo
```

- `make` writes the completion script for your `$SHELL` only. Pick others with `make COMPLETION_SHELLS="bash zsh fish"`.
- The version comes from `git describe`. Override it with `make VERSION=v1.2.3`.

`make` targets:

- `build`: linux, darwin and windows, on amd64 and arm64, into `dist/bin/<os>_<arch>/`.
- `completions` (default): `build`, plus the completion script for `$SHELL`.
- `dist`: archives and `checksums.txt`.
- `deb`
- `packaging`
- `packages`: `dist`, `deb` and `packaging`.
- `install`, `uninstall`, `test`, `clean`.

## Completions for paths

Path flags complete paths:

- `db-import -f`: `.sql`, `.gz`, `.zst` and `.archive` files, and folders.
- `db-export -f`: any file.
- Folders only: `create --docroot`, `config --docroot`, `config-global --data-dir`, `config-global --<service>-mount-path`.
