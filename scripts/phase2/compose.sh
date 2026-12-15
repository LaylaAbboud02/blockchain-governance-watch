#!/usr/bin/env bash
# Runs Docker Compose for the isolated Phase 2 environment (D-89): project
# bgw-p2 with its own volumes (bgw-p2_pgdata, bgw-p2_redisdata), network,
# database name, credentials and ports, configured only by .env.phase2
# (ignored by Git; see .env.example). The Phase 1 development project and its
# data are never used.
#
#   scripts/phase2/compose.sh check           # check .env.phase2 and the resolved configuration
#   scripts/phase2/compose.sh stop-phase1     # stop (never remove) the running Phase 1 containers
#   scripts/phase2/compose.sh up -d postgres  # any other arguments go to docker compose
#   scripts/phase2/compose.sh start-phase1    # start the stopped Phase 1 containers again
#
# Before every Compose command it checks, failing closed:
#   - .env.phase2: mode 600; BGW_DATA_ENV=bgw-p2; its own database name,
#     user and password (not the Phase 1 defaults); its own API and web ports;
#   - the resolved configuration: no container_name, no bind mount except
#     the read-only data-guard scripts (D-104), only the
#     project's own named volumes and default network, ports on 127.0.0.1
#     only and none of the Phase 1 ports, the pinned PostgreSQL image;
#   - commands that start containers: no Phase 1 container is running (the
#     2 GB Docker VM runs one stack at a time).
# It refuses "down -v" and other volume removal: that needs an explicit,
# separate approval and is run by hand.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
PROJECT=bgw-p2
PHASE1_PROJECT=blockchain-governance-watch
ENV_FILE=${BGW_P2_ENV_FILE:-$REPO/.env.phase2}
# Tests (compose_test.sh) point these at fixtures; the checks are the same.
COMPOSE_FILES=(-f "$REPO/docker-compose.yml")
[ -z "${BGW_P2_EXTRA_COMPOSE_FILE:-}" ] || COMPOSE_FILES+=(-f "$BGW_P2_EXTRA_COMPOSE_FILE")
STATE_DIR=${XDG_STATE_HOME:-$HOME/.local/state}/bgw
STOPPED_FILE=$STATE_DIR/phase1-stopped-containers
PG_IMAGE=pgvector/pgvector:0.8.7-pg17-bookworm@sha256:b513c48566e4777cd3370451400000c78eda6a08131d68f4c31d4a76f27bd8fd
# Host ports the Phase 1 stack publishes (API, web, host-browser override).
PHASE1_PORTS="8080 8081 55433 56380"

die() {
	echo "ERROR: $*" >&2
	exit 1
}

# Compose lets the shell environment override the env file, so the variables
# the configuration uses are cleared: .env.phase2 alone decides them.
CLEARED_VARS=(BGW_DATA_ENV POSTGRES_DB POSTGRES_USER POSTGRES_PASSWORD API_PORT WEB_PORT
	HOST_POSTGRES_PORT HOST_REDIS_PORT COMPOSE_PROJECT_NAME COMPOSE_FILE COMPOSE_PROFILES AI_DEMO_SITE)
dc() {
	local unset=() v
	for v in "${CLEARED_VARS[@]}"; do unset+=(-u "$v"); done
	env "${unset[@]}" docker compose -p "$PROJECT" --env-file "$ENV_FILE" "${COMPOSE_FILES[@]}" "$@"
}

# envval KEY: the last value of KEY in the env file ("" if absent).
envval() { { grep -E "^$1=" "$ENV_FILE" || true; } | tail -1 | cut -d= -f2-; }

check_env_file() {
	[ -f "$ENV_FILE" ] || die "$ENV_FILE is missing: create it from the Phase 2 section of .env.example"
	local mode
	mode=$(stat -c '%a' "$ENV_FILE" 2>/dev/null || stat -f '%Lp' "$ENV_FILE") # GNU, then BSD/macOS
	[ "$mode" = 600 ] || die "$ENV_FILE has mode $mode; it holds credentials: chmod 600 it"
	[ "$(envval BGW_DATA_ENV)" = "$PROJECT" ] || die "$ENV_FILE must set BGW_DATA_ENV=$PROJECT"
	local name
	name=$(envval COMPOSE_PROJECT_NAME)
	[ -z "$name" ] || [ "$name" = "$PROJECT" ] || die "$ENV_FILE sets COMPOSE_PROJECT_NAME=$name"
	[ "$(envval POSTGRES_DB)" = bgw_p2 ] || die "$ENV_FILE must set POSTGRES_DB=bgw_p2"
	[ -z "$(envval AI_DEMO_SITE)" ] || die "$ENV_FILE sets AI_DEMO_SITE: the synthetic demonstration never runs on bgw_p2 (D-105)"
	local user pass
	user=$(envval POSTGRES_USER)
	pass=$(envval POSTGRES_PASSWORD)
	[ -n "$user" ] && [ "$user" != bgw ] || die "$ENV_FILE must set its own POSTGRES_USER (not the Phase 1 user bgw)"
	[ "${#pass}" -ge 16 ] && [ "$pass" != bgw_local_dev ] ||
		die "$ENV_FILE must set its own POSTGRES_PASSWORD (16+ characters, not the Phase 1 default)"
	local key port
	for key in API_PORT WEB_PORT; do
		port=$(envval "$key")
		[ -n "$port" ] || die "$ENV_FILE must set $key (not a Phase 1 port)"
		case " $PHASE1_PORTS " in *" $port "*) die "$key=$port is a Phase 1 port" ;; esac
	done
}

