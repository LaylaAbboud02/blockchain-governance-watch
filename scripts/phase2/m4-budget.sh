#!/usr/bin/env bash
# M4 spending cap across both application ledgers (bgw_p2 and the
# changed-page demonstration's bgw-demo database). Each database's ledger
# only caps itself, and the demonstration database starts from zero when it
# is new, so the M4 total is enforced here, in a private journal outside
# both databases (M4_JOURNAL, mode 600):
#
#   total of all M4 paid steps         <= $0.15
#   steps on bgw-demo (all together)   <= $0.05
#   steps on bgw_p2 (all together)     <= $0.10
#
#   m4-budget.sh status
#   m4-budget.sh begin STEP LEDGER BEFORE_USD STEP_CAP_USD   # prints AI_BUDGET_USD for the step's worker
#   m4-budget.sh end STEP AFTER_USD                          # records the step's actual spend
#
# begin refuses when another step is open or the step's cap exceeds what is
# left of the total or of its ledger's share; an open step counts at its full
# cap until it is ended, so a crashed step can never free budget by itself.
# The worker then runs with AI_BUDGET_USD = BEFORE + STEP_CAP, so that
# ledger refuses anything beyond the step's cap. Paid steps still need the
# owner's separate authorization; this only bounds them.
set -euo pipefail

JOURNAL=${M4_JOURNAL:?set M4_JOURNAL to the private journal file (outside the repository)}
TOTAL=0.15
die() {
	echo "ERROR: $*" >&2
	exit 1
}
ledger_cap() {
	case $1 in
	bgw-demo) echo 0.05 ;;
	bgw_p2) echo 0.10 ;;
	*) die "unknown ledger '$1' (bgw-demo or bgw_p2)" ;;
	esac
}
num() { [[ $1 =~ ^[0-9]+(\.[0-9]+)?$ ]] || die "'$1' is not a non-negative amount in USD"; }

[ -f "$JOURNAL" ] || (umask 077 && printf 'utc\tstate\tstep\tledger\tbefore\tcap\tafter\tspent\n' >"$JOURNAL")
mode=$(stat -c '%a' "$JOURNAL" 2>/dev/null || stat -f '%Lp' "$JOURNAL")
[ "$mode" = 600 ] || die "$JOURNAL has mode $mode; chmod 600 it"

# used [LEDGER]: closed spend plus the caps of open steps.
used() {
	awk -F'\t' -v l="${1:-}" 'NR > 1 && (l == "" || $4 == l) {
		if ($2 == "open") u += $6; else if ($2 == "closed") u += $8 } END { printf "%.6f", u + 0 }' "$JOURNAL"
}
open_step() { awk -F'\t' 'NR > 1 && $2 == "open" { print $3 }' "$JOURNAL"; }
left() { awk -v a="$1" -v b="$2" 'BEGIN { printf "%.6f", a - b }'; }
le() { awk -v a="$1" -v b="$2" 'BEGIN { exit !(a <= b + 1e-9) }'; }

case ${1:-} in
status)
	echo "M4 total: used \$$(used) of \$$TOTAL (left \$$(left $TOTAL "$(used)"))"
	for l in bgw-demo bgw_p2; do echo "  $l: used \$$(used $l) of \$$(ledger_cap $l)"; done
	o=$(open_step)
	[ -z "$o" ] || echo "  OPEN step: $o (counted at its full cap until ended)"
	;;
begin)
	[ $# = 5 ] || die "usage: $0 begin STEP LEDGER BEFORE_USD STEP_CAP_USD"
	step=$2 ledger=$3 before=$4 cap=$5
	num "$before"
	num "$cap"
	lc=$(ledger_cap "$ledger")
	[ -z "$(open_step)" ] || die "step '$(open_step)' is still open: end it first"
	! awk -F'\t' -v s="$step" 'NR > 1 && $3 == s { found = 1 } END { exit !found }' "$JOURNAL" ||
		die "step '$step' is already in the journal"
	le "$cap" "$(left $TOTAL "$(used)")" || die "step cap \$$cap exceeds the M4 total left (\$$(left $TOTAL "$(used)") of \$$TOTAL)"
	le "$cap" "$(left "$lc" "$(used "$ledger")")" || die "step cap \$$cap exceeds what is left for $ledger (\$$(left "$lc" "$(used "$ledger")") of \$$lc)"
	printf '%s\topen\t%s\t%s\t%s\t%s\t\t\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$step" "$ledger" "$before" "$cap" >>"$JOURNAL"
	awk -v b="$before" -v c="$cap" 'BEGIN { printf "%.6f\n", b + c }'
	;;
end)
	[ $# = 3 ] || die "usage: $0 end STEP AFTER_USD"
	step=$2 after=$3
	num "$after"
	[ "$(open_step)" = "$step" ] || die "step '$step' is not the open step"
	new=$(awk -F'\t' -v OFS='\t' -v s="$step" -v a="$after" -v t="$(date -u +%Y-%m-%dT%H:%M:%SZ)" '
		NR > 1 && $3 == s && $2 == "open" {
			spent = a - $5
			if (spent < 0) { print "after is below before" > "/dev/stderr"; exit 3 }
			$1 = t; $2 = "closed"; $7 = a; $8 = sprintf("%.6f", spent)
			if (spent > $6 + 1e-9) print "WARNING: the step spent more than its cap" > "/dev/stderr"
		} { print }' "$JOURNAL") || die "recording the end failed"
	printf '%s\n' "$new" >"$JOURNAL"
	"$0" status
	;;
*) die "usage: $0 status | begin STEP LEDGER BEFORE_USD STEP_CAP_USD | end STEP AFTER_USD" ;;
esac
