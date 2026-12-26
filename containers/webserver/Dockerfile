FROM debian:trixie-slim

ARG PHP_VERSIONS
ENV DEBIAN_FRONTEND=noninteractive
SHELL ["/bin/bash", "-eu", "-o", "pipefail", "-c"]

# Base packages and the deb.sury.org PHP repository; PHP itself is installed below.
# apt's lists and downloaded .debs live in BuildKit cache mounts (not in the image): a layer
# that reruns installs from them instead of downloading again.
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked --mount=type=cache,target=/var/lib/apt/lists,sharing=locked \
    test -n "$PHP_VERSIONS" \
    && rm -f /etc/apt/apt.conf.d/docker-clean \
    && echo 'Binary::apt::APT::Keep-Downloaded-Packages "true";' > /etc/apt/apt.conf.d/keep-cache \
    && apt-get update --error-on=any \
    && apt-get install -y --no-install-recommends \
       ca-certificates curl nginx apache2 supervisor default-mysql-client git unzip sudo \
       nano vim-tiny sqlite3 jq gcc g++ make autoconf pkg-config redis-tools patch \
    && curl -fsSL -o /tmp/sury-keyring.deb https://packages.sury.org/debsuryorg-archive-keyring.deb \
    && echo "7511384559c9ddf1d5ce5f60be429ae9d4e7d01d9480d6f1b7a30c0810cf8b60  /tmp/sury-keyring.deb" | sha256sum -c - \
    && dpkg -i /tmp/sury-keyring.deb \
    && . /etc/os-release \
    && printf 'Types: deb\nURIs: https://packages.sury.org/php/\nSuites: %s\nComponents: main\nSigned-By: /usr/share/keyrings/deb.sury.org-php.gpg\n' \
       "$VERSION_CODENAME" > /etc/apt/sources.list.d/php.sources \
    && update-alternatives --install /usr/bin/vim vim /usr/bin/vim.tiny 10 \
    && rm -f /etc/nginx/sites-enabled/default \
    && a2dismod -f mpm_prefork \
    && a2enmod mpm_event proxy_fcgi proxy_http rewrite headers setenvif \
    && rm -rf /tmp/* /var/log/apt/* /var/log/dpkg.log

COPY generic-files/install-php.sh /usr/local/bin/lodev-install-php
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked --mount=type=cache,target=/var/lib/apt/lists,sharing=locked lodev-install-php $PHP_VERSIONS

# Every tool is pinned and checked (assets/pins_test.go keeps it so): bump the version and its sha256 together.
COPY --from=composer:2.11.4 /usr/bin/composer /usr/local/bin/composer
# Mailpit's binary doubles as a sendmail replacement for PHP mail().
COPY --from=axllent/mailpit:v1.35.1 /mailpit /usr/local/bin/mailpit
RUN curl -fsSL -o /usr/local/bin/wp https://github.com/wp-cli/wp-cli/releases/download/v3.0.1/wp-cli-3.0.1.phar \
    && echo "9fa301a5a49818abc77f5a0c70656978487cefc53150c1abc3ac2562d733a161  /usr/local/bin/wp" | sha256sum -c - \
    && curl -fsSL -o /usr/local/bin/n98-magerun2 https://files.magerun.net/n98-magerun2-10.3.0.phar \
    && echo "016a50de21f72ec96239a6cb3fe32560a9defa49963f05b9ed8061ff3d713642  /usr/local/bin/n98-magerun2" | sha256sum -c - \
    && chmod +x /usr/local/bin/wp /usr/local/bin/n98-magerun2

# supercronic runs the project's cron jobs (cron: true): as the project user, with the container env.
ARG SUPERCRONIC=v0.2.52
RUN arch=$(dpkg --print-architecture) && case $arch in \
      amd64) sum=e618162b8c48b42027460defcfebf68349011c99c65e263a9965623a035be48f ;; \
      arm64) sum=24b5a952bd025cb4d49f900b9c68e3d7c525e155296b08457cb9bc6514be2a1d ;; \
      *) echo "no supercronic for $arch" >&2; exit 1 ;; esac \
    && curl -fsSL -o /usr/local/bin/supercronic \
       "https://github.com/aptible/supercronic/releases/download/$SUPERCRONIC/supercronic-linux-$arch" \
    && echo "$sum  /usr/local/bin/supercronic" | sha256sum -c - \
    && chmod +x /usr/local/bin/supercronic

# Node.js via n, into /usr/local like a project's nodejs: (which reinstalls over it).
# n keeps downloaded versions in /usr/local/n: a cache mount, so a rebuild skips the download.
ARG NODE_VERSION=26
RUN --mount=type=cache,target=/usr/local/n,sharing=locked \
    curl -fsSL -o /usr/local/bin/n https://raw.githubusercontent.com/tj/n/v12.0.0/bin/n \
    && echo "237cd162702378f121786691965575098b40e11f80425c81b27c64ca662ae813  /usr/local/bin/n" | sha256sum -c - \
    && chmod +x /usr/local/bin/n \
    && N_PREFIX=/usr/local n install "$NODE_VERSION" \
    && npm install -g pnpm@12.31.0 yarn@1.22.22 grunt-cli@1.5.0 \
    && npm cache clean --force \
    && rm -rf /usr/local/include/node /usr/local/share/doc/node /usr/local/share/man/man1/node.1 /usr/local/share/systemtap

# Late on purpose: the PHP install only symlinks to zz-lodev.ini, so editing it reruns just these layers.
COPY generic-files/php/zz-lodev.ini /etc/lodev/zz-lodev.ini
# zz-lodev.ini prepends php.d/prepend.php: a placeholder so PHP runs in builds; the project mount hides it.
RUN mkdir -p /etc/lodev/php.d && touch /etc/lodev/php.d/prepend.php

COPY generic-files/mysql/mysql-client.cnf /etc/mysql/mariadb.conf.d/zz-lodev-client.cnf
COPY generic-files/mysql/mysql-client.sh /usr/local/bin/lodev-mysql-client
RUN chmod +x /usr/local/bin/lodev-mysql-client \
    && ln -s lodev-mysql-client /usr/local/bin/mariadb \
    && ln -s lodev-mysql-client /usr/local/bin/mariadb-check \
    && ln -s lodev-mysql-client /usr/local/bin/mariadb-dump
COPY generic-files/webserver/nginx-status.conf /etc/nginx/conf.d/lodev-status.conf
COPY generic-files/webserver/apache-status.conf /etc/apache2/conf-enabled/lodev-status.conf
COPY generic-files/webserver/apache-servername.conf /etc/apache2/conf-enabled/lodev-servername.conf
COPY generic-files/healthcheck.sh /usr/local/bin/lodev-healthcheck
COPY generic-files/node-install.sh /usr/local/bin/lodev-node-install
COPY generic-files/php/xdebug.ini /etc/lodev/xdebug.ini
COPY supervisor/ /etc/lodev/supervisor/
COPY skel/ /etc/skel/
COPY generic-files/entrypoint.sh /usr/local/bin/lodev-entrypoint
RUN chmod +x /usr/local/bin/lodev-entrypoint /usr/local/bin/lodev-healthcheck /usr/local/bin/lodev-node-install

WORKDIR /app
ENTRYPOINT ["/usr/local/bin/lodev-entrypoint"]
