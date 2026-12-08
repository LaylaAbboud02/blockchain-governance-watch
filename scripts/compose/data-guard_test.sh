#!/usr/bin/env bash
# Tests of the data-directory guard (D-104) in temporary directories, with a
# stub in place of the image entrypoint. No Docker.
#
#   scripts/compose/data-guard_test.sh
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
GUARD=$HERE/data-guard.sh
INITDB=$HERE/initdb/00-bgw-data-env.sh
TMP=$(mktemp -d)
trap 'rm -rf -- "${TMP:?}"' EXIT
fails=0
fail() {
	echo "FAIL $1"
	fails=$((fails + 1))
}

# The stub entrypoint records its arguments, so a start is visible.
STUB=$TMP/entrypoint
printf '#!/bin/sh\necho "STARTED $*"\n' >"$STUB"
chmod 755 "$STUB"

# fingerprint DIR: names, modes and contents of every file below DIR.
fingerprint() { (cd "$1" && find . -exec ls -ld {} + | awk '{print $1, $NF}' && find . -type f -exec cksum {} +) | sort; }

# run ENV DIR MODE: runs the guard; sets $out and $status.
run() {
	status=0
	if [ "$1" = UNSET ]; then
		out=$(env -u BGW_DATA_ENV sh "$GUARD" "$2" "$3" -- "$STUB" postgres -c x 2>&1) || status=$?
	else
		out=$(BGW_DATA_ENV=$1 sh "$GUARD" "$2" "$3" -- "$STUB" postgres -c x 2>&1) || status=$?
	fi
}

# starts NAME: the guard ran the entrypoint with its arguments.
starts() { [ "$status" = 0 ] && grep -qx "STARTED postgres -c x" <<<"$out" && echo "ok   $1" || fail "$1: status $status: $out"; }
# refuses NAME TEXT: exit 78, a message containing TEXT, no start.
refuses() {
	[ "$status" = 78 ] && grep -qF -- "$2" <<<"$out" && ! grep -q STARTED <<<"$out" && echo "ok   $1" ||
		fail "$1: want exit 78 and '$2', got status $status: $out"
}

# A populated directory standing for existing data (PostgreSQL-like files).
populate() {
	mkdir -p "$1/base/1"
	echo 17 >"$1/PG_VERSION"
	echo data >"$1/base/1/112"
	chmod 700 "$1"
}

d=$TMP/empty-now && mkdir "$d"
run release "$d" now && starts "empty directory starts (now)"
[ "$(cat "$d/bgw-data-env" 2>/dev/null)" = release ] && echo "ok   marker written (now)" || fail "marker not written (now)"

d=$TMP/empty-initdb && mkdir "$d"
run release "$d" initdb && starts "empty directory starts (initdb)"
[ ! -e "$d/bgw-data-env" ] && echo "ok   marker left to initialization (initdb)" || fail "guard wrote a marker in initdb mode"

d=$TMP/match && populate "$d" && echo bgw-demo >"$d/bgw-data-env"
before=$(fingerprint "$d")
run bgw-demo "$d" initdb && starts "matching marker starts"
[ "$(fingerprint "$d")" = "$before" ] && echo "ok   matching marker: nothing changed" || fail "matching marker: directory changed"

d=$TMP/other && populate "$d" && echo bgw-p2 >"$d/bgw-data-env"
before=$(fingerprint "$d")
run release "$d" initdb && refuses "different marker refused" "belongs to data environment 'bgw-p2', but BGW_DATA_ENV is 'release'"
run bgw-demo "$d" now && refuses "different marker refused (now)" "belongs to data environment 'bgw-p2'"
[ "$(fingerprint "$d")" = "$before" ] && echo "ok   different marker: nothing changed" || fail "different marker: directory changed"

d=$TMP/phase1 && populate "$d"
before=$(fingerprint "$d")
run release "$d" initdb && refuses "unmarked data refused for release" "without an environment marker"
run release "$d" now && refuses "unmarked data refused for release (now)" "without an environment marker"
[ "$(fingerprint "$d")" = "$before" ] && echo "ok   unmarked data: nothing changed" || fail "unmarked data: directory changed"

run bgw-p2 "$d" initdb && starts "unmarked data starts with an explicit environment"
run bgw-m8-demo "$d" now && starts "unmarked data starts with an explicit environment (now)"
[ "$(fingerprint "$d")" = "$before" ] && echo "ok   legacy start: nothing written" || fail "legacy start: directory changed"

d=$TMP/fresh && mkdir "$d"
run UNSET "$d" now && refuses "BGW_DATA_ENV unset refused" "BGW_DATA_ENV is not set"
run "" "$d" now && refuses "BGW_DATA_ENV empty refused" "BGW_DATA_ENV is not set"
run 'Release' "$d" now && refuses "upper case refused" "may contain only"
run 'a/b' "$d" now && refuses "slash refused" "may contain only"
run 'a b' "$d" now && refuses "space refused" "may contain only"
[ -z "$(ls -A "$d")" ] && echo "ok   refused start writes nothing" || fail "a refused start wrote into $d"
run release "$TMP/missing" now && refuses "missing directory refused" "does not exist"
run release "$d" other && refuses "unknown mode refused" "unknown marker mode"

status=0
out=$(BGW_DATA_ENV=release sh "$GUARD" "$d" now "$STUB" 2>&1) || status=$?
[ "$status" = 64 ] && echo "ok   usage error without --" || fail "usage: status $status: $out"

# The entrypoint's exit status is the container's (exec, no wrapper).
printf '#!/bin/sh\nexit 3\n' >"$TMP/exit3" && chmod 755 "$TMP/exit3"
d=$TMP/exec && mkdir "$d"
status=0
BGW_DATA_ENV=release sh "$GUARD" "$d" now -- "$TMP/exit3" 2>/dev/null || status=$?
[ "$status" = 3 ] && echo "ok   entrypoint status passed through" || fail "entrypoint status: $status"

# The first-initialization script writes the marker, whether the image's
# entrypoint runs it or sources it, and fails without BGW_DATA_ENV.
[ -x "$INITDB" ] && head -1 "$INITDB" | grep -qx '#!/bin/sh' && echo "ok   initdb script is executable with a shebang" || fail "$INITDB: not executable or no shebang"
for how in run source; do
	d=$TMP/pgdata-$how && mkdir "$d"
	if [ $how = run ]; then cmd="'$INITDB'"; else cmd=". '$INITDB'"; fi
	out=$(PGDATA=$d BGW_DATA_ENV=bgw-demo bash -c "set -e; $cmd" 2>&1) &&
		[ "$(cat "$d/bgw-data-env")" = bgw-demo ] && echo "ok   initdb script writes the marker ($how)" || fail "initdb script ($how): $out"
	d=$TMP/pgdata-$how-unset && mkdir "$d"
	if out=$(env -u BGW_DATA_ENV PGDATA="$d" bash -c "set -e; $cmd" 2>&1); then
		fail "initdb script ($how) without BGW_DATA_ENV succeeded"
	else
		[ ! -e "$d/bgw-data-env" ] && echo "ok   initdb script fails without BGW_DATA_ENV ($how)" || fail "initdb script ($how) wrote a marker without BGW_DATA_ENV"
	fi
done

[ "$fails" = 0 ] || {
	echo "$fails failure(s)"
	exit 1
}
echo PASS
