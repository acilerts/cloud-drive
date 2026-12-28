#!/usr/bin/env bash
cd "$(dirname "${BASH_SOURCE[0]}")/.." || exit 2

envget() {
  local v
  v=$(sed -n "s/^$1=//p" .env | tail -n 1 | tr -d '\r')
  v="${v%%[[:space:]]#*}"
  v="${v%"${v##*[![:space:]]}"}"
  v="${v#\"}"; v="${v%\"}"; v="${v#\'}"; v="${v%\'}"
  printf '%s' "${v:-${2:-}}"
}

D=./bin/dev
[ -x "$D" ] || { echo "nema bin/dev: pokreni 'go build -o bin/dev ./cmd/dev'"; exit 2; }
GW="${ATTACK_GATEWAY:-https://localhost:8080}"
USERS_PORT=$(envget USERS_PORT 8081)
USERS="http://localhost:${USERS_PORT}"
MAX_LOGIN_FAILURES=$(envget MAX_LOGIN_FAILURES 5)
DEV_CARA_EMAIL=$(envget DEV_CARA_EMAIL)
DEV_CARA_PASSWORD=$(envget DEV_CARA_PASSWORD)
FAILED=0
step() { printf '\n== %s\n' "$*"; }
ok()   { printf 'OK    %s\n' "$*"; }
warn() { printf 'PAZNJA %s\n' "$*"; }
fail() { printf 'FAIL  %s\n' "$*"; FAILED=1; }
code() { curl -sk -o /dev/null -w '%{http_code}' "$@"; }
check() { if [ "$2" = "$3" ]; then ok "$1 (HTTP $3)"; else fail "$1 (očekivano $2, dobijeno $3)"; fi; }
dev() { local desc="$1" want="$2"; shift 2
  if $D call -e "$want" "$@" >/dev/null 2>&1; then ok "$desc (HTTP $want)"; else fail "$desc (očekivan HTTP $want)"; fi; }
finish() { echo; if [ "$FAILED" = 0 ]; then echo "SVE PROVERE SU PROŠLE"; else echo "NEKE PROVERE NISU PROŠLE"; exit 1; fi; }