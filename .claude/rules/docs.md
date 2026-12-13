---
paths:
  - "docs/**"
  - "README.md"
---

# Docs

`docs/src/content/docs/` (a Starlight site, one page per topic) is the user manual and the spec of
record for behaviour: config keys, hooks, services, every command. `README.md` is only the landing page.

- A behaviour change updates its page and `features/commands.md` in the same commit. `README.md`
  changes only when Getting Started, the pitch or the everyday-commands table stops being true.
- Every page starts with `title` and `description` front matter, then one line saying what the page covers.
- Link between pages with relative file links (`../configuration/project.md#anchor`); the build
  rewrites them to site URLs. Never write absolute site URLs for internal pages.
- `cd docs && pnpm install && pnpm run build` must pass: it fails on a broken internal link or anchor.
- Deploy: https://lodev.namhoainguyen.com/ is Cloudflare Workers Builds (Worker `lodev-docs`, root
  `docs`) from the `docs` branch, which a stable tag moves (`release.yml`). A push to `main` that
  changes `docs/` only uploads a preview, so docs for unreleased features stay off the live site.
  A broken link fails that build, so it is not deployed. Setup is in
  `docs/src/content/docs/contributing/docs-site.md`.
