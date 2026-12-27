package main

import (
	"strings"
	"testing"
)

func TestValidSearchQuery(t *testing.T) {
	tests := []struct {
		in string
		ok bool
	}{
		{"izvestaj", true}, {"Đaci", true}, {"a", true}, {"izveštaj 2026.pdf", true},
		{"", false}, {strings.Repeat("a", 101), false}, {"a\nb", false}, {"a\x00b", false},
	}
	for _, tc := range tests {
		if got := validSearchQuery(tc.in); got != tc.ok {
			t.Errorf("validSearchQuery(%q)=%v, očekivano %v", tc.in, got, tc.ok)
		}
	}
}
