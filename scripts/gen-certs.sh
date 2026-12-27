#!/usr/bin/env bash

set -euo pipefail

cd "$(dirname "$0")/.."
OUT=certs
SERVICES=(users files notifications gateway analytics)

mkdir -p "$OUT"
chmod 700 "$OUT"

if [ ! -f "$OUT/ca.pem" ]; then
    cat > "$OUT/ca.cnf" << 'EOF'

[req]
distinguished_name = dn
x509_extensions = v3
prompt = no
[dn]
O = Cloud Drive Local Dev
CN = Cloud Drive Dev CA
[v3]
basicConstraints = critical,CA:TRUE
keyUsage = critical,keyCertSign,cRLSign
EOF
    openssl ecparam -name prime256v1 -genkey -noout -out "$OUT/ca-key.pem"
    openssl req -x509 -new -key "$OUT/ca-key.pem" -sha256 -days 825 \
        -config "$OUT/ca.cnf" -out "$OUT/ca.pem"
    rm "$OUT/ca.cnf"
    chmod 600 "$OUT/ca-key.pem"
    chmod 644 "$OUT/ca.pem"
    echo "napravljen CA"
fi

for svc in "${SERVICES[@]}"; do
    if [ -f "$OUT/$svc.pem" ]; then
        echo "$svc: sertifikat već postoji, preskačem"
        continue
    fi
    ext="$(mktemp)"
    printf 'subjectAltName=DNS:%s,DNS:localhost,IP:127.0.0.1\nbasicConstraints=CA:FALSE\nkeyUsage=digitalSignature\nextendedKeyUsage=serverAuth\n' \
        "$svc" > "$ext"
    openssl ecparam -name prime256v1 -genkey -noout -out "$OUT/$svc-key.pem"
    openssl req -new -key "$OUT/$svc-key.pem" \
        -subj "/O=Cloud Drive Local Dev/CN=$svc" -out "$OUT/$svc.csr"
    openssl x509 -req -in "$OUT/$svc.csr" -CA "$OUT/ca.pem" -CAkey "$OUT/ca-key.pem" \
        -CAcreateserial -days 365 -sha256 -extfile "$ext" -out "$OUT/$svc.pem"
    rm -f "$OUT/$svc.csr" "$ext"
    chmod 644 "$OUT/$svc-key.pem" "$OUT/$svc.pem"
    echo "$svc: napravljen sertifikat"
done

echo "gotovo: sertifikati su u $OUT/ (folder je van Git-a)"