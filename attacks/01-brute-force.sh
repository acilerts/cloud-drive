#!/usr/bin/env bash
. "$(dirname "$0")/lib.sh"
VICTIM="${DEV_CARA_EMAIL:?DEV_CARA_EMAIL nije u .env}"
PASS="${DEV_CARA_PASSWORD:?DEV_CARA_PASSWORD nije u .env}"
MAX="${MAX_LOGIN_FAILURES:-5}"
json() { printf '{"email":"%s","password":"%s"}' "$1" "$2"; }

step "1. pogađanje jednokratnog koda (OTP) posle tačne lozinke"
check "prijava sa tačnom lozinkom šalje kod" 200 "$(code -X POST "$USERS/login" -H 'Content-Type: application/json' -d "$(json "$VICTIM" "$PASS")")"
for guess in 000000 111111 222222 333333 444444 555555; do
  check "pogrešan kod $guess" 401 "$(code -X POST "$USERS/login/verify" -H 'Content-Type: application/json' -d "{\"email\":\"$VICTIM\",\"otp\":\"$guess\"}")"
done
warn "RUČNO: otvori Mailpit (http://localhost:8025), uzmi PRAVI kod i pošalji ga na /login/verify: mora da vrati 401 jer je dozvoljeno najviše 5 pokušaja."

step "2. pogađanje lozinke: zaključavanje naloga posle $MAX pokušaja"
for i in $(seq 1 "$MAX"); do
  check "pogrešna lozinka #$i" 401 "$(code -X POST "$USERS/login" -H 'Content-Type: application/json' -d "$(json "$VICTIM" "Pogresna-$i-Lozinka!")")"
done
check "sledeći pokušaj: nalog je zaključan" 429 "$(code -X POST "$USERS/login" -H 'Content-Type: application/json' -d "$(json "$VICTIM" "Pogresna-x-Lozinka!")")"
check "čak i TAČNA lozinka je odbijena dok je nalog zaključan" 429 "$(code -X POST "$USERS/login" -H 'Content-Type: application/json' -d "$(json "$VICTIM" "$PASS")")"

step "3. poplava pokušaja prijave preko gateway-a, sa lažnim X-Forwarded-For"
out=$(for i in $(seq 1 60); do
  code -X POST "$GW/login" -H "X-Forwarded-For: 10.9.$((i % 250)).$i" -H 'Content-Type: application/json' \
    -d '{"email":"x@example.com","password":"x"}'; echo
done | sort | uniq -c)
echo "$out"
echo "$out" | grep -q ' 429$' && ok "gateway ograničava pokušaje i uprkos lažnom zaglavlju" || fail "gateway ne vraća 429"

echo; echo "Nalog $VICTIM ostaje zaključan LOCKOUT_DURATION (podrazumevano 15m)."
finish