package main

import (
	"strings"
	"testing"
)

func TestValidGroupName(t *testing.T) {
	tests := []struct {
		in string
		ok bool
	}{
		{"Tim", true}, {"Projekat 2026", true}, {"Đaci-prvaci_1", true},
		{"", false}, {"<script>", false}, {"a;b", false}, {strings.Repeat("a", 51), false},
	}
	for _, tc := range tests {
		if got := validGroupName(tc.in); got != tc.ok {
			t.Errorf("validGroupName(%q)=%v, očekivano %v", tc.in, got, tc.ok)
		}
	}
}

func TestIDPatterns(t *testing.T) {
	if !objectIDPattern.MatchString("64b7f0c2a1b2c3d4e5f60718") {
		t.Error("ispravan ObjectID odbijen")
	}
	for _, bad := range []string{"", "abc", "64B7F0C2A1B2C3D4E5F60718", "64b7f0c2a1b2c3d4e5f6071", "64b7f0c2a1b2c3d4e5f60718x"} {
		if objectIDPattern.MatchString(bad) {
			t.Errorf("prihvaćen neispravan ObjectID %q", bad)
		}
	}
	if !groupIDPattern.MatchString(strings.Repeat("a1", 16)) || groupIDPattern.MatchString("abc") {
		t.Error("groupIDPattern ne radi ispravno")
	}
}

func TestValidEmail(t *testing.T) {
	if !validEmail("ana@example.com") {
		t.Error("ispravan imejl odbijen")
	}
	for _, bad := range []string{"", "nije-imejl", "Ana <ana@example.com>", "a@b.com\r\nBcc: x@y.com"} {
		if validEmail(bad) {
			t.Errorf("prihvaćen neispravan imejl %q", bad)
		}
	}
}

func TestValidNodeName(t *testing.T) {
	if !validNodeName("Izveštaj 2026.pdf") || validNodeName("") || validNodeName("a\nb") ||
		validNodeName(strings.Repeat("a", 256)) {
		t.Error("validNodeName ne radi ispravno")
	}
}
