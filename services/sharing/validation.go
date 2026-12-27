package main

import (
	"net/mail"
	"regexp"
	"unicode"
	"unicode/utf8"
)

var (
	objectIDPattern = regexp.MustCompile(`^[0-9a-f]{24}$`)
	groupIDPattern  = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

const (
	maxGroupsPerUser = 50
	maxNameLen       = 255
)

func validGroupName(s string) bool {
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 50 {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) &&
			r != ' ' && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

func validEmail(s string) bool {
	if s == "" || len(s) > 254 {
		return false
	}
	addr, err := mail.ParseAddress(s)
	return err == nil && addr.Address == s
}

func validNodeName(s string) bool {
	n := utf8.RuneCountInString(s)
	if n < 1 || n > maxNameLen {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
