#!/usr/bin/env bash
# Tests of the Phase 2 isolation checks in compose.sh (D-89). Only
# "docker compose config" runs: no container, volume or network is created.
#
#   scripts/phase2/compose_test.sh
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
TMP=$(mktemp -d)
trap 'rm -rf -- "${TMP:?}"' EXIT
fails=0

# A valid env file; each case below changes one thing.
write_env() {
	umask 077
	printf '%s\n' BGW_DATA_ENV=bgw-p2 POSTGRES_DB=bgw_p2 POSTGRES_USER=bgw_p2 \
		POSTGRES_PASSWORD=test-only-0123456789abcdef API_PORT=8090 WEB_PORT=8091 >"$TMP/env"
}

# expect NAME WANT(pass|ERROR-substring) [env edits as KEY=VALUE] -- runs "check".
expect() {
	local name=$1 want=$2 out status=0
	out=$(BGW_P2_ENV_FILE="$TMP/env" BGW_P2_EXTRA_COMPOSE_FILE="${EXTRA:-}" "$HERE/compose.sh" check 2>&1) || status=$?
	if [ "$want" = pass ]; then
		[ "$status" = 0 ] || { echo "FAIL $name: $out"; fails=$((fails + 1)); return; }
	else
		[ "$status" != 0 ] && grep -qF -- "$want" <<<"$out" ||
			{ echo "FAIL $name: want an error containing '$want', got (status $status): $out"; fails=$((fails + 1)); return; }
	fi
	echo "ok   $name"
}

setval() { # KEY VALUE: replace or add KEY in the env file
	grep -v "^$1=" "$TMP/env" >"$TMP/env.new" || true
	echo "$1=$2" >>"$TMP/env.new"
	mv "$TMP/env.new" "$TMP/env"
	chmod 600 "$TMP/env"
}

EXTRA=
write_env && expect "valid configuration" pass
write_env && chmod 644 "$TMP/env" && expect "readable env file" "has mode 644"
write_env && setval BGW_DATA_ENV bgw-m8-demo && expect "wrong data environment" "BGW_DATA_ENV=bgw-p2"
write_env && setval POSTGRES_DB bgw && expect "Phase 1 database name" "POSTGRES_DB=bgw_p2"
write_env && setval POSTGRES_USER bgw && expect "Phase 1 user" "own POSTGRES_USER"
write_env && setval POSTGRES_PASSWORD bgw_local_dev && expect "Phase 1 password" "own POSTGRES_PASSWORD"
write_env && setval API_PORT 8080 && expect "Phase 1 API port" "API_PORT=8080 is a Phase 1 port"
write_env && setval COMPOSE_PROJECT_NAME blockchain-governance-watch && expect "other project name" "COMPOSE_PROJECT_NAME"
write_env && setval AI_DEMO_SITE bench-fixtures && expect "demonstration site on bgw_p2" "sets AI_DEMO_SITE"

# Overrides that would break isolation.
write_env
cat >"$TMP/bind.yml" <<'EOF'
services:
  postgres:
    volumes:
      - /tmp/bgw-phase1-data:/var/lib/postgresql/data
EOF
EXTRA="$TMP/bind.yml" expect "bind mount" "postgres: bind mount"
cat >"$TMP/name.yml" <<'EOF'
services:
  redis:
    container_name: blockchain-governance-watch-redis-1
EOF
EXTRA="$TMP/name.yml" expect "fixed container name" "redis: container_name"
cat >"$TMP/vol.yml" <<'EOF'
volumes:
  pgdata:
    external: true
    name: blockchain-governance-watch_pgdata
EOF
EXTRA="$TMP/vol.yml" expect "Phase 1 volume" "volume pgdata is external"
cat >"$TMP/port.yml" <<'EOF'
services:
  postgres:
    ports:
      - "127.0.0.1:55433:5432"
EOF
EXTRA="$TMP/port.yml" expect "Phase 1 database port" "postgres: Phase 1 port 55433"
cat >"$TMP/open.yml" <<'EOF'
services:
  redis:
    ports:
      - "56399:6379"
EOF
EXTRA="$TMP/open.yml" expect "port on all interfaces" "not on 127.0.0.1"
cat >"$TMP/image.yml" <<'EOF'
services:
  postgres:
    image: postgres:17-alpine
EOF
EXTRA="$TMP/image.yml" expect "Phase 1 image" "postgres image postgres:17-alpine"

# The data-guard scripts (D-104) are the only bind mounts accepted, and only
# read-only, at their own targets, in postgres and redis.
cat >"$TMP/guard-rw.yml" <<EOF2
services:
  postgres:
    volumes:
      - type: bind
        source: $REPO/scripts/compose/data-guard.sh
        target: /bgw/data-guard.sh
        read_only: false
EOF2
EXTRA="$TMP/guard-rw.yml" expect "writable guard mount" "postgres: bind mount"
cat >"$TMP/guard-elsewhere.yml" <<EOF2
services:
  worker:
    volumes:
      - type: bind
        source: $REPO/scripts/compose/data-guard.sh
        target: /bgw/data-guard.sh
        read_only: true
EOF2
EXTRA="$TMP/guard-elsewhere.yml" expect "guard mount in another service" "worker: bind mount"
cat >"$TMP/guard-other-source.yml" <<EOF2
services:
  redis:
    volumes:
      - type: bind
        source: /tmp
        target: /bgw/data-guard.sh
        read_only: true
EOF2
EXTRA="$TMP/guard-other-source.yml" expect "other file at the guard target" "redis: bind mount"

# Exported shell variables must not override .env.phase2.
write_env
out=$(BGW_P2_ENV_FILE="$TMP/env" POSTGRES_DB=bgw BGW_DATA_ENV=x COMPOSE_FILE=/nonexistent.yml "$HERE/compose.sh" check 2>&1) && status=0 || status=$?
if [ "$status" = 0 ]; then echo "ok   shell variables ignored"; else
	echo "FAIL shell variables: $out"
	fails=$((fails + 1))
fi

# Volume removal is refused before anything else runs.
out=$(BGW_P2_ENV_FILE="$TMP/env" "$HERE/compose.sh" down -v 2>&1) && status=0 || status=$?
if [ "$status" != 0 ] && grep -q "refusing to remove volumes" <<<"$out"; then echo "ok   down -v refused"; else
	echo "FAIL down -v: $out"
	fails=$((fails + 1))
fi

# A Phase 1 .env (no BGW_DATA_ENV) makes every Compose command fail.
out=$(cd "$TMP" && env -u BGW_DATA_ENV docker compose --env-file /dev/null -f "$REPO/docker-compose.yml" config --quiet 2>&1) && status=0 || status=$?
if [ "$status" != 0 ] && grep -q "BGW_DATA_ENV is not set" <<<"$out"; then echo "ok   Compose without BGW_DATA_ENV fails"; else
	echo "FAIL Compose without BGW_DATA_ENV: status $status: $out"
	fails=$((fails + 1))
fi

[ "$fails" = 0 ] || {
	echo "$fails failure(s)"
	exit 1
}
echo PASS
