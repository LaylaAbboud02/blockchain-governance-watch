#!/usr/bin/env bash
# Regression test of scripts/lib/safety.sh (D-74). It needs Docker and runs
# only while the approved disposable project bgw-m8 has no containers or
# volumes. It creates test volumes named bgw-m8_* that carry the marker
# label bgw.safety-test=1 and removes only volumes with that marker.
#
#   scripts/lib/safety_test.sh
set -uo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../.." && pwd)
P=bgw-m8
MARK=bgw.safety-test=1
failures=0

dc() { docker compose -p "$P" --env-file "$REPO/scripts/bench/bench.env" -f "$REPO/docker-compose.yml" --profile bench --profile demo --profile tools "$@"; }

[ -z "$(docker volume ls -q --filter "label=com.docker.compose.project=$P")$(docker volume ls -q --filter name=${P}_)$(docker ps -aq --filter "label=com.docker.compose.project=$P")" ] ||
	{ echo "bgw-m8 has resources; run this test only when it is empty" >&2; exit 2; }

cleanup() {
	local v
	for v in $(docker volume ls -q --filter "label=$MARK"); do
		case $v in "${P}_"*) docker volume rm "$v" >/dev/null ;; esac
	done
}
trap cleanup EXIT

# expect NAME OUTCOME MESSAGE-PART COMMAND...: runs COMMAND in a subshell that
# sources safety.sh; OUTCOME is "fail" or "pass".
expect() {
	local name=$1 outcome=$2 part=$3 out rc
	shift 3
	out=$(bash -c ". '$REPO/scripts/lib/safety.sh'; dc() { docker compose -p $P --env-file '$REPO/scripts/bench/bench.env' -f '$REPO/docker-compose.yml' --profile bench --profile demo --profile tools \"\$@\"; }; $*" 2>&1)
	rc=$?
	if { [ "$outcome" = fail ] && [ $rc -ne 0 ] && echo "$out" | grep -q -- "$part"; } ||
		{ [ "$outcome" = pass ] && [ $rc -eq 0 ]; }; then
		echo "PASS: $name"
	else
		echo "FAIL: $name (exit $rc): $out"
		failures=$((failures + 1))
	fi
}
volume() { docker volume create --label "$MARK" "$@" >/dev/null; }
present() { docker volume inspect "$1" >/dev/null 2>&1; }

expect "refuses the development project" fail "only the approved" "safe_down blockchain-governance-watch dc"
expect "refuses another bgw-m8 name" fail "only the approved" "safe_down bgw-m8-other dc"
expect "fails closed when Docker is unreachable" fail "failed" "DOCKER_HOST=unix:///nonexistent.sock safe_down $P dc"

volume "${P}_pgdata"
expect "refuses an expected volume without Compose labels" fail "ownership unclear" "safe_down $P dc"
present "${P}_pgdata" || { echo "FAIL: the unlabelled volume was removed"; failures=$((failures + 1)); }
cleanup

volume --label "com.docker.compose.project=$P" --label com.docker.compose.volume=other "${P}_pgdata"
expect "refuses an expected volume with the wrong volume label" fail "ownership unclear" "safe_down $P dc"
cleanup

volume --label com.docker.compose.project=elsewhere --label com.docker.compose.volume=pgdata "${P}_pgdata"
expect "refuses an expected volume owned by another project" fail "ownership unclear" "safe_down $P dc"
cleanup

volume --label "com.docker.compose.project=$P" --label com.docker.compose.volume=extra "${P}_extra"
expect "refuses a project volume the Compose file does not declare" fail "not declared" "safe_down $P dc"
present "${P}_extra" || { echo "FAIL: the undeclared volume was removed"; failures=$((failures + 1)); }
cleanup

volume "${P}_stray"
expect "refuses an unlabelled volume with the project's name" fail "ownership unclear" "safe_down $P dc"
cleanup

volume --label "com.docker.compose.project=$P" --label com.docker.compose.volume=pgdata "${P}_pgdata"
volume --label "com.docker.compose.project=$P" --label com.docker.compose.volume=redisdata "${P}_redisdata"
dev_before=$(docker volume ls -q --filter "label=com.docker.compose.project=blockchain-governance-watch" | sort)
expect "removes exactly the expected, correctly labelled volumes" pass "" "safe_down $P dc"
if present "${P}_pgdata" || present "${P}_redisdata"; then echo "FAIL: expected volumes still present"; failures=$((failures + 1)); fi
[ "$dev_before" = "$(docker volume ls -q --filter "label=com.docker.compose.project=blockchain-governance-watch" | sort)" ] ||
	{ echo "FAIL: development volumes changed"; failures=$((failures + 1)); }

[ $failures -eq 0 ] && echo "all safety checks passed" || { echo "$failures failure(s)"; exit 1; }
