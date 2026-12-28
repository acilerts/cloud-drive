package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/acilerts/cloud-drive/internal/events"
)

const (
	ixOwner  = "aaaaaaaaaaaaaaaaaaaaaaaa"
	ixOther  = "bbbbbbbbbbbbbbbbbbbbbbbb"
	ixFolder = "f0f0f0f0f0f0f0f0f0f0f0f0"
	ixSub    = "f1f1f1f1f1f1f1f1f1f1f1f1"
	ixFile   = "f2f2f2f2f2f2f2f2f2f2f2f2"
)

type fakeIndex struct{ docs map[string]NodeDoc }

func newFakeIndex() *fakeIndex { return &fakeIndex{docs: map[string]NodeDoc{}} }

func (f *fakeIndex) Index(_ context.Context, d NodeDoc) error { f.docs[d.ID] = d; return nil }
func (f *fakeIndex) Get(_ context.Context, id string) (*NodeDoc, error) {
	d, ok := f.docs[id]
	if !ok {
		return nil, nil
	}
	return &d, nil
}
func (f *fakeIndex) Rename(_ context.Context, id, name string, at time.Time) (bool, error) {
	d, ok := f.docs[id]
	if !ok {
		return false, nil
	}
	d.Name, d.UpdatedAt = name, at
	f.docs[id] = d
	return true, nil
}
func (f *fakeIndex) SetVersion(_ context.Context, id string, v int, at time.Time) (bool, error) {
	d, ok := f.docs[id]
	if !ok {
		return false, nil
	}
	d.Version, d.UpdatedAt = v, at
	f.docs[id] = d
	return true, nil
}
func (f *fakeIndex) Delete(_ context.Context, id string) error {
	delete(f.docs, id)
	for k, d := range f.docs {
		if slices.Contains(d.Ancestors, id) {
			delete(f.docs, k)
		}
	}
	return nil
}
func (f *fakeIndex) Search(context.Context, string, []string, string, int) ([]NodeDoc, error) {
	return nil, nil
}

func ixIndexer() (*Indexer, *fakeIndex) {
	idx := newFakeIndex()
	return &Indexer{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), idx: idx}, idx
}

func ixMeta(id string) events.Meta {
	return events.Meta{EventID: id, OccurredAt: time.Now().UTC().Add(-time.Second)}
}

