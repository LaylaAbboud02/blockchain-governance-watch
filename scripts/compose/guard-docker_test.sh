#!/usr/bin/env bash
# Docker-level test of the data-directory guard (D-104), on NEW disposable
# Compose projects only: PREFIX-fresh, PREFIX-phase1 and PREFIX-legacy
# (PREFIX defaults to bgw-guardtest). It refuses to run if any of them
# already has a container or volume, and it never removes anything: it
# prints the cleanup command, which needs its own approval.
#
#   scripts/compose/guard-docker_test.sh [PREFIX]
#
# Checks:
#   1. release start on new volumes: postgres and redis healthy, both
#      volumes marked "release"; a restart keeps them healthy;
#   2. the same volumes under another BGW_DATA_ENV: refused (exit 78);
#   3. a Phase 1-like volume (initialized by postgres:17-alpine) and a
#      populated Redis volume without markers: refused for release, file
#      listings unchanged;
#   4. a volume initialized by the pgvector image before the guard existed
#      (no marker), opened with an explicit environment: starts, and no
#      marker is written.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
PREFIX=${1:-bgw-guardtest}
case $PREFIX in bgw-guardtest* | bgw-ci-guard*) ;; *)
	echo "ERROR: PREFIX must start with bgw-guardtest or bgw-ci-guard" >&2
	exit 1
	;;
esac
PG17=postgres:17-alpine
PGV=$(sed -n 's/^    image: \(pgvector\/pgvector:.*\)$/\1/p' "$REPO/docker-compose.yml")
[ -n "$PGV" ] || { echo "ERROR: no pgvector image in docker-compose.yml" >&2; exit 1; }
fails=0
fail() {
	echo "FAIL $1"
	fails=$((fails + 1))
}
die() {
	echo "ERROR: $*" >&2
	exit 1
}

unset COMPOSE_PROJECT_NAME COMPOSE_FILE COMPOSE_PROFILES
dc() { # PROJECT ENV compose-args...
	local p=$1 e=$2
	shift 2
	(cd "$REPO" && BGW_DATA_ENV=$e docker compose -p "$p" --env-file /dev/null -f docker-compose.yml "$@")
}

for p in "$PREFIX-fresh" "$PREFIX-phase1" "$PREFIX-legacy"; do
	[ -z "$(docker ps -aq --filter "label=com.docker.compose.project=$p")" ] || die "project $p already has containers"
	[ -z "$(docker volume ls -q --filter "label=com.docker.compose.project=$p")" ] || die "project $p already has volumes"
	[ -z "$(docker volume ls -q --filter "name=^${p}_")" ] || die "volumes named ${p}_* already exist"
done

# wait_health CONTAINER: healthy within 60 s.
wait_health() {
	local i s
	for i in $(seq 60); do
		s=$(docker inspect -f '{{.State.Health.Status}}' "$1" 2>/dev/null || echo missing)
		[ "$s" = healthy ] && return 0
		sleep 1
	done
	return 1
}
# wait_exit CONTAINER: the exit code once it stopped (within 30 s).
wait_exit() {
	local i
	for i in $(seq 30); do
		[ "$(docker inspect -f '{{.State.Running}}' "$1")" = false ] && {
			docker inspect -f '{{.State.ExitCode}}' "$1"
			return 0
		}
		sleep 1
	done
	echo running
}
# listing VOLUME: every file's mode, owner, size and checksum.
listing() { docker run --rm -v "$1:/d:ro" "$PG17" sh -c 'cd /d && find . -exec ls -ldn {} + | awk "{print \$1,\$3,\$4,\$5,\$NF}"; find . -type f -exec cksum {} +' | sort; }
marker() { docker run --rm -v "$1:/d:ro" "$PG17" cat /d/bgw-data-env 2>/dev/null || echo "(none)"; }

# 1. Release start on new volumes.
p=$PREFIX-fresh
dc "$p" release up -d postgres redis >/dev/null 2>&1 || fail "release start: up failed"
if wait_health "$p-postgres-1" && wait_health "$p-redis-1"; then echo "ok   release start: postgres and redis healthy"; else fail "release start: not healthy"; fi
[ "$(marker "${p}_pgdata")" = release ] && echo "ok   postgres volume marked release" || fail "postgres marker: $(marker "${p}_pgdata")"
[ "$(marker "${p}_redisdata")" = release ] && echo "ok   redis volume marked release" || fail "redis marker: $(marker "${p}_redisdata")"
dc "$p" release restart postgres redis >/dev/null 2>&1 || fail "restart failed"
if wait_health "$p-postgres-1" && wait_health "$p-redis-1"; then echo "ok   restart with the same environment"; else fail "restart: not healthy"; fi
dc "$p" release stop postgres redis >/dev/null 2>&1 || true

