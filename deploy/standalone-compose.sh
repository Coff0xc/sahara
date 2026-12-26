#!/bin/sh
# Compose gives the caller's shell priority over --env-file. Never carry an
# excerpt opt-in (or opt-out) from another site into this deployment.
set -eu
if [ "$#" -lt 2 ] || [ "$1" != "--env-file" ] || [ -z "$2" ]; then
    printf '%s\n' 'Usage: standalone-compose.sh --env-file SITE_RELEASE_ENV [COMPOSE_ARGS...]' >&2
    exit 2
fi
unset TRAP_AIDECOY_EXCERPT_BYTES
site=$2
shift 2
directory=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
exec docker compose --env-file "$site" -f "$directory/compose.standalone.yaml" "$@"
