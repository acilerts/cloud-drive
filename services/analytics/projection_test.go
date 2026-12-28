package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/acilerts/cloud-drive/internal/events"
)

const (
	pU1 = "aaaaaaaaaaaaaaaaaaaaaaaa"
	pU2 = "bbbbbbbbbbbbbbbbbbbbbbbb"
	pF1 = "f1f1f1f1f1f1f1f1f1f1f1f1"
	pD1 = "d1d1d1d1d1d1d1d1d1d1d1d1"
	pG1 = "0123456789abcdef0123456789abcdef"
)

type recModel struct {
	calls  []string
	failOn string
}

func (r *recModel) rec(format string, a ...any) error {
	s := fmt.Sprintf(format, a...)
	if r.failOn != "" && strings.HasPrefix(s, r.failOn) {
		return errors.New("baza nije dostupna")
	}
	r.calls = append(r.calls, s)
	return nil
}
func (r *recModel) UpsertNode(_ context.Context, n ProjNode) error {
	return r.rec("node %s %s owner=%s parent=%s type=%s", n.ID, n.Kind, n.OwnerID, n.ParentID, n.ContentType)
}
func (r *recModel) SetVersionSize(_ context.Context, id string, v int, size int64) error {
	return r.rec("size %s v%d=%d", id, v, size)
}
func (r *recModel) RenameNode(_ context.Context, id, name string) error {
	return r.rec("rename %s %s", id, name)
}
func (r *recModel) DeleteSubtree(_ context.Context, id string) error { return r.rec("delete %s", id) }
func (r *recModel) AddDownload(_ context.Context, ev, u, f string, _ time.Time) error {
	return r.rec("download %s %s %s", ev, u, f)
}
func (r *recModel) SetUserShare(_ context.Context, u, res string, p bool) error {
	return r.rec("usershare %s %s %v", u, res, p)
}
func (r *recModel) SetGroupShare(_ context.Context, g, res string, p bool) error {
	return r.rec("groupshare %s %s %v", g, res, p)
}
func (r *recModel) UpsertGroup(_ context.Context, g string) error { return r.rec("group %s", g) }
func (r *recModel) SetMember(_ context.Context, g, u string, p bool) error {
	return r.rec("member %s %s %v", g, u, p)
}
func (r *recModel) DeleteGroup(_ context.Context, g string) error { return r.rec("groupdelete %s", g) }

func stored(t *testing.T, id, typ string, payload any) StoredEvent {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return StoredEvent{ID: bson.NewObjectID(), EventID: id, Type: typ, Payload: string(b), OccurredAt: time.Now().UTC()}
}

func newProjector(src EventSource, m ReadModel) *Projector {
	return &Projector{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), src: src, model: m}
}

