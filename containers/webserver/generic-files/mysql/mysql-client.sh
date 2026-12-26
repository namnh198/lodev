#!/bin/sh
# wp-cli runs the client with --no-defaults, which skips zz-lodev-client.cnf: give it that setting here.
client=/usr/bin/${0##*/}
if [ "${1:-}" = --no-defaults ]; then
  shift
  exec "$client" --no-defaults --skip-ssl-verify-server-cert "$@"
fi
exec "$client" "$@"