# guard_mounts: the only bind mounts accepted (D-104): the data-directory
# guard scripts of this repository, read-only, at their fixed targets in the
# postgres and redis services. Anything else bound into a container,
# including these files writable or elsewhere, is refused.
guard_mounts() {
	jq -n --arg r "$REPO/scripts/compose" '[
		{service: "postgres", source: "\($r)/data-guard.sh", target: "/bgw/data-guard.sh", read_only: true},
		{service: "postgres", source: "\($r)/initdb/00-bgw-data-env.sh", target: "/docker-entrypoint-initdb.d/00-bgw-data-env.sh", read_only: true},
		{service: "redis", source: "\($r)/data-guard.sh", target: "/bgw/data-guard.sh", read_only: true}]'
}

# check_config: the resolved configuration of every profile.
check_config() {
	local cfg problems
	cfg=$(dc --profile tools --profile demo --profile bench config --format json) ||
		die "docker compose config failed"
	problems=$(jq -r --arg p "$PROJECT" --arg img "$PG_IMAGE" --arg ports "$PHASE1_PORTS" --argjson guard "$(guard_mounts)" '
		($ports | split(" ")) as $p1 |
		[ (.services | to_entries[] | .key as $s | .value |
			(if .container_name then "\($s): container_name \(.container_name)" else empty end),
			(.volumes[]? | select(.type != "tmpfs") |
				if .type == "bind" and ({service: $s, source, target, read_only} | IN($guard[])) then empty
				elif .type != "volume" then "\($s): \(.type) mount \(.source)"
				elif (.source | IN("pgdata", "redisdata") | not) then "\($s): volume \(.source)"
				else empty end),
			(.ports[]? |
				if .host_ip != "127.0.0.1" then "\($s): port \(.published) not on 127.0.0.1"
				elif ((.published | tostring) | IN($p1[])) then "\($s): Phase 1 port \(.published)"
				else empty end),
			(.networks // {} | keys[] | select(. != "default") | "\($s): network \(.)")),
		  (.volumes // {} | to_entries[] |
			if .value.external then "volume \(.key) is external"
			elif .value.name != "\($p)_\(.key)" then "volume \(.key) is named \(.value.name)"
			else empty end),
		  (.networks // {} | to_entries[] |
			if .value.external then "network \(.key) is external"
			elif .value.name != "\($p)_\(.key)" then "network \(.key) is named \(.value.name)"
			else empty end),
		  (if .services.postgres.image != $img then "postgres image \(.services.postgres.image)" else empty end),
		  (if .services.postgres.environment.POSTGRES_DB != "bgw_p2" then "database \(.services.postgres.environment.POSTGRES_DB)" else empty end)
		] | .[]' <<<"$cfg") || die "checking the resolved configuration failed"
	[ -z "$problems" ] || die "the resolved configuration is not isolated:"$'\n'"$problems"
}

# phase1_running: IDs of running Phase 1 containers.
phase1_running() { docker ps -q --filter "label=com.docker.compose.project=$PHASE1_PROJECT"; }
phase2_running() { docker ps -q --filter "label=com.docker.compose.project=$PROJECT"; }

stop_phase1() {
	local ids name
	ids=$(phase1_running) || die "listing the Phase 1 containers failed"
	[ -n "$ids" ] || {
		echo "no Phase 1 container is running"
		return 0
	}
	mkdir -p "$STATE_DIR"
	for id in $ids; do
		name=$(docker inspect -f '{{.Name}}' "$id") || die "inspecting $id failed"
		name=${name#/}
		grep -qx "$name" "$STOPPED_FILE" 2>/dev/null || echo "$name" >>"$STOPPED_FILE"
		docker stop "$id" >/dev/null || die "stopping $name failed"
		echo "stopped $name (container and volumes kept)"
	done
}

start_phase1() {
	[ -z "$(phase2_running)" ] || die "Phase 2 containers are running: stop them first ($0 stop)"
	[ -s "$STOPPED_FILE" ] || die "no record of stopped Phase 1 containers ($STOPPED_FILE)"
	local name project
	while read -r name; do
		project=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "$name") ||
			die "container $name no longer exists"
		[ "$project" = "$PHASE1_PROJECT" ] || die "container $name belongs to '$project', not $PHASE1_PROJECT"
		docker start "$name" >/dev/null || die "starting $name failed"
		echo "started $name"
	done <"$STOPPED_FILE"
	rm -f -- "$STOPPED_FILE"
}

[ $# -gt 0 ] || die "usage: $0 check | stop-phase1 | start-phase1 | <docker compose arguments>"
case $1 in
stop-phase1)
	stop_phase1
	exit 0
	;;
start-phase1)
	start_phase1
	exit 0
	;;
esac

for arg in "$@"; do
	case $arg in -v | --volumes | --volumes=*) die "refusing to remove volumes: run that by hand after an explicit approval" ;; esac
done
check_env_file
check_config
if [ "$1" = check ]; then
	echo "OK: .env.phase2 and the resolved configuration of project $PROJECT are isolated from $PHASE1_PROJECT"
	exit 0
fi
case $1 in
up | start | restart | run | create)
	[ -z "$(phase1_running)" ] || die "Phase 1 containers are running; stop them first: $0 stop-phase1"
	;;
esac
dc "$@"