func ixEncode(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func ixCreated(t *testing.T, x *Indexer, id, kind, owner, parent, name string) error {
	t.Helper()
	return x.Handle(context.Background(), events.SubjNodeCreated, ixEncode(t, events.NodeCreated{
		Meta: ixMeta("c-" + id), NodeID: id, Kind: kind, OwnerID: owner, ParentID: parent, Name: name}))
}

func TestIndexerBuildsAncestors(t *testing.T) {
	x, idx := ixIndexer()
	if err := ixCreated(t, x, ixFolder, "folder", ixOwner, "", "Projekti"); err != nil {
		t.Fatal(err)
	}
	if err := ixCreated(t, x, ixSub, "folder", ixOwner, ixFolder, "Podfolder"); err != nil {
		t.Fatal(err)
	}
	if err := ixCreated(t, x, ixFile, "file", ixOwner, ixSub, "Izveštaj.txt"); err != nil {
		t.Fatal(err)
	}
	if root := idx.docs[ixFolder]; len(root.Ancestors) != 0 || root.Version != 0 {
		t.Fatalf("koren: %+v", root)
	}
	if got := idx.docs[ixFile]; !slices.Equal(got.Ancestors, []string{ixFolder, ixSub}) || got.Version != 1 || got.Name != "Izveštaj.txt" {
		t.Fatalf("datoteka: %+v", got)
	}
}

func TestIndexerWaitsForParent(t *testing.T) {
	x, _ := ixIndexer()
	err := ixCreated(t, x, ixSub, "folder", ixOwner, ixFolder, "Podfolder")
	if err == nil || errors.Is(err, events.ErrPermanent) {
		t.Fatalf("dete pre roditelja mora biti prolazna greška (broker ponavlja), dobijeno %v", err)
	}
	if err := ixCreated(t, x, ixFolder, "folder", ixOwner, "", "Projekti"); err != nil {
		t.Fatal(err)
	}
	if err := ixCreated(t, x, ixSub, "folder", ixOwner, ixFolder, "Podfolder"); err != nil {
		t.Fatalf("posle indeksiranja roditelja mora da uspe: %v", err)
	}
}

func TestIndexerRejectsForeignParent(t *testing.T) {
	x, idx := ixIndexer()
	if err := ixCreated(t, x, ixFolder, "folder", ixOther, "", "Tuđ folder"); err != nil {
		t.Fatal(err)
	}
	err := ixCreated(t, x, ixSub, "folder", ixOwner, ixFolder, "Podmetnut")
	if !errors.Is(err, events.ErrPermanent) {
		t.Fatalf("čvor pod tuđim folderom mora biti trajna greška, dobijeno %v", err)
	}
	if _, ok := idx.docs[ixSub]; ok {
		t.Fatal("podmetnut čvor ne sme da uđe u indeks")
	}
}

func TestIndexerRenameVersionDelete(t *testing.T) {
	x, idx := ixIndexer()
	_ = ixCreated(t, x, ixFolder, "folder", ixOwner, "", "Projekti")
	_ = ixCreated(t, x, ixFile, "file", ixOwner, ixFolder, "a.txt")
	ctx := context.Background()

	if err := x.Handle(ctx, events.SubjNodeRenamed, ixEncode(t, events.NodeRenamed{
		Meta: ixMeta("r1"), NodeID: ixFile, OwnerID: ixOwner, Name: "budzet.txt"})); err != nil {
		t.Fatal(err)
	}
	if idx.docs[ixFile].Name != "budzet.txt" {
		t.Fatalf("naziv nije ažuriran: %+v", idx.docs[ixFile])
	}
	if err := x.Handle(ctx, events.SubjNodeRenamed, ixEncode(t, events.NodeRenamed{
		Meta: ixMeta("r2"), NodeID: ixSub, OwnerID: ixOwner, Name: "x"})); err != nil {
		t.Fatalf("preimenovanje neindeksiranog čvora ne sme biti greška: %v", err)
	}

	if err := x.Handle(ctx, events.SubjVersionUploaded, ixEncode(t, events.VersionUploaded{
		Meta: ixMeta("v1"), FileID: ixFile, OwnerID: ixOwner, Name: "budzet.txt", Version: 4})); err != nil {
		t.Fatal(err)
	}
	if idx.docs[ixFile].Version != 4 {
		t.Fatalf("verzija nije ažurirana: %+v", idx.docs[ixFile])
	}

	if err := x.Handle(ctx, events.SubjNodeDeleted, ixEncode(t, events.NodeDeleted{
		Meta: ixMeta("d1"), NodeID: ixFolder, Kind: "folder", OwnerID: ixOwner})); err != nil {
		t.Fatal(err)
	}
	if len(idx.docs) != 0 {
		t.Fatalf("brisanje foldera mora da ukloni i potomke: %+v", idx.docs)
	}
}

func TestIndexerInvalidEventsArePermanent(t *testing.T) {
	x, idx := ixIndexer()
	ctx := context.Background()
	bad := []struct {
		name, subject string
		data          []byte
	}{
		{"loš JSON", events.SubjNodeCreated, []byte("nije json")},
		{"loš ID", events.SubjNodeCreated, ixEncode(t, events.NodeCreated{Meta: ixMeta("a"), NodeID: "xyz", Kind: "file", OwnerID: ixOwner, Name: "a"})},
		{"loš tip", events.SubjNodeCreated, ixEncode(t, events.NodeCreated{Meta: ixMeta("b"), NodeID: ixFile, Kind: "nešto", OwnerID: ixOwner, Name: "a"})},
		{"prazan naziv", events.SubjNodeCreated, ixEncode(t, events.NodeCreated{Meta: ixMeta("c"), NodeID: ixFile, Kind: "file", OwnerID: ixOwner, Name: ""})},
		{"verzija 0", events.SubjVersionUploaded, ixEncode(t, events.VersionUploaded{Meta: ixMeta("d"), FileID: ixFile, Version: 0})},
		{"nepoznata tema", "events.nesto.drugo", []byte("{}")},
	}
	for _, tc := range bad {
		if err := x.Handle(ctx, tc.subject, tc.data); !errors.Is(err, events.ErrPermanent) {
			t.Errorf("%s: očekivana trajna greška, dobijeno %v", tc.name, err)
		}
	}
	if len(idx.docs) != 0 {
		t.Fatal("neispravan događaj ne sme da uđe u indeks")
	}
}
