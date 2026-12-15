package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadTokenCreates(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "token")
	tok, err := loadToken(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) != 64 {
		t.Fatalf("want 64 hex chars, got %d", len(tok))
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	again, err := loadToken(p)
	if err != nil || again != tok {
		t.Fatalf("reload: %q %v", again, err)
	}
}

func TestLoadTokenEmpty(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token")
	os.WriteFile(p, []byte("\n"), 0o600)
	if _, err := loadToken(p); err == nil {
		t.Fatal("empty token file must fail")
	}
}

func TestLoadTokenMode(t *testing.T) {
	for _, c := range []struct {
		mode os.FileMode
		ok   bool
	}{{0o600, true}, {0o400, true}, {0o640, false}, {0o604, false}, {0o644, false}, {0o660, false}} {
		p := filepath.Join(t.TempDir(), "token")
		if err := os.WriteFile(p, []byte("abc\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		os.Chmod(p, c.mode)
		tok, err := loadToken(p)
		if (err == nil) != c.ok || (c.ok && tok != "abc") {
			t.Errorf("mode %04o: got %q, %v", c.mode, tok, err)
		}
	}
}

func TestTokenOK(t *testing.T) {
	cases := []struct {
		want, got string
		ok        bool
	}{
		{"abc", "abc", true},
		{"abc", "abd", false},
		{"abc", "ab", false},
		{"abc", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		if tokenOK(c.want, c.got) != c.ok {
			t.Errorf("tokenOK(%q,%q) != %v", c.want, c.got, c.ok)
		}
	}
}
