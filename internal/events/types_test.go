package events

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestStampAndJSONShape(t *testing.T) {
	ev := &NodeCreated{NodeID: "n1", Kind: KindFolder, OwnerID: "o1", Name: "Projekti"}
	ev.Stamp()
	id := ev.MetaID()
	if id == "" || ev.OccurredAt.IsZero() {
		t.Fatalf("Stamp nije popunio polja: %+v", ev.Meta)
	}
	ev.Stamp()
	if ev.MetaID() != id {
		t.Fatal("drugi Stamp ne sme da menja EventID")
	}

	data, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"eventId", "occurredAt", "nodeId", "kind", "ownerId", "name"} {
		if _, ok := m[k]; !ok {
			t.Errorf("nedostaje polje %q u %s", k, data)
		}
	}
	if _, ok := m["parentId"]; ok {
		t.Error("prazan parentId ne sme da se pojavi u JSON-u")
	}
}

func TestDecode(t *testing.T) {
	ev, err := Decode[NodeRenamed]([]byte(`{"eventId":"e1","nodeId":"n1","ownerId":"o1","name":"Novo","neNaucnoPolje":1}`))
	if err != nil || ev.NodeID != "n1" || ev.Name != "Novo" || ev.EventID != "e1" {
		t.Fatalf("ev=%+v err=%v", ev, err)
	}
	if _, err := Decode[NodeRenamed]([]byte(`ovo nije json`)); !errors.Is(err, ErrPermanent) {
		t.Fatalf("očekivana trajna greška, dobijeno %v", err)
	}
}

func TestNewIDUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := NewID()
		if len(id) != 32 || seen[id] {
			t.Fatalf("neispravan ili ponovljen ID %q", id)
		}
		seen[id] = true
	}
}

func TestRedeliveryDelay(t *testing.T) {
	if redeliveryDelay(1) != time.Second || redeliveryDelay(2) != 2*time.Second {
		t.Fatalf("1=%v 2=%v", redeliveryDelay(1), redeliveryDelay(2))
	}
	if redeliveryDelay(50) != 30*time.Second {
		t.Fatalf("očekivano ograničenje na 30s, dobijeno %v", redeliveryDelay(50))
	}
}
