# Notifications servis: ugovor

Servis: `http://localhost:8084` (u Compose mreži `http://notifications:8084`).
Baza: Cassandra (wide-column). Kroz gateway: `GET /notifications`.

## `GET /notifications?limit=50` (RK, A)

- Zaglavlje `Authorization: Bearer <JWT>`. Korisnik se uzima iz tokena, nikad iz parametra.
- `limit`: 1 do 100, podrazumevano 50. Najnovije prve.
- **200:**

```json
{
  "notifications": [
    {"id": "uuid", "type": "share", "title": "Deljenje", "message": "...",
     "resourceId": "opciono", "createdAt": "2026-11-27T10:00:00Z"}
  ]
}
```

- **400:** neispravan `limit`
- **401:** nema tokena ili je nevažeći/istekao

## `POST /internal/notifications` (samo servisi)

- Zaglavlje `X-Internal-Token`. Gateway ovaj put NIKAD ne prosleđuje (`/internal/*` vraća 404).
- **Zahtev:**

```json
{"userId": "<24 hex>", "type": "share|new_file|new_version|info",
 "title": "1-100 karaktera", "message": "1-500 karaktera", "resourceId": "najviše 64, opciono"}
```

- **201:** kreirana notifikacija
- **400:** `{"error":"validation failed","fields":{...}}`
- **401:** pogrešan interni token

## Napomena za klijent

Naslov i poruka mogu da sadrže tekst koji je uneo korisnik (kasnije i nazive datoteka).
Server ih čuva kakvi jesu, a klijent mora da ih prikazuje kao običan tekst (`textContent`),
nikada preko `innerHTML`.

## Model (Cassandra)

Keyspace `cloud_drive_notifications`, tabela `notifications_by_user`:

| Kolona | Tip | Uloga |
|--------|-----|-------|
| `user_id` | text | **ključ particije**: sve notifikacije jednog korisnika su u istoj particiji |
| `id` | timeuuid | **klaster ključ**: jedinstven ID i vreme; sortirano opadajuće (najnovije prve) |
| `kind` | text | tip (`share`, `new_file`, `new_version`, `info`) |
| `title`, `message` | text | prikaz |
| `resource_id` | text | veza ka datoteci ili folderu |

Tabela je napravljena po upitu "sve notifikacije korisnika X, najnovije prve".
Nema JOIN-ova ni proizvoljnih filtera, što je osobina wide-column baza.