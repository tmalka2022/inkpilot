package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func term(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestToSession(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want *Session
	}{
		{"mac agent", `{"address":"t49","argv":["/bin/zsh","-l"],"cwd":"/a","state":"live","turn":18,
			"foreground":{"name":"2.1.346","cwd":"/b"},"labels":{"where":"demo / 1"},
			"status":{"app":"claude-code","state":"done"},"title":"x"}`,
			&Session{Addr: "t49", Where: "demo / 1", Agent: "claude-code", Status: "done", Turn: 18, Cwd: "/b", Machine: ""}},
		{"remote agent", `{"address":"devbox/t9","argv":["sh"],"cwd":"/h","state":"live","turn":584,
			"foreground":{"name":"claude","cwd":"/h"},"labels":{"where":"api / 1"},"status":{"app":"claude-code","state":"working"}}`,
			&Session{Addr: "devbox/t9", Where: "api / 1", Agent: "claude-code", Status: "working", Turn: 584, Cwd: "/h", Machine: "devbox"}},
		{"no status, title fallback", `{"address":"t7","argv":["vim"],"cwd":"/c","state":"live","foreground":{"name":"vim","cwd":""},"title":"edit"}`,
			&Session{Addr: "t7", Where: "edit", Agent: "vim", Status: "", Cwd: "/c"}},
		{"foreground argv before os name", `{"address":"t6","argv":["/bin/zsh"],"cwd":"/c","state":"live","foreground":{"name":"2.1.346","argv":["claude","--resume","x"],"cwd":"/d"}}`,
			&Session{Addr: "t6", Agent: "claude", Cwd: "/d"}},
		{"argv fallback", `{"address":"t8","argv":["/usr/bin/htop"],"cwd":"/","state":"live"}`,
			&Session{Addr: "t8", Agent: "htop", Cwd: "/"}},
		{"blocked with kind and msg", `{"address":"t10","argv":["claude"],"cwd":"/c","state":"live","status":{"app":"claude-code","state":"blocked","kind":"permission","msg":"  Bash:\n  rm -rf build  "}}`,
			&Session{Addr: "t10", Agent: "claude-code", Status: "blocked", Kind: "permission", Msg: "Bash: rm -rf build", Cwd: "/c"}},
		{"kind only when blocked", `{"address":"t11","argv":["claude"],"cwd":"/c","state":"live","status":{"app":"claude-code","state":"working","kind":"question","msg":"1 shell still running","progress":40}}`,
			&Session{Addr: "t11", Agent: "claude-code", Status: "working", Msg: "1 shell still running", Cwd: "/c"}},
		{"null kind and no msg", `{"address":"t12","argv":["claude"],"cwd":"/c","state":"live","status":{"app":"claude-code","state":"blocked","kind":null}}`,
			&Session{Addr: "t12", Agent: "claude-code", Status: "blocked", Cwd: "/c"}},
		{"a long kind is cut", `{"address":"t13","argv":["claude"],"cwd":"/c","state":"live","status":{"state":"blocked","kind":"` + strings.Repeat("k", 300) + `"}}`,
			&Session{Addr: "t13", Agent: "claude", Status: "blocked", Kind: strings.Repeat("k", maxStatusKind-1) + "…", Cwd: "/c"}},
		{"zsh shell", `{"address":"t4s","argv":["/bin/zsh"],"state":"live","foreground":{"name":"zsh","cwd":"/"}}`, nil},
		{"login shell", `{"address":"t4x","argv":["/bin/bash"],"state":"live","foreground":{"name":"-bash","cwd":"/"}}`, nil},
		{"remote fish", `{"address":"devbox/t2","argv":["fish"],"state":"live"}`, nil},
		{"nu by argv", `{"address":"t3","argv":["/opt/bin/nu"],"state":"live","foreground":null}`, nil},
		{"finished", `{"address":"t5","argv":["claude"],"state":"finished","status":{"app":"claude-code","state":"done"}}`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := toSession(term(t, c.in))
			if c.want == nil {
				if ok {
					t.Fatalf("want dropped, got %+v", got)
				}
				return
			}
			if !ok || got != *c.want {
				t.Fatalf("got %+v ok=%v, want %+v", got, ok, *c.want)
			}
		})
	}
}

