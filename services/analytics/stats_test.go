package main

import (
	"reflect"
	"testing"
)

func TestSummarize(t *testing.T) {
	files := []FileRow{
		{ID: "1", ContentType: "text/plain", Sizes: map[string]int64{"1": 10, "2": 15}},
		{ID: "2", ContentType: "text/plain", Sizes: map[string]int64{"1": 5}},
		{ID: "3", ContentType: "image/png", Sizes: map[string]int64{"1": 100}},
		{ID: "4", ContentType: "", Sizes: nil},
	}
	total, byType := summarize(files)
	if total != 130 {
		t.Fatalf("zauzeće=%d, očekivano 130 (zbir svih verzija)", total)
	}
	want := []TypeCount{{"text/plain", 2}, {"image/png", 1}, {"unknown", 1}}
	if !reflect.DeepEqual(byType, want) {
		t.Fatalf("po tipu=%v, očekivano %v", byType, want)
	}
	if total, byType := summarize(nil); total != 0 || byType == nil || len(byType) != 0 {
		t.Fatalf("prazan ulaz: total=%d byType=%v", total, byType)
	}
}

func TestPickTop(t *testing.T) {
	counts := []accessCount{{"a", 9}, {"obrisana", 7}, {"b", 5}, {"c", 4}, {"d", 3}, {"e", 2}, {"f", 1}}
	names := map[string]string{"a": "A", "b": "B", "c": "C", "d": "D", "e": "E", "f": "F"}
	got := pickTop(counts, names, 5)
	if len(got) != 5 || got[0].FileID != "a" || got[1].FileID != "b" || got[4].FileID != "e" {
		t.Fatalf("top=%+v", got)
	}
	for _, g := range got {
		if g.FileID == "obrisana" {
			t.Fatal("obrisana datoteka ne sme da bude u top 5")
		}
	}
	if got := pickTop(nil, names, 5); got == nil || len(got) != 0 {
		t.Fatalf("prazan ulaz mora dati prazan (ne nil) spisak: %v", got)
	}
}
