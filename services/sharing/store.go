package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	neo4j "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	driver neo4j.DriverWithContext
	db     string
}

func OpenStore(ctx context.Context, logger *slog.Logger, uri, user, password, db string) (*Store, error) {
	driver, err := neo4j.NewDriverWithContext(uri, neo4j.BasicAuth(user, password, ""))
	if err != nil {
		return nil, fmt.Errorf("create neo4j driver: %w", err)
	}
	for attempt := 1; ; attempt++ {
		vctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err = driver.VerifyConnectivity(vctx)
		cancel()
		if err == nil {
			break
		}
		if attempt >= 30 {
			_ = driver.Close(context.Background())
			return nil, fmt.Errorf("connect to neo4j: %w", err)
		}
		logger.Warn("neo4j not ready, retrying", "attempt", attempt)
		select {
		case <-ctx.Done():
			_ = driver.Close(context.Background())
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	s := &Store{driver: driver, db: db}
	if err := s.ensureSchema(ctx); err != nil {
		_ = driver.Close(context.Background())
		return nil, fmt.Errorf("ensure schema: %w", err)
	}
	return s, nil
}

func (s *Store) Close(ctx context.Context) { _ = s.driver.Close(ctx) }

func (s *Store) Ping(ctx context.Context) error { return s.driver.VerifyConnectivity(ctx) }

func (s *Store) ensureSchema(ctx context.Context) error {
	for _, q := range []string{
		`CREATE CONSTRAINT user_id IF NOT EXISTS FOR (u:User) REQUIRE u.id IS UNIQUE`,
		`CREATE CONSTRAINT group_id IF NOT EXISTS FOR (g:Group) REQUIRE g.id IS UNIQUE`,
		`CREATE CONSTRAINT resource_id IF NOT EXISTS FOR (r:Resource) REQUIRE r.id IS UNIQUE`,
	} {
		if _, err := s.write(ctx, q, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) write(ctx context.Context, q string, p map[string]any) (*neo4j.EagerResult, error) {
	return neo4j.ExecuteQuery(ctx, s.driver, q, p, neo4j.EagerResultTransformer,
		neo4j.ExecuteQueryWithDatabase(s.db))
}

func (s *Store) read(ctx context.Context, q string, p map[string]any) (*neo4j.EagerResult, error) {
	return neo4j.ExecuteQuery(ctx, s.driver, q, p, neo4j.EagerResultTransformer,
		neo4j.ExecuteQueryWithDatabase(s.db), neo4j.ExecuteQueryWithReadersRouting())
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func field(rec *neo4j.Record, key string) any { v, _ := rec.Get(key); return v }

func asString(v any) string { s, _ := v.(string); return s }

func toStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (s *Store) UpsertNode(ctx context.Context, id, kind, ownerID, parentID, name string) error {
	if _, err := s.write(ctx, `
MERGE (r:Resource {id: $id})
SET r.kind = $kind, r.ownerId = $owner, r.name = $name, r.placeholder = false
WITH r
OPTIONAL MATCH (r)-[old:CHILD_OF]->()
DELETE old`,
		map[string]any{"id": id, "kind": kind, "owner": ownerID, "name": name}); err != nil {
		return err
	}
	if parentID == "" {
		return nil
	}
	_, err := s.write(ctx, `
MATCH (r:Resource {id: $id})
MERGE (p:Resource {id: $parent})
  ON CREATE SET p.placeholder = true
MERGE (r)-[:CHILD_OF]->(p)`,
		map[string]any{"id": id, "parent": parentID})
	return err
}

func (s *Store) RenameNode(ctx context.Context, id, name string) error {
	_, err := s.write(ctx, `
MERGE (r:Resource {id: $id})
  ON CREATE SET r.placeholder = true
SET r.name = $name`,
		map[string]any{"id": id, "name": name})
	return err
}

func (s *Store) DeleteSubtree(ctx context.Context, id string) error {
	_, err := s.write(ctx, `
MATCH (r:Resource {id: $id})
OPTIONAL MATCH (d:Resource)-[:CHILD_OF*1..]->(r)
DETACH DELETE d, r`,
		map[string]any{"id": id})
	return err
}

type Member struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

type Group struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Members []Member `json:"members"`
}

func (s *Store) CreateGroup(ctx context.Context, owner, id, name string, max int) (bool, error) {
	res, err := s.write(ctx, `
MATCH (g:Group {ownerId: $owner})
WITH count(g) AS n
WHERE n < $maxGroups
CREATE (g2:Group {id: $id, ownerId: $owner, name: $name, createdAt: $now})
RETURN g2.id AS id`,
		map[string]any{"owner": owner, "id": id, "name": name, "now": now(), "maxGroups": max})
	if err != nil {
		return false, err
	}
	return len(res.Records) > 0, nil
}

func (s *Store) ListGroups(ctx context.Context, owner string) ([]Group, error) {
	res, err := s.read(ctx, `
MATCH (g:Group {ownerId: $owner})
OPTIONAL MATCH (m:User)-[:MEMBER_OF]->(g)
RETURN g.id AS id, g.name AS name, collect(m {.id, .email, .name}) AS members
ORDER BY name`,
		map[string]any{"owner": owner})
	if err != nil {
		return nil, err
	}
	out := make([]Group, 0, len(res.Records))
	for _, rec := range res.Records {
		g := Group{ID: asString(field(rec, "id")), Name: asString(field(rec, "name")), Members: []Member{}}
		raw, _ := field(rec, "members").([]any)
		for _, x := range raw {
			m, _ := x.(map[string]any)
			g.Members = append(g.Members, Member{
				ID: asString(m["id"]), Email: asString(m["email"]), Name: asString(m["name"]),
			})
		}
		out = append(out, g)
	}
	return out, nil
}

func (s *Store) DeleteGroup(ctx context.Context, owner, id string) error {
	res, err := s.write(ctx, `
MATCH (g:Group {id: $id, ownerId: $owner})
DETACH DELETE g`,
		map[string]any{"id": id, "owner": owner})
	if err != nil {
		return err
	}
	if res.Summary.Counters().NodesDeleted() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) AddMember(ctx context.Context, owner, groupID string, u UserInfo) (bool, error) {
	ts := now()
	res, err := s.write(ctx, `
MATCH (g:Group {id: $gid, ownerId: $owner})
MERGE (u:User {id: $uid})
SET u.email = $email, u.name = $name
MERGE (u)-[m:MEMBER_OF]->(g)
  ON CREATE SET m.at = $now
RETURN m.at = $now AS added`,
		map[string]any{"gid": groupID, "owner": owner, "uid": u.ID,
			"email": u.Email, "name": u.DisplayName(), "now": ts})
	if err != nil {
		return false, err
	}
	if len(res.Records) == 0 {
		return false, ErrNotFound
	}
	added, _ := field(res.Records[0], "added").(bool)
	return added, nil
}

func (s *Store) RemoveMember(ctx context.Context, owner, groupID, userID string) error {
	res, err := s.write(ctx, `
MATCH (:User {id: $uid})-[m:MEMBER_OF]->(g:Group {id: $gid, ownerId: $owner})
DELETE m`,
		map[string]any{"uid": userID, "gid": groupID, "owner": owner})
	if err != nil {
		return err
	}
	if res.Summary.Counters().RelationshipsDeleted() == 0 {
		return ErrNotFound
	}
	return nil
}

type ShareResult struct {
	ShareID      string
	ResourceName string
	ResourceKind string
	Created      bool
	MemberIDs    []string
}

func (s *Store) CreateUserShare(ctx context.Context, owner, resourceID string, u UserInfo, shareID string) (*ShareResult, error) {
	res, err := s.write(ctx, `
MATCH (r:Resource {id: $rid, ownerId: $owner})
MERGE (u:User {id: $uid})
SET u.email = $email, u.name = $name
MERGE (u)-[a:HAS_ACCESS]->(r)
  ON CREATE SET a.id = $shareId, a.at = $now
RETURN r.name AS name, r.kind AS kind, a.id AS shareId`,
		map[string]any{"rid": resourceID, "owner": owner, "uid": u.ID, "email": u.Email,
			"name": u.DisplayName(), "shareId": shareID, "now": now()})
	if err != nil {
		return nil, err
	}
	if len(res.Records) == 0 {
		return nil, ErrNotFound
	}
	rec := res.Records[0]
	id := asString(field(rec, "shareId"))
	return &ShareResult{
		ShareID: id, ResourceName: asString(field(rec, "name")),
		ResourceKind: asString(field(rec, "kind")), Created: id == shareID,
	}, nil
}

func (s *Store) CreateGroupShare(ctx context.Context, owner, resourceID, groupID, shareID string) (*ShareResult, error) {
	res, err := s.write(ctx, `
MATCH (r:Resource {id: $rid, ownerId: $owner})
MATCH (g:Group {id: $gid, ownerId: $owner})
MERGE (g)-[a:HAS_ACCESS]->(r)
  ON CREATE SET a.id = $shareId, a.at = $now
WITH r, g, a
OPTIONAL MATCH (m:User)-[:MEMBER_OF]->(g)
RETURN r.name AS name, r.kind AS kind, a.id AS shareId, collect(m.id) AS members`,
		map[string]any{"rid": resourceID, "gid": groupID, "owner": owner,
			"shareId": shareID, "now": now()})
	if err != nil {
		return nil, err
	}
	if len(res.Records) == 0 {
		return nil, ErrNotFound
	}
	rec := res.Records[0]
	id := asString(field(rec, "shareId"))
	return &ShareResult{
		ShareID: id, ResourceName: asString(field(rec, "name")),
		ResourceKind: asString(field(rec, "kind")), Created: id == shareID,
		MemberIDs: toStrings(field(rec, "members")),
	}, nil
}

type RevokedShare struct {
	ResourceID  string
	GranteeType string
	GranteeID   string
}

func (s *Store) RevokeShare(ctx context.Context, owner, shareID string) (*RevokedShare, error) {
	res, err := s.write(ctx, `
MATCH (g)-[a:HAS_ACCESS {id: $sid}]->(r:Resource {ownerId: $owner})
WITH g, a, r, CASE WHEN g:User THEN 'user' ELSE 'group' END AS gt, g.id AS gid
DELETE a
RETURN r.id AS resourceId, gt, gid`,
		map[string]any{"sid": shareID, "owner": owner})
	if err != nil {
		return nil, err
	}
	if len(res.Records) == 0 {
		return nil, ErrNotFound
	}
	rec := res.Records[0]
	return &RevokedShare{
		ResourceID:  asString(field(rec, "resourceId")),
		GranteeType: asString(field(rec, "gt")),
		GranteeID:   asString(field(rec, "gid")),
	}, nil
}

type ShareRow struct {
	ShareID      string `json:"shareId"`
	ResourceID   string `json:"resourceId"`
	ResourceName string `json:"resourceName"`
	ResourceKind string `json:"resourceKind"`
	GranteeType  string `json:"granteeType"`
	GranteeID    string `json:"granteeId"`
	GranteeLabel string `json:"granteeLabel"`
	At           string `json:"at"`
}

func (s *Store) SharesByOwner(ctx context.Context, owner, resourceID string) ([]ShareRow, error) {
	res, err := s.read(ctx, `
MATCH (g)-[a:HAS_ACCESS]->(r:Resource {ownerId: $owner})
WHERE (g:User OR g:Group) AND ($rid = '' OR r.id = $rid)
RETURN a.id AS shareId, r.id AS resourceId, r.name AS resourceName, r.kind AS kind,
       CASE WHEN g:User THEN 'user' ELSE 'group' END AS granteeType,
       g.id AS granteeId, coalesce(g.email, g.name) AS granteeLabel, a.at AS at
ORDER BY a.at DESC
LIMIT 500`,
		map[string]any{"owner": owner, "rid": resourceID})
	if err != nil {
		return nil, err
	}
	out := make([]ShareRow, 0, len(res.Records))
	for _, rec := range res.Records {
		out = append(out, ShareRow{
			ShareID: asString(field(rec, "shareId")), ResourceID: asString(field(rec, "resourceId")),
			ResourceName: asString(field(rec, "resourceName")), ResourceKind: asString(field(rec, "kind")),
			GranteeType: asString(field(rec, "granteeType")), GranteeID: asString(field(rec, "granteeId")),
			GranteeLabel: asString(field(rec, "granteeLabel")), At: asString(field(rec, "at")),
		})
	}
	return out, nil
}

type SharedItem struct {
	ShareID    string `json:"shareId"`
	ResourceID string `json:"resourceId"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	OwnerID    string `json:"ownerId"`
	OwnerName  string `json:"ownerName"`
	Via        string `json:"via"`
	GroupName  string `json:"groupName,omitempty"`
	At         string `json:"at"`
}

func (s *Store) SharedWithUser(ctx context.Context, uid string) ([]SharedItem, error) {
	queries := []struct{ via, q string }{
		{"direct", `
MATCH (:User {id: $uid})-[a:HAS_ACCESS]->(r:Resource)
WHERE r.ownerId IS NOT NULL
OPTIONAL MATCH (o:User {id: r.ownerId})
RETURN a.id AS shareId, r.id AS rid, r.name AS name, r.kind AS kind,
       r.ownerId AS ownerId, coalesce(o.name, '') AS ownerName,
       '' AS groupName, a.at AS at`},
		{"group", `
MATCH (:User {id: $uid})-[:MEMBER_OF]->(g:Group)-[a:HAS_ACCESS]->(r:Resource)
WHERE r.ownerId IS NOT NULL
OPTIONAL MATCH (o:User {id: r.ownerId})
RETURN a.id AS shareId, r.id AS rid, r.name AS name, r.kind AS kind,
       r.ownerId AS ownerId, coalesce(o.name, '') AS ownerName,
       g.name AS groupName, a.at AS at`},
	}
	seen := map[string]bool{}
	out := []SharedItem{}
	for _, item := range queries {
		res, err := s.read(ctx, item.q, map[string]any{"uid": uid})
		if err != nil {
			return nil, err
		}
		for _, rec := range res.Records {
			rid := asString(field(rec, "rid"))
			if seen[rid] {
				continue
			}
			seen[rid] = true
			out = append(out, SharedItem{
				ShareID: asString(field(rec, "shareId")), ResourceID: rid,
				Name: asString(field(rec, "name")), Kind: asString(field(rec, "kind")),
				OwnerID: asString(field(rec, "ownerId")), OwnerName: asString(field(rec, "ownerName")),
				Via: item.via, GroupName: asString(field(rec, "groupName")), At: asString(field(rec, "at")),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out, nil
}

func (s *Store) HasAccess(ctx context.Context, uid, resourceID string) (allowed, found bool, ownerID string, err error) {
	res, err := s.read(ctx, `
MATCH (r:Resource {id: $rid})-[:CHILD_OF*0..64]->(anc:Resource)
OPTIONAL MATCH (:User {id: $uid})-[d:HAS_ACCESS]->(anc)
OPTIONAL MATCH (:User {id: $uid})-[:MEMBER_OF]->(:Group)-[g:HAS_ACCESS]->(anc)
WITH r, count(d) + count(g) AS grants
RETURN coalesce(r.ownerId, '') AS ownerId,
       coalesce(r.ownerId = $uid, false) OR grants > 0 AS allowed`,
		map[string]any{"rid": resourceID, "uid": uid})
	if err != nil {
		return false, false, "", err
	}
	if len(res.Records) == 0 {
		return false, false, "", nil
	}
	a, _ := field(res.Records[0], "allowed").(bool)
	return a, true, asString(field(res.Records[0], "ownerId")), nil
}

func (s *Store) Audience(ctx context.Context, resourceID string) (ownerID string, userIDs []string, err error) {
	res, err := s.read(ctx, `
MATCH (r:Resource {id: $rid})-[:CHILD_OF*0..64]->(anc:Resource)
OPTIONAL MATCH (u:User)-[:HAS_ACCESS]->(anc)
RETURN r.ownerId AS ownerId, collect(DISTINCT u.id) AS ids`,
		map[string]any{"rid": resourceID})
	if err != nil {
		return "", nil, err
	}
	if len(res.Records) == 0 {
		return "", nil, ErrNotFound
	}
	ownerID = asString(field(res.Records[0], "ownerId"))
	set := map[string]bool{}
	for _, id := range toStrings(field(res.Records[0], "ids")) {
		set[id] = true
	}

	res, err = s.read(ctx, `
MATCH (r:Resource {id: $rid})-[:CHILD_OF*0..64]->(anc:Resource)
MATCH (u:User)-[:MEMBER_OF]->(:Group)-[:HAS_ACCESS]->(anc)
RETURN collect(DISTINCT u.id) AS ids`,
		map[string]any{"rid": resourceID})
	if err != nil {
		return "", nil, err
	}
	if len(res.Records) > 0 {
		for _, id := range toStrings(field(res.Records[0], "ids")) {
			set[id] = true
		}
	}
	delete(set, ownerID)
	userIDs = make([]string, 0, len(set))
	for id := range set {
		userIDs = append(userIDs, id)
	}
	sort.Strings(userIDs)
	return ownerID, userIDs, nil
}

func (s *Store) UpsertOwner(ctx context.Context, u UserInfo) error {
	_, err := s.write(ctx, `
MERGE (u:User {id: $id})
SET u.email = $email, u.name = $name`,
		map[string]any{"id": u.ID, "email": u.Email, "name": u.DisplayName()})
	return err
}