func TestClip(t *testing.T) {
	long := strings.Repeat("é", 200)
	got := clip(long, maxStatusMsg)
	if n := len([]rune(got)); n != maxStatusMsg || !strings.HasSuffix(got, "…") {
		t.Fatalf("clip: %d runes, %q", n, got)
	}
	if exact := strings.Repeat("é", maxStatusMsg); clip(exact, maxStatusMsg) != exact {
		t.Fatal("a text at the limit must stay whole")
	}
	s, ok := toSession(term(t, `{"address":"t1","argv":["claude"],"cwd":"/","state":"live","status":{"state":"error","msg":"`+long+`"}}`))
	if !ok || len([]rune(s.Msg)) != maxStatusMsg {
		t.Fatalf("session msg has %d runes", len([]rune(s.Msg)))
	}
}

func TestStoreCols(t *testing.T) {
	s := NewStore()
	s.Replace([]map[string]any{
		term(t, `{"address":"t1","argv":["claude"],"state":"live","cols":141,"rows":43}`),
		term(t, `{"address":"devbox/t9","argv":["claude"],"state":"live"}`),
	})
	if got := s.Cols("t1"); got != 141 {
		t.Fatalf("t1 cols %d", got)
	}
	if s.Cols("devbox/t9") != 0 || s.Cols("t404") != 0 {
		t.Fatal("unknown cols must be 0, so Read asks terminal.get")
	}
	s.Patch("t1", term(t, `{"cols":100,"rows":30}`))
	if got := s.Cols("t1"); got != 100 {
		t.Fatalf("t1 cols after a size event: %d", got)
	}
}

func TestStorePatch(t *testing.T) {
	s := NewStore()
	s.Replace([]map[string]any{
		term(t, `{"address":"t1","argv":["zsh"],"state":"live","foreground":{"name":"zsh","cwd":"/"}}`),
		term(t, `{"address":"t2","argv":["zsh"],"state":"live","status":{"app":"claude-code","state":"idle"}}`),
	})
	if n := len(s.Sessions()); n != 1 {
		t.Fatalf("want 1 session, got %d", n)
	}
	if !s.Patch("t1", term(t, `{"status":{"app":"claude-code","state":"working"},"records":{}}`)) {
		t.Fatal("patch t1 failed")
	}
	if !s.Patch("t2", term(t, `{"status":null}`)) {
		t.Fatal("patch t2 failed")
	}
	if s.Patch("t9", map[string]any{}) {
		t.Fatal("patch of unknown terminal must fail")
	}
	got := s.Sessions()
	if len(got) != 1 || got[0].Addr != "t1" || got[0].Status != "working" {
		t.Fatalf("got %+v", got)
	}
}

func TestPatchOf(t *testing.T) {
	for _, c := range []struct {
		typ, data string
		want      []string
	}{
		{"turn", `{"state":"blocked","turn":14}`, []string{"turn"}},
		{"status", `{"records":{},"reported":true,"status":{"state":"idle"},"status_ms":5}`, []string{"records", "reported", "status", "status_ms"}},
		{"labels", `{"labels":{"where":"a / 1"}}`, []string{"labels"}},
		{"size", `{"cols":100,"rows":30}`, []string{"cols", "rows"}},
		{"size", `{"size":[100,30]}`, nil},
		{"finished", `{"state":"finished"}`, nil},
	} {
		got := patchOf(event{Type: c.typ, Data: term(t, c.data)})
		if len(got) != len(c.want) {
			t.Errorf("%s %s: got %v, want %v", c.typ, c.data, got, c.want)
		}
		for _, k := range c.want {
			if _, ok := got[k]; !ok {
				t.Errorf("%s %s: no %q in %v", c.typ, c.data, k, got)
			}
		}
	}
}

func TestLastLines(t *testing.T) {
	if got := lastLines("a\nb\n\n  \n", 60); got != "a\nb" {
		t.Fatalf("got %q", got)
	}
	if got := lastLines("1\n2\n3\n4", 2); got != "3\n4" {
		t.Fatalf("got %q", got)
	}
}

func TestUnwrap(t *testing.T) {
	long := "  - Assembly book: step A27, step A28, and step A20 (laser link) in"
	for len(long) < 70 {
		long += " x"
	}
	in := long + "\n    Bench mode.\n  - Pi book: step 6.4.\n" + strings.Repeat("─", 80) + "\n  next"
	got := unwrap(in, 80)
	want := long + " Bench mode.\n  - Pi book: step 6.4.\n" + strings.Repeat("─", 80) + "\n  next"
	if got != want {
		t.Fatalf("unwrap:\n%q\nwant\n%q", got, want)
	}
	if unwrap(in, 0) != in {
		t.Fatal("cols 0 must leave the text as is")
	}
}
