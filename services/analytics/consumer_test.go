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
	ana   = "aaaaaaaaaaaaaaaaaaaaaaaa"
	ben   = "bbbbbbbbbbbbbbbbbbbbbbbb"
	fileX = "f1f1f1f1f1f1f1f1f1f1f1f1"
	grp   = "0123456789abcdef0123456789abcdef"
)

type fakeSink struct {
	got []*StoredEvent
	err error
}

func (f *fakeSink) Append(_ context.Context, e *StoredEvent) error {
	if f.err != nil {
		return f.err
	}
	f.got = append(f.got, e)
	return nil
}

func newConsumer() (*Consumer, *fakeSink) {
	sink := &fakeSink{}
	return &Consumer{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), sink: sink}, sink
}

func meta(id string) events.Meta {
	return events.Meta{EventID: id, OccurredAt: time.Now().UTC().Add(-time.Second)}
}

func enc(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNormalizeMapsEveryEventType(t *testing.T) {
	tests := []struct {
		name, subject string
		ev            any
		actor, subj   string
		kind, evName  string
		detail        string
	}{
		{"nova datoteka", events.SubjNodeCreated,
			events.NodeCreated{Meta: meta("e1"), NodeID: fileX, Kind: "file", OwnerID: ana, Name: "a.txt"},
			ana, fileX, "file", "a.txt", ""},
		{"nova verzija", events.SubjVersionUploaded,
			events.VersionUploaded{Meta: meta("e2"), FileID: fileX, OwnerID: ana, Name: "a.txt", Version: 3},
			ana, fileX, "file", "a.txt", "v3"},
		{"preuzimanje: akter je onaj ko preuzima", events.SubjFileDownloaded,
			events.FileDownloaded{Meta: meta("e3"), FileID: fileX, UserID: ben, OwnerID: ana},
			ben, fileX, "file", "", ""},
		{"deljenje grupi", events.SubjShareCreated,
			events.ShareCreated{Meta: meta("e4"), ShareID: grp, ResourceID: fileX, ResourceName: "a.txt",
				ResourceKind: "file", OwnerID: ana, GranteeType: "group", GranteeID: grp},
			ana, fileX, "file", "a.txt", "group"},
		{"opoziv", events.SubjShareRevoked,
			events.ShareRevoked{Meta: meta("e5"), ShareID: grp, ResourceID: fileX, OwnerID: ana, GranteeType: "user"},
			ana, fileX, "", "", "user"},
		{"nova grupa", events.SubjGroupCreated,
			events.GroupCreated{Meta: meta("e6"), GroupID: grp, OwnerID: ana, Name: "Tim"},
			ana, grp, "group", "Tim", ""},
		{"dodat član", events.SubjMemberAdded,
			events.MemberChanged{Meta: meta("e7"), GroupID: grp, OwnerID: ana, MemberID: ben},
			ana, grp, "group", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, sink := newConsumer()
			data := enc(t, tc.ev)
			if err := c.Handle(context.Background(), tc.subject, data); err != nil {
				t.Fatal(err)
			}
			if len(sink.got) != 1 {
				t.Fatalf("očekivan 1 zapis, dobijeno %d", len(sink.got))
			}
			e := sink.got[0]
			if e.ActorID != tc.actor || e.SubjectID != tc.subj || e.SubjectKind != tc.kind ||
				e.SubjectName != tc.evName || e.Detail != tc.detail || e.Type != tc.subject {
				t.Fatalf("neočekivan zapis: %+v", e)
			}
			if e.Payload != string(data) {
				t.Fatal("sirovi događaj mora biti sačuvan u payload-u neizmenjen")
			}
		})
	}
}