func TestApplyMapsEventsToOperations(t *testing.T) {
	tests := []struct {
		name string
		ev   StoredEvent
		want []string
	}{
		{"nova datoteka", stored(t, "e1", events.SubjNodeCreated, events.NodeCreated{Meta: meta("e1"), NodeID: pF1,
			Kind: "file", OwnerID: pU1, ParentID: pD1, Name: "a.txt", SizeBytes: 12, ContentType: "text/plain; charset=utf-8"}),
			[]string{"node " + pF1 + " file owner=" + pU1 + " parent=" + pD1 + " type=text/plain", "size " + pF1 + " v1=12"}},
		{"novi folder", stored(t, "e2", events.SubjNodeCreated, events.NodeCreated{Meta: meta("e2"), NodeID: pD1,
			Kind: "folder", OwnerID: pU1, Name: "Projekti"}),
			[]string{"node " + pD1 + " folder owner=" + pU1 + " parent= type=unknown"}},
		{"nova verzija", stored(t, "e3", events.SubjVersionUploaded, events.VersionUploaded{Meta: meta("e3"),
			FileID: pF1, OwnerID: pU1, Version: 3, SizeBytes: 40}), []string{"size " + pF1 + " v3=40"}},
		{"preimenovanje", stored(t, "e4", events.SubjNodeRenamed, events.NodeRenamed{Meta: meta("e4"),
			NodeID: pF1, OwnerID: pU1, Name: "b.txt"}), []string{"rename " + pF1 + " b.txt"}},
		{"brisanje", stored(t, "e5", events.SubjNodeDeleted, events.NodeDeleted{Meta: meta("e5"),
			NodeID: pD1, Kind: "folder", OwnerID: pU1}), []string{"delete " + pD1}},
		{"preuzimanje", stored(t, "e6", events.SubjFileDownloaded, events.FileDownloaded{Meta: meta("e6"),
			FileID: pF1, UserID: pU2, OwnerID: pU1}), []string{"download e6 " + pU2 + " " + pF1}},
		{"deljenje korisniku", stored(t, "e7", events.SubjShareCreated, events.ShareCreated{Meta: meta("e7"),
			ResourceID: pD1, OwnerID: pU1, GranteeType: "user", GranteeID: pU2}), []string{"usershare " + pU2 + " " + pD1 + " true"}},
		{"deljenje grupi", stored(t, "e8", events.SubjShareCreated, events.ShareCreated{Meta: meta("e8"),
			ResourceID: pD1, OwnerID: pU1, GranteeType: "group", GranteeID: pG1}), []string{"groupshare " + pG1 + " " + pD1 + " true"}},
		{"opoziv", stored(t, "e9", events.SubjShareRevoked, events.ShareRevoked{Meta: meta("e9"),
			ResourceID: pD1, OwnerID: pU1, GranteeType: "user", GranteeID: pU2}), []string{"usershare " + pU2 + " " + pD1 + " false"}},
		{"nova grupa", stored(t, "e10", events.SubjGroupCreated, events.GroupCreated{Meta: meta("e10"),
			GroupID: pG1, OwnerID: pU1, Name: "Tim"}), []string{"group " + pG1}},
		{"dodat član", stored(t, "e11", events.SubjMemberAdded, events.MemberChanged{Meta: meta("e11"),
			GroupID: pG1, OwnerID: pU1, MemberID: pU2}), []string{"member " + pG1 + " " + pU2 + " true"}},
		{"uklonjen član", stored(t, "e12", events.SubjMemberRemoved, events.MemberChanged{Meta: meta("e12"),
			GroupID: pG1, OwnerID: pU1, MemberID: pU2}), []string{"member " + pG1 + " " + pU2 + " false"}},
		{"obrisana grupa", stored(t, "e13", events.SubjGroupDeleted, events.GroupDeleted{Meta: meta("e13"),
			GroupID: pG1, OwnerID: pU1}), []string{"groupdelete " + pG1}},
		{"događaj bez uticaja na analitiku", StoredEvent{ID: bson.NewObjectID(), EventID: "e14", Type: "events.nesto.drugo", Payload: "{}"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := &recModel{}
			if err := newProjector(nil, m).apply(context.Background(), tc.ev); err != nil {
				t.Fatal(err)
			}
			if strings.Join(m.calls, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("pozivi=%v, očekivano %v", m.calls, tc.want)
			}
		})
	}
}

func TestApplyRejectsBrokenPayload(t *testing.T) {
	bad := StoredEvent{ID: bson.NewObjectID(), EventID: "x", Type: events.SubjNodeCreated, Payload: "nije json"}
	if err := newProjector(nil, &recModel{}).apply(context.Background(), bad); !errors.Is(err, events.ErrPermanent) {
		t.Fatalf("očekivana trajna greška, dobijeno %v", err)
	}
	unknown := stored(t, "y", events.SubjShareCreated, events.ShareCreated{Meta: meta("y"), ResourceID: pD1, GranteeType: "tim", GranteeID: pU2})
	if err := newProjector(nil, &recModel{}).apply(context.Background(), unknown); !errors.Is(err, events.ErrPermanent) {
		t.Fatalf("nepoznat tip primaoca mora biti trajna greška, dobijeno %v", err)
	}
}

type memSource struct {
	evs        []StoredEvent
	checkpoint bson.ObjectID
	resets     int
}