# 2. The same volumes under another environment.
dc "$p" bgw-other up -d postgres redis >/dev/null 2>&1 || true
[ "$(wait_exit "$p-postgres-1")" = 78 ] && docker logs "$p-postgres-1" 2>&1 | grep -q "belongs to data environment 'release'" &&
	echo "ok   postgres refused under another environment" || fail "postgres under another environment: $(docker logs --tail 3 "$p-postgres-1" 2>&1)"
[ "$(wait_exit "$p-redis-1")" = 78 ] && echo "ok   redis refused under another environment" || fail "redis under another environment"

# 3. Unmarked Phase 1-like data under release.
p=$PREFIX-phase1
dc "$p" release create postgres redis >/dev/null 2>&1 || fail "create $p failed"
docker run --rm -v "${p}_pgdata:/var/lib/postgresql/data" -e POSTGRES_PASSWORD=test-only "$PG17" \
	sh -c 'docker-entrypoint.sh postgres >/tmp/log 2>&1 & for i in $(seq 60); do pg_isready -q -h 127.0.0.1 && break; sleep 1; done; kill -INT "$(head -1 "$PGDATA/postmaster.pid")"; while [ -e "$PGDATA/postmaster.pid" ]; do sleep 1; done' ||
	fail "initializing the Phase 1-like volume failed"
docker run --rm -v "${p}_redisdata:/data" redis:7-alpine sh -c 'redis-server --appendonly yes --daemonize yes >/dev/null && sleep 1 && redis-cli set k v >/dev/null && redis-cli shutdown' >/dev/null 2>&1 ||
	fail "populating the Redis volume failed"
before_pg=$(listing "${p}_pgdata")
before_r=$(listing "${p}_redisdata")
[ -n "$before_pg" ] && grep -q PG_VERSION <<<"$before_pg" || fail "Phase 1-like volume not initialized"
dc "$p" release up -d postgres redis >/dev/null 2>&1 || true
[ "$(wait_exit "$p-postgres-1")" = 78 ] && docker logs "$p-postgres-1" 2>&1 | grep -q "without an environment marker" &&
	echo "ok   Phase 1-like PostgreSQL volume refused for release" || fail "Phase 1-like volume: $(docker logs --tail 3 "$p-postgres-1" 2>&1)"
[ "$(wait_exit "$p-redis-1")" = 78 ] && echo "ok   unmarked Redis volume refused for release" || fail "unmarked Redis volume"
[ "$(listing "${p}_pgdata")" = "$before_pg" ] && echo "ok   Phase 1-like volume unchanged" || fail "Phase 1-like volume changed"
[ "$(listing "${p}_redisdata")" = "$before_r" ] && echo "ok   Redis volume unchanged" || fail "Redis volume changed"

# 4. A pgvector volume from before the guard, opened with its explicit environment.
p=$PREFIX-legacy
dc "$p" "$p" create postgres >/dev/null 2>&1 || fail "create $p failed"
docker run --rm -v "${p}_pgdata:/var/lib/postgresql/data" -e POSTGRES_PASSWORD=test-only "$PGV" \
	sh -c 'docker-entrypoint.sh postgres >/tmp/log 2>&1 & for i in $(seq 60); do pg_isready -q -h 127.0.0.1 && break; sleep 1; done; kill -INT "$(head -1 "$PGDATA/postmaster.pid")"; while [ -e "$PGDATA/postmaster.pid" ]; do sleep 1; done' ||
	fail "initializing the legacy volume failed"
dc "$p" "$p" up -d postgres >/dev/null 2>&1 || fail "legacy start: up failed"
wait_health "$p-postgres-1" && echo "ok   legacy volume starts with its explicit environment" || fail "legacy start: not healthy: $(docker logs --tail 3 "$p-postgres-1" 2>&1)"
[ "$(marker "${p}_pgdata")" = "(none)" ] && echo "ok   no marker written into the legacy volume" || fail "a marker was written into the legacy volume"
dc "$p" "$p" stop postgres >/dev/null 2>&1 || true

echo "Containers and volumes of $PREFIX-fresh, $PREFIX-phase1 and $PREFIX-legacy are left in place."
echo "Removing them needs its own approval: for p in $PREFIX-fresh $PREFIX-phase1 $PREFIX-legacy; do docker compose -p \$p -f docker-compose.yml down -v; done (with BGW_DATA_ENV set)"
[ "$fails" = 0 ] || {
	echo "$fails failure(s)"
	exit 1
}
echo PASS