func TestInvalidEventsArePermanentErrors(t *testing.T) {
	good := events.NodeCreated{Meta: meta("x"), NodeID: fileX, Kind: "file", OwnerID: ana, Name: "a"}
	mut := func(f func(*events.NodeCreated)) []byte { e := good; f(&e); return enc(t, e) }

	bad := []struct {
		name, subject string
		data          []byte
	}{
		{"loš JSON", events.SubjNodeCreated, []byte("nije json")},
		{"bez eventId", events.SubjNodeCreated, mut(func(e *events.NodeCreated) { e.EventID = "" })},
		{"vreme iz budućnosti", events.SubjNodeCreated, mut(func(e *events.NodeCreated) { e.OccurredAt = time.Now().Add(time.Hour) })},
		{"loš ID vlasnika", events.SubjNodeCreated, mut(func(e *events.NodeCreated) { e.OwnerID = "xyz" })},
		{"loš tip resursa", events.SubjNodeCreated, mut(func(e *events.NodeCreated) { e.Kind = "nešto" })},
		{"grupa sa ObjectID-om", events.SubjGroupCreated, enc(t, events.GroupCreated{Meta: meta("g"), GroupID: ana, OwnerID: ana, Name: "x"})},
		{"verzija 0", events.SubjVersionUploaded, enc(t, events.VersionUploaded{Meta: meta("v"), FileID: fileX, OwnerID: ana, Version: 0})},
		{"nepoznata tema", "events.nesto.drugo", []byte("{}")},
		{"prevelika poruka", events.SubjNodeCreated, []byte(strings.Repeat("a", maxPayload+1))},
		{"nije UTF-8", events.SubjNodeCreated, []byte{0xff, 0xfe, 0xfd}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			c, sink := newConsumer()
			err := c.Handle(context.Background(), tc.subject, tc.data)
			if !errors.Is(err, events.ErrPermanent) {
				t.Fatalf("očekivana trajna greška, dobijeno %v", err)
			}
			if len(sink.got) != 0 {
				t.Fatal("neispravan događaj ne sme da uđe u event store")
			}
		})
	}
}

func TestStoreFailureIsRetried(t *testing.T) {
	c, sink := newConsumer()
	sink.err = errors.New("baza nije dostupna")
	data := enc(t, events.NodeCreated{Meta: meta("r"), NodeID: fileX, Kind: "file", OwnerID: ana, Name: "a"})
	err := c.Handle(context.Background(), events.SubjNodeCreated, data)
	if err == nil || errors.Is(err, events.ErrPermanent) {
		t.Fatalf("pad baze mora biti prolazna greška (broker ponavlja), dobijeno %v", err)
	}
}

func TestNamesAreCleaned(t *testing.T) {
	c, sink := newConsumer()
	data := enc(t, events.NodeCreated{Meta: meta("n"), NodeID: fileX, Kind: "file", OwnerID: ana,
		Name: "a\nb\x00" + strings.Repeat("š", 400)})
	if err := c.Handle(context.Background(), events.SubjNodeCreated, data); err != nil {
		t.Fatal(err)
	}
	name := sink.got[0].SubjectName
	if strings.ContainsAny(name, "\n\x00") || len([]rune(name)) > 255 {
		t.Fatalf("naziv nije očišćen: %q", name)
	}
}

func TestDescribeAndActionOf(t *testing.T) {
	tests := []struct {
		e      StoredEvent
		name   string
		action string
		text   string
	}{
		{StoredEvent{Type: events.SubjNodeCreated, SubjectKind: "file"}, "a.txt", "file.upload", "Otpremljena datoteka „a.txt“"},
		{StoredEvent{Type: events.SubjNodeCreated, SubjectKind: "folder"}, "Projekti", "folder.create", "Kreiran folder „Projekti“"},
		{StoredEvent{Type: events.SubjNodeDeleted, SubjectKind: "folder"}, "Projekti", "folder.delete", "Obrisan folder „Projekti“"},
		{StoredEvent{Type: events.SubjVersionUploaded, Detail: "v2"}, "a.txt", "file.version", "Nova verzija v2 datoteke „a.txt“"},
		{StoredEvent{Type: events.SubjFileDownloaded}, "", "file.download", "Preuzeta datoteka „(nepoznato)“"},
		{StoredEvent{Type: events.SubjShareCreated, Detail: "group"}, "a.txt", "share.create", "Podeljeno „a.txt“ sa grupom"},
		{StoredEvent{Type: events.SubjShareRevoked}, "a.txt", "share.revoke", "Opozvano deljenje „a.txt“"},
		{StoredEvent{Type: "events.nesto"}, "x", "other", "Aktivnost"},
	}
	for _, tc := range tests {
		if got := actionOf(tc.e); got != tc.action {
			t.Errorf("%s: action=%q, očekivano %q", tc.e.Type, got, tc.action)
		}
		if got := describe(tc.e, tc.name); got != tc.text {
			t.Errorf("%s: opis=%q, očekivano %q", tc.e.Type, got, tc.text)
		}
	}
}
