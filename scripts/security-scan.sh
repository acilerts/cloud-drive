#!/usr/bin/env bash
set -uo pipefail
cd "$(dirname "$0")/.."
mkdir -p reports
chmod a+rwx reports

echo "== govulncheck: poznate ranjivosti u zavisnostima i standardnoj biblioteci"
go run golang.org/x/vuln/cmd/govulncheck@latest ./... 2>&1 | tee reports/govulncheck.txt

echo "== gosec: statička analiza Go koda"
go run github.com/securego/gosec/v2/cmd/gosec@latest -fmt=text -out=reports/gosec.txt ./... 2>&1 | tail -n 5
tail -n 25 reports/gosec.txt

echo "== trivy: slike kontejnera (HIGH i CRITICAL)"
for svc in users files sharing notifications analytics gateway; do
  echo "-- $svc"
  docker run --rm -v /var/run/docker.sock:/var/run/docker.sock aquasec/trivy:latest \
    image --severity HIGH,CRITICAL --no-progress "cloud-drive-$svc" 2>&1 | tee "reports/trivy-$svc.txt" | tail -n 15
done

echo "== OWASP ZAP baseline: pasivno skeniranje gateway-a"
docker run --rm --network host -v "$PWD/reports:/zap/wrk:rw" ghcr.io/zaproxy/zaproxy:stable \
  zap-baseline.py -t "${ZAP_TARGET:-https://localhost:8080}" -r zap-baseline.html -I

echo; echo "Gotovo. Izlazi su u reports/. Ključne nalaze prepiši u docs/security/vulnerability-report.md."