func (m *memSource) EventsAfter(_ context.Context, after bson.ObjectID, limit int) ([]StoredEvent, error) {
	var out []StoredEvent
	for _, e := range m.evs {
		if e.ID.Hex() > after.Hex() && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}
func (m *memSource) Checkpoint(context.Context) (bson.ObjectID, error) { return m.checkpoint, nil }
func (m *memSource) SaveCheckpoint(_ context.Context, id bson.ObjectID) error {
	m.checkpoint = id
	return nil
}
func (m *memSource) ResetProjections(context.Context) error {
	m.checkpoint = bson.ObjectID{}
	m.resets++
	return nil
}

func sampleEvents(t *testing.T) []StoredEvent {
	return []StoredEvent{
		stored(t, "a1", events.SubjNodeCreated, events.NodeCreated{Meta: meta("a1"), NodeID: pF1, Kind: "file", OwnerID: pU1, Name: "a.txt", SizeBytes: 5, ContentType: "text/plain"}),
		stored(t, "a2", events.SubjVersionUploaded, events.VersionUploaded{Meta: meta("a2"), FileID: pF1, OwnerID: pU1, Version: 2, SizeBytes: 7}),
		stored(t, "a3", events.SubjFileDownloaded, events.FileDownloaded{Meta: meta("a3"), FileID: pF1, UserID: pU1, OwnerID: pU1}),
	}
}

func TestCatchUpAdvancesCheckpointAndIsIncremental(t *testing.T) {
	src := &memSource{evs: sampleEvents(t)}
	m := &recModel{}
	p := newProjector(src, m)

	n, err := p.CatchUp(context.Background())
	if err != nil || n != 3 || src.checkpoint != src.evs[2].ID {
		t.Fatalf("n=%d err=%v checkpoint=%s", n, err, src.checkpoint.Hex())
	}
	if n, err := p.CatchUp(context.Background()); err != nil || n != 0 {
		t.Fatalf("bez novih događaja nema obrade: n=%d err=%v", n, err)
	}
	src.evs = append(src.evs, stored(t, "a4", events.SubjNodeRenamed, events.NodeRenamed{Meta: meta("a4"), NodeID: pF1, OwnerID: pU1, Name: "b.txt"}))
	if n, err := p.CatchUp(context.Background()); err != nil || n != 1 {
		t.Fatalf("obrađuje se samo novi događaj: n=%d err=%v", n, err)
	}
}

func TestCatchUpRetriesAfterTransientFailure(t *testing.T) {
	src := &memSource{evs: sampleEvents(t)}
	m := &recModel{failOn: "download"}
	p := newProjector(src, m)

	if _, err := p.CatchUp(context.Background()); err == nil {
		t.Fatal("pad baze mora da vrati grešku")
	}
	if !src.checkpoint.IsZero() {
		t.Fatalf("kontrolna tačka se ne pomera dok paket nije obrađen: %s", src.checkpoint.Hex())
	}
	m.failOn = ""
	m.calls = nil
	if n, err := p.CatchUp(context.Background()); err != nil || n != 3 {
		t.Fatalf("posle oporavka se ceo paket obrađuje iznova: n=%d err=%v", n, err)
	}
}

func TestCatchUpSkipsInvalidEvent(t *testing.T) {
	bad := StoredEvent{ID: bson.NewObjectID(), EventID: "bad", Type: events.SubjNodeCreated, Payload: "nije json"}
	src := &memSource{evs: append([]StoredEvent{bad}, sampleEvents(t)...)}
	m := &recModel{}
	if n, err := newProjector(src, m).CatchUp(context.Background()); err != nil || n != 4 {
		t.Fatalf("neispravan događaj ne sme da blokira projekciju: n=%d err=%v", n, err)
	}
}

func TestRebuildReplaysAllEventsWithSameResult(t *testing.T) {
	src := &memSource{evs: sampleEvents(t)}
	m := &recModel{}
	p := newProjector(src, m)
	if _, err := p.CatchUp(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := strings.Join(m.calls, "|")

	m.calls = nil
	n, err := p.Rebuild(context.Background())
	if err != nil || n != 3 || src.resets != 1 {
		t.Fatalf("n=%d resets=%d err=%v", n, src.resets, err)
	}
	if strings.Join(m.calls, "|") != first {
		t.Fatalf("posle rebuild-a se primenjuju iste operacije:\n%v\nvs\n%s", m.calls, first)
	}
}

func TestBaseType(t *testing.T) {
	tests := map[string]string{
		"text/plain; charset=utf-8": "text/plain", "IMAGE/PNG": "image/png", "": "unknown",
		"  application/pdf ": "application/pdf", "nesto;;": "nesto",
	}
	for in, want := range tests {
		if got := baseType(in); got != want {
			t.Errorf("baseType(%q)=%q, očekivano %q", in, got, want)
		}
	}
}
