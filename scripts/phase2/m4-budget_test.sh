#!/usr/bin/env bash
# Tests of the M4 cross-ledger spending cap (m4-budget.sh) on a journal in a
# new temporary directory (left for the system's temporary-file cleanup).
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
TMP=$(mktemp -d)
export M4_JOURNAL=$TMP/journal.tsv
B=$HERE/m4-budget.sh
fails=0
ok() { echo "ok   $1"; }
bad() {
	echo "FAIL $1"
	fails=$((fails + 1))
}
expect_ok() {
	local n=$1 out
	shift
	if out=$("$@" 2>&1); then ok "$n"; else bad "$n: $out"; fi
}
expect_err() {
	local n=$1 w=$2 out
	shift 2
	if out=$("$@" 2>&1); then
		bad "$n: accepted: $out"
	elif grep -qF -- "$w" <<<"$out"; then ok "$n"; else bad "$n: $out"; fi
}

[ "$("$B" begin demo-rehearsal bgw-demo 0 0.05)" = 0.050000 ] && ok "begin prints AI_BUDGET_USD = before + cap" || bad "begin output"
expect_err "second open step refused" "still open" "$B" begin p2-questions bgw_p2 1.721379 0.05
expect_ok "end records the spend" "$B" end demo-rehearsal 0.021
expect_err "demo share exhausted" "left for bgw-demo" "$B" begin demo-recording bgw-demo 0 0.05
[ "$("$B" begin demo-recording bgw-demo 0 0.029)" = 0.029000 ] && ok "rest of the demo share allowed" || bad "demo rest"
expect_ok "end demo recording" "$B" end demo-recording 0.010
expect_err "bgw_p2 share capped at 0.10" "left for bgw_p2" "$B" begin p2-questions bgw_p2 1.721379 0.11
[ "$("$B" begin p2-questions bgw_p2 1.721379 0.10)" = 1.821379 ] && ok "bgw_p2 step at its share" || bad "p2 begin"
[[ $("$B" status) == *'used $0.131000 of $0.15'* ]] && ok "an open step counts at its full cap" || bad "open status: $("$B" status)"
expect_ok "end p2" "$B" end p2-questions 1.761379
[[ $("$B" status) == *'used $0.071000 of $0.15'* ]] && ok "status total" || bad "status: $("$B" status)"
expect_err "total cap holds across ledgers" "exceeds the M4 total left" "$B" begin p2-more bgw_p2 1.761379 0.08
expect_err "duplicate step name" "already in the journal" "$B" begin p2-questions bgw_p2 1.76 0.01
expect_err "unknown ledger" "unknown ledger" "$B" begin x other 0 0.01
expect_err "not a number" "not a non-negative" "$B" begin y bgw_p2 abc 0.01
chmod 644 "$M4_JOURNAL"
expect_err "readable journal refused" "chmod 600" "$B" status
[ "$fails" = 0 ] || {
	echo "$fails failure(s)"
	exit 1
}
echo PASS
