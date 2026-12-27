#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
D=./bin/dev
SEARCH="${SEARCH_PATH:-/search}"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
step() { printf '\n== %s\n' "$*"; }

step "priprema test korisnika"
$D setup >/dev/null

step "Ana pravi foldere i datoteku"
$D call -e 201 -s FOLDER ana POST /folders "{\"name\":\"Smoke-$RANDOM\"}" >/dev/null
$D call -e 201 -s SUB ana POST /folders '{"name":"Podfolder","parentId":"{FOLDER}"}' >/dev/null
echo "prvi sadrzaj" > "$tmp/smoke.txt"
$D upload -e 201 -s FILE ana "$tmp/smoke.txt" '{SUB}' >/dev/null
sleep 2

step "Ben pre deljenja nema pristup"
$D call -e 404 ben GET '/folders/contents?parentId={FOLDER}' >/dev/null
$D call -e 404 ben GET '/files/{FILE}/download' >/dev/null

step "Ana deli folder i datoteku Benu"
$D call -e 201 -s SHARE ana POST /shares '{"resourceId":"{FOLDER}","granteeType":"user","email":"{ben.email}"}' >/dev/null
$D call -e 201 -s FSHARE ana POST /shares '{"resourceId":"{FILE}","granteeType":"user","email":"{ben.email}"}' >/dev/null
sleep 2

step "Ben vidi i preuzima, ali ne menja"
$D call -e 200 ben GET '/folders/contents?parentId={FOLDER}' >/dev/null
$D call -e 200 ben GET '/folders/contents?parentId={SUB}' >/dev/null
$D call -e 200 ben GET '/files/{FILE}/download' >/dev/null
$D call -e 200 ben GET /shares/with-me >/dev/null
$D call -e 200 ben GET "$SEARCH?q=smoke" >/dev/null
$D call -e 200 ben GET '/files/{FILE}/details' >/dev/null
$D call -e 404 ben PATCH '/files/{FILE}' '{"name":"hakovano.txt"}' >/dev/null
$D call -e 404 ben PATCH '/folders/{FOLDER}' '{"name":"hakovano"}' >/dev/null
$D upload -e 404 -v '{FILE}' ben "$tmp/smoke.txt" >/dev/null

step "Nova verzija i notifikacije"
echo "drugi sadrzaj" > "$tmp/smoke.txt"
$D upload -e 201 -v '{FILE}' ana "$tmp/smoke.txt" >/dev/null
sleep 2
$D call -e 200 ben GET /notifications >/dev/null

step "Keš: preuzimanja zaredom"
for i in 1 2 3 4; do $D call -e 200 ana GET '/files/{FILE}/download' >/dev/null; done

step "API composition: metapodaci i deljenje"
$D call -e 200 ana GET '/files/{FILE}/details' >/dev/null

step "Opoziv deljenja"
$D call -e 204 ana DELETE '/shares/{FSHARE}' >/dev/null
$D call -e 204 ana DELETE '/shares/{SHARE}' >/dev/null
$D call -e 404 ben GET '/files/{FILE}/download' >/dev/null
$D call -e 404 ben GET '/folders/contents?parentId={FOLDER}' >/dev/null

step "Istorija aktivnosti"
$D call -e 200 ana GET /activity >/dev/null

printf '\nSVE PROVERE SU PROŠLE\n'