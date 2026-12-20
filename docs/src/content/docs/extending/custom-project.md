---
title: "Custom project"
description: "Ways to customise a project: web image, extra services, PHP and webserver config."
sidebar:
  label: Custom project
  order: 3
---

Ways to customise a project beyond its config keys:

- Your own build steps in the web image: [below](#web-image).
- Your own containers next to the web container: [Extra services](./extra-services.md).
- Your own PHP, nginx or apache config files: [PHP and webserver config](../configuration/php.md#php-and-webserver-config).

## Web image

Add your own build steps to a project's web image, with a `Dockerfile`.

- Put `Dockerfile*` files in `.lodev/web-images/`.
- They are added in name order, after the generated steps.
- `*.example` files are ignored.
- Write plain Dockerfile instructions. Do not add a `FROM`.

```dockerfile
# .lodev/web-images/Dockerfile
RUN apt-get update && apt-get install -y --no-install-recommends poppler-utils && rm -rf /var/lib/apt/lists/*
```

- Editing a file rebuilds the project image on the next `lodev start` or `lodev restart`.
- Leaving the files alone builds nothing.
- `lodev create` scaffolds `Dockerfile.example`.

### For every project

`~/.lodev/web-images/Dockerfile*` files go into every project's web image, before the project's own `.lodev/web-images/` files.

```dockerfile
# ~/.lodev/web-images/Dockerfile.tools
RUN apt-get update && apt-get install -y --no-install-recommends htop && rm -rf /var/lib/apt/lists/*
ENV EDITOR=vim
```

- Same rules: name order, `*.example` ignored, no `FROM`.
- Use `RUN` and `ENV` only. The build context is still the project's, so `COPY` and `ADD` would read the project's folder.
- A global file gives every project its own image, even a project that customizes nothing else.
- Adding or editing one rebuilds every project's image once, on its next `lodev start` or `lodev restart`.
- They are yours, not the repo's: `lodev create` does not list them among the commands the repo runs.
