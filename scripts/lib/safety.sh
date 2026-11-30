# Safety checks shared by the M8 scripts (scripts/bench, scripts/demo,
# scripts/devdb). Sourced, not run. Every destructive step goes through
# these functions, which fail closed: any Docker error, unexpected resource
# or ambiguous ownership stops the script before anything is removed.

# The only project whose volumes these scripts may delete: the disposable
# project the user explicitly approved for "down -v" (D-74).
APPROVED_PROJECT=bgw-m8
# The development Compose project, never touched by these scripts.
DEV_PROJECT=${DEV_PROJECT:-blockchain-governance-watch}

die() {
	echo "ERROR: $*" >&2
	exit 1
}

# require_disposable_project NAME: exactly the approved project.
require_disposable_project() {
	[ "$1" = "$APPROVED_PROJECT" ] ||
		die "refusing project '$1': only the approved disposable project '$APPROVED_PROJECT' is used"
	[ "$1" != "$DEV_PROJECT" ] || die "refusing the development project '$1'"
}

# volume_labels NAME: prints "<project label>|<volume label>" of an existing
# volume, "ABSENT" if Docker reports no such volume; any other Docker error
# stops the script.
volume_labels() {
	local out
	if out=$(docker volume inspect -f '{{index .Labels "com.docker.compose.project"}}|{{index .Labels "com.docker.compose.volume"}}' "$1" 2>&1); then
		echo "$out"
	elif echo "$out" | grep -qi 'no such volume'; then
		echo ABSENT
	else
		die "inspecting volume $1 failed: $out"
	fi
}

# dev_fingerprint: the development project's volumes and containers, to
# prove a destructive step left them alone. Docker errors stop the script.
dev_fingerprint() {
	local vols ctrs
	vols=$(docker volume ls -q --filter "label=com.docker.compose.project=$DEV_PROJECT") || die "listing volumes failed"
	ctrs=$(docker ps -aq --no-trunc --filter "label=com.docker.compose.project=$DEV_PROJECT") || die "listing containers failed"
	printf '%s\n%s\n' "$vols" "$ctrs" | sort
}

# check_project_identity NAME COMPOSE_FUNCTION: before a "down -v",
#   - every volume the Compose file declares, <NAME>_<key>, either does not
#     exist or carries exactly the labels project=NAME and volume=<key>;
#   - every volume labelled with the project is one of those;
#   - no volume named <NAME>_* lacks the project's label (ambiguous);
#   - every container labelled with the project is named <NAME>-*.
# It prints the expected volume names.
check_project_identity() {
	local p=$1 compose=$2 keys key name labels v c cname expected=""
	require_disposable_project "$p"
	keys=$("$compose" config --volumes) || die "reading the Compose volumes of $p failed"
	[ -n "$keys" ] || die "the Compose file of $p declares no volumes"
	for key in $keys; do
		name="${p}_${key}"
		labels=$(volume_labels "$name") || exit 1
		case $labels in
		ABSENT | "$p|$key") ;;
		*) die "volume $name exists but is labelled '$labels', not '$p|$key': ownership unclear, not removing it" ;;
		esac
		expected="$expected $name"
	done
	v=$(docker volume ls -q --filter "label=com.docker.compose.project=$p") || die "listing the volumes of $p failed"
	for name in $v; do
		case " $expected " in *" $name "*) ;; *) die "volume $name is labelled $p but is not declared by its Compose file" ;; esac
	done
	v=$(docker volume ls -q --filter "name=${p}_") || die "listing volumes failed"
	for name in $v; do
		case $name in "${p}_"*) ;; *) continue ;; esac # the filter matches substrings
		labels=$(volume_labels "$name") || exit 1
		case $labels in "$p|"?*) ;; *) die "volume $name has the project's name but labels '$labels': ownership unclear" ;; esac
	done
	c=$(docker ps -aq --filter "label=com.docker.compose.project=$p") || die "listing the containers of $p failed"
	for v in $c; do
		cname=$(docker inspect -f '{{.Name}}' "$v") || die "inspecting container $v failed"
		case $cname in "/${p}-"*) ;; *) die "container '$cname' is labelled $p but not named ${p}-*" ;; esac
	done
	echo "$expected"
}

# safe_down NAME COMPOSE_FUNCTION: "down -v" of the approved disposable
# project only, after the identity checks; it must succeed, must remove
# exactly the expected volumes, and must leave the development project
# unchanged.
safe_down() {
	local p=$1 compose=$2 expected before after name
	expected=$(check_project_identity "$p" "$compose") || exit 1
	before=$(dev_fingerprint) || exit 1
	"$compose" down -v --remove-orphans >/dev/null 2>&1 || die "docker compose -p $p down -v failed"
	after=$(dev_fingerprint) || exit 1
	[ "$before" = "$after" ] || die "the development project changed during 'down -v' of $p"
	for name in $expected; do
		[ "$(volume_labels "$name")" = ABSENT ] || die "volume $name still present after down -v"
	done
}
