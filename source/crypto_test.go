package main

import (
	"strings"
	"testing"
)

func TestDerivePassphraseLength(t *testing.T) {
	salt := []byte("0123456789abcdef")
	for _, tc := range []struct {
		pass string
		ok   bool
	}{
		{"", false},
		{"1234567", false},
		{"12345678", true},
		{strings.Repeat("x", 1024), true},
		{strings.Repeat("x", 1025), false},
	} {
		key, err := derive(tc.pass, salt)
		if tc.ok && (err != nil || len(key) != 32) {
			t.Fatalf("%d-character passphrase rejected: %v", len(tc.pass), err)
		}
		if !tc.ok && err == nil {
			t.Fatalf("%d-character passphrase accepted", len(tc.pass))
		}
	}
}
