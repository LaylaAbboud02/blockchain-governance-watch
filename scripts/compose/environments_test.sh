#!/usr/bin/env bash
# Every Compose environment of this repository still resolves to its own
# project, volumes and data environment, with the data-directory guard in
# front of PostgreSQL and Redis (D-104). Only "docker compose config" runs:
# no container, volume or network is created.
#
#   scripts/compose/environments_test.sh
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
fails=0
PG_IMAGE=pgvector/pgvector:0.8.7-pg17-bookworm@sha256:b513c48566e4777cd3370451400000c78eda6a08131d68f4c31d4a76f27bd8fd

# Shell values must not leak into the checks below.
unset BGW_DATA_ENV COMPOSE_PROJECT_NAME COMPOSE_FILE COMPOSE_PROFILES POSTGRES_DB

# check NAME PROJECT DATA_ENV DB [compose arguments before "config"...]
check() {
	local name=$1 project=$2 want_env=$3 want_db=$4 cfg problems
	shift 4
	if ! cfg=$(cd "$REPO" && docker compose -p "$project" "$@" -f docker-compose.yml --profile tools --profile demo --profile bench config --format json 2>&1); then
		echo "FAIL $name: docker compose config failed: $cfg"
		fails=$((fails + 1))
		return
	fi
	problems=$(jq -r --arg p "$project" --arg env "$want_env" --arg db "$want_db" --arg img "$PG_IMAGE" '
		def guard(dir; mode): .entrypoint == ["sh", "/bgw/data-guard.sh", dir, mode, "--", "docker-entrypoint.sh"];
		[ (if .volumes.pgdata.name != "\($p)_pgdata" then "pgdata volume \(.volumes.pgdata.name)" else empty end),
		  (if .volumes.redisdata.name != "\($p)_redisdata" then "redisdata volume \(.volumes.redisdata.name)" else empty end),
		  (.services.postgres |
			(if .image != $img then "postgres image \(.image)" else empty end),
			(if .environment.BGW_DATA_ENV != $env then "postgres BGW_DATA_ENV \(.environment.BGW_DATA_ENV)" else empty end),
			(if .labels["bgw.data-environment"] != $env then "postgres label \(.labels["bgw.data-environment"])" else empty end),
			(if .environment.POSTGRES_DB != $db then "database \(.environment.POSTGRES_DB)" else empty end),
			(if guard("/var/lib/postgresql/data"; "initdb") | not then "postgres entrypoint \(.entrypoint)" else empty end),
			(if .command != ["postgres"] then "postgres command \(.command)" else empty end)),
		  (.services.redis |
			(if .environment.BGW_DATA_ENV != $env then "redis BGW_DATA_ENV \(.environment.BGW_DATA_ENV)" else empty end),
			(if guard("/data"; "now") | not then "redis entrypoint \(.entrypoint)" else empty end),
			(if .command != ["redis-server", "--appendonly", "yes"] then "redis command \(.command)" else empty end)),
		  (.services | to_entries[] | select(.key != "postgres" and .key != "redis") |
			.key as $s | .value.volumes[]? | select(.type == "bind") | "\($s): bind mount \(.source)")
		] | .[]' <<<"$cfg")
	if [ -n "$problems" ]; then
		echo "FAIL $name:"$'\n'"$problems"
		fails=$((fails + 1))
	else
		echo "ok   $name ($project, BGW_DATA_ENV=$want_env)"
	fi
}

# The documented one-command start (README): BGW_DATA_ENV=release, project bgw-release.
(export BGW_DATA_ENV=release && check "release start" bgw-release release bgw)
# The scripted demonstrations and the benchmark (disposable project bgw-m8).
check "demonstrations (demo.env)" bgw-m8 bgw-m8-demo bgw --env-file scripts/demo/demo.env
check "autoscaling demo (autoscale.env)" bgw-m8 bgw-m8-demo bgw --env-file scripts/demo/autoscale.env
check "benchmark (bench.env)" bgw-m8 bgw-m8-demo bgw --env-file scripts/bench/bench.env
# The Phase 2 changed-page demonstration (D-105, disposable project bgw-demo).
check "changed-page demonstration (changed-page.env)" bgw-demo bgw-demo bgw --env-file scripts/demo/changed-page.env
if (cd "$REPO" && docker compose -p bgw-demo --env-file scripts/demo/changed-page.env -f docker-compose.yml --profile tools --profile bench config --format json) |
	jq -e '.services["ai-worker"].environment | .AI_DEMO_SITE == "bench-fixtures" and .BGW_DATA_ENV == "bgw-demo" and .AI_PROVIDER == "mock"' >/dev/null &&
	(cd "$REPO" && docker compose -p bgw-demo --env-file scripts/demo/changed-page.env -f docker-compose.yml --profile bench config --format json) |
	jq -e '.services["bench-server"].environment.BENCH_DEMO == "1"' >/dev/null; then
	echo "ok   demonstration: gate variables reach the ai-worker, bench site in demo mode, mock provider"
else
	echo "FAIL demonstration settings"
	fails=$((fails + 1))
fi
# No other environment enables the demonstration site.
for f in scripts/demo/demo.env scripts/demo/autoscale.env scripts/bench/bench.env; do
	if grep -q '^AI_DEMO_SITE=.' "$REPO/$f"; then
		echo "FAIL $f sets AI_DEMO_SITE"
		fails=$((fails + 1))
	fi
done
# The CI value.
(export BGW_DATA_ENV=ci && check "CI" bgw-ci ci bgw)

# Plain Compose without BGW_DATA_ENV fails closed (D-89), whatever the project.
for p in "" "-p blockchain-governance-watch" "-p bgw-release"; do
	# shellcheck disable=SC2086
	if out=$(cd "$REPO" && docker compose $p --env-file /dev/null -f docker-compose.yml config --quiet 2>&1); then
		echo "FAIL plain Compose ${p:-(default project)} without BGW_DATA_ENV resolved"
		fails=$((fails + 1))
	elif grep -q "BGW_DATA_ENV is not set" <<<"$out"; then
		echo "ok   plain Compose ${p:-(default project)} without BGW_DATA_ENV fails"
	else
		echo "FAIL plain Compose ${p:-(default project)}: unexpected error: $out"
		fails=$((fails + 1))
	fi
done

[ "$fails" = 0 ] || {
	echo "$fails failure(s)"
	exit 1
}
echo PASS
