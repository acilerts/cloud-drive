package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/acilerts/cloud-drive/internal/events"
)

const (
	ana    = "aaaaaaaaaaaaaaaaaaaaaaaa"
	ben    = "bbbbbbbbbbbbbbbbbbbbbbbb"
	cara   = "cccccccccccccccccccccccc"
	folder = "f0f0f0f0f0f0f0f0f0f0f0f0"
	file   = "f1f1f1f1f1f1f1f1f1f1f1f1"
)

type fakeSink struct{ items map[string]*Notification }

func newSink() *fakeSink { return &fakeSink{items: map[string]*Notification{}} }

func (f *fakeSink) CreateWithID(_ context.Context, n *Notification) error {
	f.items[n.UserID+"|"+n.ID.String()] = n
	return nil
}

func (f *fakeSink) forUser(uid string) []*Notification {
	var out []*Notification
	for _, n := range f.items {
		if n.UserID == uid {
			out = append(out, n)
		}
	}
	return out
}

type fakeAudience struct {
	ids   []string
	err   error
	asked []string
}

func (f *fakeAudience) Audience(_ context.Context, id string) (string, []string, error) {
	f.asked = append(f.asked, id)
	return ana, f.ids, f.err
}

type fakeNames struct{}

func (fakeNames) Name(context.Context, string) string { return "Ana Anić" }

func setup(aud *fakeAudience) (*Consumer, *fakeSink) {
	sink := newSink()
	return &Consumer{
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		sink:     sink,
		audience: aud,
		names:    fakeNames{},
	}, sink
}

