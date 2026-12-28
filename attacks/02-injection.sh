#!/usr/bin/env bash
. "$(dirname "$0")/lib.sh"

step "NoSQL (Mongo): operatori umesto vrednosti"
dev "operator \$ne u polju email" 400 anon POST /login '{"email":{"$ne":""},"password":"x"}'
dev "operator \$gt u polju password" 400 anon POST /login '{"email":"ana@example.com","password":{"$gt":""}}'
dev "operator u zahtevu za reset lozinke" 400 anon POST /password/forgot '{"email":{"$regex":".*"}}'
dev "objekat umesto tokena (magični link)" 400 anon POST /magic/login '{"token":{"$ne":""}}'
dev "objekat umesto imena (registracija)" 400 anon POST /register '{"firstName":{"$ne":""},"lastName":"A","email":"a@example.com","password":"Abcdef1!xy","passwordRepeat":"Abcdef1!xy"}'
dev "nepoznato polje u telu (isAdmin)" 400 anon POST /login '{"email":"a@example.com","password":"x","isAdmin":true}'
dev "nedozvoljena vrednost parametra status" 400 admin GET "/admin/quota-requests?status=pending%27%20OR%20%271%27=%271"

step "Cypher (Neo4j)"
dev "naziv grupe sa Cypher kodom" 400 ana POST /groups '{"name":"x\"}) DETACH DELETE n //"}'
body=$(printf '{"resourceId":"%s","granteeType":"user","email":"x@example.com"}' "abc') OR 1=1 //")
dev "resourceId sa Cypher kodom" 400 ana POST /shares "$body"
dev "granteeType izvan dozvoljenih vrednosti" 400 ana POST /shares '{"resourceId":"aaaaaaaaaaaaaaaaaaaaaaaa","granteeType":"user\") MATCH (n) DETACH DELETE n //","email":"x@example.com"}'

step "CQL (Cassandra)"
payload=$(printf '{"userId":"%s","type":"info","title":"t","message":"m"}' "x'; DROP TABLE notifications_by_user; --")
dev "CQL u polju userId (interni endpoint)" 400 internal POST /internal/notifications "$payload"
dev "neispravan limit" 400 ana GET '/notifications?limit=1;DROP'

step "ID-jevi i putanje"
dev "ID datoteke sa SQL/NoSQL kodom" 400 ana GET "/files/%27%20OR%201=1/download"
dev "ID resursa nije ObjectID" 400 ana GET "/resources/abc%27%29/shares"

step "Pretraga: operatori upitnog jezika se tretiraju kao običan tekst"
dev "regex .* u pretrazi" 200 ana GET '/search?q=.%2A'
dev "operatori Elasticsearch upita" 200 ana GET '/search?q=name%3A%2A%20OR%20ownerId%3A%2A'
dev "predugačak upit" 400 ana GET "/search?q=$(head -c 300 /dev/zero | tr '\0' 'a')"
warn "RUČNO: pretraga '.*' i 'name:*' ne sme da vrati sve datoteke, samo one čiji naziv zaista sadrži taj tekst."

finish