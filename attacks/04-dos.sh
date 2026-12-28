#!/usr/bin/env bash
. "$(dirname "$0")/lib.sh"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

step "1. poplava zahteva ka gateway-u (300 zahteva, 30 paralelno)"
out=$(seq 1 300 | xargs -P 30 -I{} curl -sk -o /dev/null -w '%{http_code}\n' "$GW/folders" | sort | uniq -c)
echo "$out"
echo "$out" | grep -q ' 429$' && ok "gateway vraća 429 posle prekoračenja ograničenja" || fail "gateway ne ograničava broj zahteva"

step "2. spora veza (Slowloris): zaglavlja stižu veoma sporo"
if exec 3<>"/dev/tcp/localhost/${USERS_PORT:-8081}" 2>/dev/null; then
  printf 'GET /health HTTP/1.1\r\nHost: localhost\r\nX-Slow: a' >&3
  sleep 7
  read -r -t 1 _ <&3; rc=$?
  if [ "$rc" -gt 128 ]; then fail "server još drži sporu vezu posle 7 s"; else ok "server je prekinuo sporu vezu (ReadHeaderTimeout 5 s)"; fi
  exec 3>&- 3<&-
else
  warn "ne mogu da se povežem na Users servis (port ${USERS_PORT:-8081})"
fi

step "3. ogroman zahtev"
head -c 2000000 /dev/zero | tr '\0' 'a' > "$tmp/big.json"
c=$(code -X POST "$USERS/register" -H 'Content-Type: application/json' --data-binary @"$tmp/big.json")
case "$c" in 400|413) ok "preveliko telo je odbijeno (HTTP $c)";; *) fail "preveliko telo nije odbijeno (HTTP $c)";; esac

step "4. zaobilaženje ograničenja lažnim zaglavljem"
out=$(for i in $(seq 1 120); do code "$GW/folders" -H "X-Forwarded-For: 172.16.$((i % 250)).$i"; echo; done | sort | uniq -c)
echo "$out"
echo "$out" | grep -q ' 429$' && ok "lažno X-Forwarded-For ne zaobilazi ograničenje" || fail "ograničenje se zaobilazi lažnim zaglavljem"

finish