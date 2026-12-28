#!/usr/bin/env bash
. "$(dirname "$0")/lib.sh"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
P1='<script>alert(1)</script>'
P2='<img src=x onerror=alert(1)>'
P3='"><svg/onload=alert(1)>'

step "Skladištenje XSS-a odbijeno validacijom ulaza (whitelisting)"
for p in "$P1" "$P2" "$P3"; do
  body=$(printf '{"firstName":"%s","lastName":"Test","email":"xss@example.com","password":"Abcdef1!xy","passwordRepeat":"Abcdef1!xy"}' "${p//\"/\\\"}")
  dev "ime pri registraciji: $p" 400 anon POST /register "$body"
  dev "naziv foldera: $p" 400 ana POST /folders "$(printf '{"name":"%s"}' "${p//\"/\\\"}")"
  dev "naziv grupe: $p" 400 ana POST /groups "$(printf '{"name":"%s"}' "${p//\"/\\\"}")"
done
echo x > "$tmp/$P2.txt"
if $D upload -e 400 ana "$tmp/$P2.txt" >/dev/null 2>&1; then ok "naziv otpremljene datoteke sa HTML-om (HTTP 400)"; else fail "datoteka sa HTML-om u nazivu je prihvaćena"; fi

step "Tekst koji server prihvata mora da se prikaže kao tekst (kodiranje izlaza)"
dev "interna notifikacija sa HTML-om se čuva kakva jeste" 201 internal POST /internal/notifications \
  '{"userId":"{ana.id}","type":"info","title":"<img src=x onerror=alert(1)>","message":"<script>alert(2)</script>"}'
warn "RUČNO: prijavi se u klijentu kao ana i otvori notifikacije. Naslov i poruka moraju da se vide kao običan tekst, bez iskačućeg prozora."

step "Zaštita u pregledaču"
hdr=$(curl -skI "$GW/index.html")
echo "$hdr" | grep -qi '^content-security-policy:' && ok "Content-Security-Policy postoji" || fail "nema Content-Security-Policy"
echo "$hdr" | grep -qi '^x-content-type-options: *nosniff' && ok "X-Content-Type-Options: nosniff" || fail "nema nosniff"
echo "$hdr" | grep -qi '^x-frame-options' && ok "X-Frame-Options postoji" || fail "nema X-Frame-Options"

step "Klijentski kod: ubacivanje HTML-a"
found=$(grep -nE 'innerHTML|outerHTML|insertAdjacentHTML|document\.write' client/js/*.js 2>/dev/null \
  | grep -vF -e 'innerHTML = ""' -e "innerHTML = ''" || true)
if [ -n "$found" ]; then
  echo "$found"
  warn "gore su mesta koja ubacuju HTML. Svako mora da se proveri: tekst iz servera ne sme tamo da ide."
else
  ok "klijent ne ubacuje HTML (innerHTML se koristi samo za pražnjenje kontejnera)"
fi

finish