package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestMergeRoots(t *testing.T) {
	a := "aaaaaaaaaaaaaaaaaaaaaaaa"
	b := "bbbbbbbbbbbbbbbbbbbbbbbb"
	got := mergeRoots([]string{b, a, "nije-id"}, []string{a, "", "BBBB"})
	if want := []string{a, b}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got=%v, očekivano %v", got, want)
	}
	if got := mergeRoots(); len(got) != 0 || got == nil {
		t.Fatalf("prazan ulaz mora dati prazan (ne nil) spisak, dobijeno %v", got)
	}

	var many []string
	for i := 0; i < maxSharedRoots+50; i++ {
		many = append(many, strings.Repeat("a", 16)+strings.Repeat("0", 8-len(itoa(i)))+itoa(i))
	}
	if got := mergeRoots(many); len(got) != maxSharedRoots {
		t.Fatalf("spisak mora biti ograničen na %d, dobijeno %d", maxSharedRoots, len(got))
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var d []byte
	for ; n > 0; n /= 10 {
		d = append([]byte{byte('0' + n%10)}, d...)
	}
	return string(d)
}
