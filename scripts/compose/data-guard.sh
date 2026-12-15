#!/bin/sh
# Data-directory guard (D-104): runs before the PostgreSQL and Redis images'
# own entrypoints and refuses to start a server on data that belongs to
# another environment. docker-compose.yml mounts it read-only:
#
#   sh /bgw/data-guard.sh DATA_DIR MARKER_MODE -- ENTRYPOINT [ARGS...]
#
# DATA_DIR is the mounted volume; MARKER_MODE says who writes the marker
# DATA_DIR/bgw-data-env into a new, empty data directory:
#   initdb  the PostgreSQL image's first-initialization script does
#           (scripts/compose/initdb/00-bgw-data-env.sh: initdb needs an
#           empty directory, so the guard cannot write it first);
#   now     the guard writes it before the server starts (Redis).
#
# Decision, given BGW_DATA_ENV (required, [a-z0-9._-]):
#   empty data directory                  start (a new environment)
#   marker equal to BGW_DATA_ENV          start
#   marker different                      refuse
#   no marker, BGW_DATA_ENV=release       refuse (the documented one-command
#                                         start must never open older data,
#                                         such as a Phase 1 volume)
#   no marker, any other BGW_DATA_ENV     start unchanged (volumes created
#                                         before the guard, opened through
#                                         their own explicit environment)
# The guard only reads a non-empty directory: it never writes, moves,
# deletes or changes the permissions of existing files. Refusal exits 78.
set -eu

refuse() {
	echo "bgw data guard: REFUSING TO START: $*" >&2
	exit 78
}

[ $# -ge 4 ] && [ "$3" = "--" ] || {
	echo "usage: data-guard.sh DATA_DIR initdb|now -- ENTRYPOINT [ARGS...]" >&2
	exit 64
}
dir=$1
mode=$2
shift 3
case $mode in initdb | now) ;; *) refuse "unknown marker mode '$mode'" ;; esac

env=${BGW_DATA_ENV:-}
case $env in
"") refuse "BGW_DATA_ENV is not set" ;;
*[!a-z0-9._-]*) refuse "BGW_DATA_ENV '$env' may contain only a-z, 0-9, '.', '_' and '-'" ;;
esac

[ -d "$dir" ] || refuse "data directory $dir does not exist (is the volume mounted?)"
marker=$dir/bgw-data-env

if [ -z "$(ls -A "$dir")" ]; then
	if [ "$mode" = now ]; then
		printf '%s\n' "$env" >"$marker"
		echo "bgw data guard: new data directory $dir, marked '$env'" >&2
	else
		echo "bgw data guard: new data directory $dir, marked '$env' at initialization" >&2
	fi
elif [ -f "$marker" ]; then
	found=$(cat "$marker")
	[ "$found" = "$env" ] ||
		refuse "$dir belongs to data environment '$found', but BGW_DATA_ENV is '$env'. Use that environment's own configuration (for example scripts/phase2/compose.sh for bgw-p2), or a new Compose project (-p) for a new environment."
	echo "bgw data guard: $dir belongs to '$env'" >&2
elif [ "$env" = release ]; then
	refuse "$dir already holds data without an environment marker (for example a Phase 1 volume, or an interrupted first initialization). BGW_DATA_ENV=release only starts on a new, empty volume: start the release in a new Compose project (-p), or open existing data through its own configuration."
else
	echo "bgw data guard: $dir has no marker; started as before the guard (explicit environment '$env', nothing written)" >&2
fi

exec "$@"