func meta(id string) events.Meta {
	return events.Meta{EventID: id, OccurredAt: time.Now().UTC().Add(-time.Second)}
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestShareCreatedNotifiesRecipientsOnly(t *testing.T) {
	c, sink := setup(&fakeAudience{})
	ev := events.ShareCreated{
		Meta: meta("s1"), ShareID: events.NewID(), ResourceID: folder, ResourceName: "Projekti",
		ResourceKind: events.KindFolder, OwnerID: ana, GranteeType: "group",
		GranteeID: events.NewID(), RecipientIDs: []string{ben, cara, ana, "nije-id", ben},
	}
	if err := c.Handle(context.Background(), events.SubjShareCreated, encode(t, ev)); err != nil {
		t.Fatal(err)
	}
	if len(sink.forUser(ben)) != 1 || len(sink.forUser(cara)) != 1 {
		t.Fatalf("ben=%d cara=%d, očekivano po 1", len(sink.forUser(ben)), len(sink.forUser(cara)))
	}
	if len(sink.forUser(ana)) != 0 {
		t.Fatal("vlasnik ne sme da dobije notifikaciju o sopstvenom deljenju")
	}
	n := sink.forUser(ben)[0]
	if n.Kind != "share" || n.ResourceID != folder ||
		!strings.Contains(n.Message, "Projekti") || !strings.Contains(n.Message, "Ana Anić") ||
		!strings.Contains(n.Message, "folder") {
		t.Fatalf("neočekivana notifikacija: %+v", n)
	}
}

func TestNewFileInSharedFolder(t *testing.T) {
	aud := &fakeAudience{ids: []string{ben, cara}}
	c, sink := setup(aud)
	ev := events.NodeCreated{Meta: meta("n1"), NodeID: file, Kind: events.KindFile,
		OwnerID: ana, ParentID: folder, Name: "izvestaj.txt"}
	if err := c.Handle(context.Background(), events.SubjNodeCreated, encode(t, ev)); err != nil {
		t.Fatal(err)
	}
	if len(aud.asked) != 1 || aud.asked[0] != folder {
		t.Fatalf("Sharing treba pitati za roditelja, pitano: %v", aud.asked)
	}
	for _, uid := range []string{ben, cara} {
		got := sink.forUser(uid)
		if len(got) != 1 || got[0].Kind != "new_file" || got[0].ResourceID != file {
			t.Fatalf("%s: %+v", uid, got)
		}
	}
}

func TestNodeCreatedIgnoredWhenNotApplicable(t *testing.T) {
	aud := &fakeAudience{ids: []string{ben}}
	c, sink := setup(aud)

	folderEv := events.NodeCreated{Meta: meta("n2"), NodeID: folder, Kind: events.KindFolder, OwnerID: ana, ParentID: folder, Name: "x"}
	rootEv := events.NodeCreated{Meta: meta("n3"), NodeID: file, Kind: events.KindFile, OwnerID: ana, Name: "x.txt"}
	for _, ev := range []events.NodeCreated{folderEv, rootEv} {
		if err := c.Handle(context.Background(), events.SubjNodeCreated, encode(t, ev)); err != nil {
			t.Fatal(err)
		}
	}
	if len(aud.asked) != 0 || len(sink.items) != 0 {
		t.Fatalf("folder i datoteka u korenu ne smeju da generišu notifikacije (asked=%v items=%d)",
			aud.asked, len(sink.items))
	}
}

func TestVersionUploaded(t *testing.T) {
	aud := &fakeAudience{ids: []string{ben, cara}}
	c, sink := setup(aud)

	v1 := events.VersionUploaded{Meta: meta("v1"), FileID: file, OwnerID: ana, Name: "izvestaj.txt", Version: 1}
	if err := c.Handle(context.Background(), events.SubjVersionUploaded, encode(t, v1)); err != nil {
		t.Fatal(err)
	}
	if len(aud.asked) != 0 || len(sink.items) != 0 {
		t.Fatal("prva verzija ne sme da generiše notifikaciju")
	}

	v2 := events.VersionUploaded{Meta: meta("v2"), FileID: file, OwnerID: ana, Name: "izvestaj.txt", Version: 2}
	if err := c.Handle(context.Background(), events.SubjVersionUploaded, encode(t, v2)); err != nil {
		t.Fatal(err)
	}
	got := sink.forUser(ben)
	if len(got) != 1 || got[0].Kind != "new_version" || !strings.Contains(got[0].Message, "v2") {
		t.Fatalf("%+v", got)
	}
}

func TestDuplicateEventIsIdempotent(t *testing.T) {
	c, sink := setup(&fakeAudience{ids: []string{ben, cara}})
	ev := events.NodeCreated{Meta: meta("dup"), NodeID: file, Kind: events.KindFile,
		OwnerID: ana, ParentID: folder, Name: "a.txt"}
	data := encode(t, ev)
	for i := 0; i < 3; i++ {
		if err := c.Handle(context.Background(), events.SubjNodeCreated, data); err != nil {
			t.Fatal(err)
		}
	}
	if len(sink.items) != 2 {
		t.Fatalf("ista poruka obrađena 3 puta mora da da 2 notifikacije, dobijeno %d", len(sink.items))
	}
}

func TestUnknownResourceIsRetriedNotDropped(t *testing.T) {
	c, _ := setup(&fakeAudience{err: ErrResourceUnknown})
	ev := events.NodeCreated{Meta: meta("r1"), NodeID: file, Kind: events.KindFile,
		OwnerID: ana, ParentID: folder, Name: "a.txt"}
	err := c.Handle(context.Background(), events.SubjNodeCreated, encode(t, ev))
	if err == nil || errors.Is(err, events.ErrPermanent) {
		t.Fatalf("očekivana prolazna greška (ponavljanje), dobijeno %v", err)
	}
}

func TestInvalidEventsArePermanentErrors(t *testing.T) {
	c, sink := setup(&fakeAudience{ids: []string{ben}})
	bad := []struct {
		name, subject string
		data          []byte
	}{
		{"loš JSON", events.SubjNodeCreated, []byte("nije json")},
		{"loš nodeId", events.SubjNodeCreated, encode(t, events.NodeCreated{
			Meta: meta("b1"), NodeID: "xyz", Kind: events.KindFile, OwnerID: ana, ParentID: folder, Name: "a"})},
		{"bez vremena", events.SubjVersionUploaded, encode(t, events.VersionUploaded{
			Meta: events.Meta{EventID: "b2"}, FileID: file, OwnerID: ana, Version: 2})},
		{"vreme iz budućnosti", events.SubjVersionUploaded, encode(t, events.VersionUploaded{
			Meta:   events.Meta{EventID: "b3", OccurredAt: time.Now().Add(24 * time.Hour)},
			FileID: file, OwnerID: ana, Version: 2})},
		{"nepoznata tema", "events.nesto.drugo", []byte("{}")},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			err := c.Handle(context.Background(), tc.subject, tc.data)
			if !errors.Is(err, events.ErrPermanent) {
				t.Fatalf("očekivana trajna greška, dobijeno %v", err)
			}
		})
	}
	if len(sink.items) != 0 {
		t.Fatal("neispravan događaj ne sme da napravi notifikaciju")
	}
}

func TestNotificationID(t *testing.T) {
	at := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	a := notificationID("ev1", ben, at)

	if a != notificationID("ev1", ben, at) {
		t.Fatal("isti ulaz mora da daje isti ID")
	}
	if a == notificationID("ev1", cara, at) || a == notificationID("ev2", ben, at) {
		t.Fatal("različit korisnik ili događaj mora da daje različit ID")
	}
	if a.Version() != 1 {
		t.Fatalf("Cassandra timeuuid mora biti verzije 1, dobijeno %d", a.Version())
	}
	if d := a.Time().Sub(at); d < -time.Millisecond || d > time.Millisecond {
		t.Fatalf("vreme u ID-u odstupa od vremena događaja za %v", d)
	}
	if !notificationID("ev1", ben, at.Add(time.Hour)).Time().After(a.Time()) {
		t.Fatal("kasniji događaj mora imati kasnije vreme u ID-u")
	}
}

func TestClip(t *testing.T) {
	long := clip(strings.Repeat("š", 300), 120)
	if len([]rune(long)) != 120 || !strings.HasSuffix(long, "…") {
		t.Fatalf("clip: dužina=%d", len([]rune(long)))
	}
	if got := clip("a\nb\x00c", 50); got != "a b c" {
		t.Fatalf("kontrolni znakovi nisu zamenjeni: %q", got)
	}
}
