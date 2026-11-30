# Safety checks shared by the M8 scripts (scripts/bench, scripts/demo,
# scripts/devdb). Sourced, not run. Every destructive step goes through
# these functions, which fail loudly instead of continuing.

# The development Compose project, never touched by these scripts.
DEV_PROJECT=${DEV_PROJECT:-blockchain-governance-watch}

die() {
	echo "ERROR: $*" >&2
	exit 1
}

# require_disposable_project NAME: only bgw-m8 or bgw-m8-<suffix>.
require_disposable_project() {
	case $1 in
	bgw-m8 | bgw-m8-*) ;;
	*) die "refusing project '$1': only disposable bgw-m8 projects are used" ;;
	esac
	[ "$1" != "$DEV_PROJECT" ] || die "refusing the development project '$1'"
}

# dev_fingerprint: the development project's volumes and containers (names
# and IDs), to prove a destructive step left them alone.
dev_fingerprint() {
	{
		docker volume ls -q --filter "label=com.docker.compose.project=$DEV_PROJECT"
		docker ps -aq --no-trunc --filter "label=com.docker.compose.project=$DEV_PROJECT"
	} | sort
}

# check_project_identity NAME: every container and volume labelled with the
# project carries its name prefix; anything else aborts.
check_project_identity() {
	local p=$1 v c name
	require_disposable_project "$p"
	for v in $(docker volume ls -q --filter "label=com.docker.compose.project=$p"); do
		case $v in "${p}_"*) ;; *) die "volume '$v' is labelled $p but not named ${p}_*" ;; esac
	done
	for c in $(docker ps -aq --filter "label=com.docker.compose.project=$p"); do
		name=$(docker inspect -f '{{.Name}}' "$c")
		case $name in "/${p}-"*) ;; *) die "container '$name' is labelled $p but not named ${p}-*" ;; esac
	done
}

# safe_down NAME COMPOSE_FUNCTION: "down -v" of the disposable project only,
# after the identity checks; it must succeed, must remove exactly the
# project's volumes, and must leave the development project unchanged.
safe_down() {
	local p=$1 compose=$2 before after left
	check_project_identity "$p"
	before=$(dev_fingerprint)
	"$compose" down -v --remove-orphans >/dev/null 2>&1 || die "docker compose -p $p down -v failed"
	after=$(dev_fingerprint)
	[ "$before" = "$after" ] || die "the development project changed during 'down -v' of $p"
	left=$(docker volume ls -q --filter "label=com.docker.compose.project=$p")
	[ -z "$left" ] || die "volumes of $p still present after down -v: $left"
}
