package main

import (
	"path"
	"strings"
	"sync"
	"unicode/utf8"
)

type Session struct {
	Addr    string `json:"addr"`
	Where   string `json:"where"`
	Agent   string `json:"agent"`
	Status  string `json:"status"`
	Kind    string `json:"kind"`
	Msg     string `json:"msg"`
	Turn    uint64 `json:"turn"`
	Cwd     string `json:"cwd"`
	Machine string `json:"machine"`
}

var shells = map[string]bool{"zsh": true, "bash": true, "sh": true, "fish": true, "nu": true}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func obj(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// toSession maps one herdr-core Terminal object; ok is false for finished terminals and shells.
func toSession(t map[string]any) (Session, bool) {
	if st := str(t["state"]); st != "" && st != "live" {
		return Session{}, false
	}
	addr := str(t["address"])
	fg := obj(t["foreground"])
	status := obj(t["status"])

	agent := str(status["app"])
	if fgArgv, _ := fg["argv"].([]any); agent == "" && len(fgArgv) > 0 {
		// The OS name can be a version string (claude shows as "2.1.346"), so argv[0] comes first.
		agent = path.Base(str(fgArgv[0]))
	}
	if agent == "" {
		agent = str(fg["name"])
	}
	if agent == "" {
		if argv, _ := t["argv"].([]any); len(argv) > 0 {
			agent = path.Base(str(argv[0]))
		}
	}
	agent = strings.TrimPrefix(agent, "-")
	if shells[agent] {
		return Session{}, false
	}

	where := str(obj(t["labels"])["where"])
	if where == "" {
		where = str(t["name"])
	}
	if where == "" {
		where = str(t["title"])
	}
	cwd := str(fg["cwd"])
	if cwd == "" {
		cwd = str(t["cwd"])
	}
	turn, _ := t["turn"].(float64)
	machine := ""
	if i := strings.Index(addr, "/"); i >= 0 {
		machine = addr[:i]
	}
	state := str(status["state"])
	kind := ""
	if state == "blocked" {
		kind = clip(str(status["kind"]), maxStatusKind)
	}
	return Session{
		Addr:    addr,
		Where:   where,
		Agent:   agent,
		Status:  state,
		Kind:    kind,
		Msg:     clip(str(status["msg"]), maxStatusMsg),
		Turn:    uint64(turn),
		Cwd:     cwd,
		Machine: machine,
	}, true
}

// The program writes kind and msg, so both get a limit: AppLoad drops a sessions record that is too large.
const maxStatusMsg, maxStatusKind = 120, 24

// clip joins s into one line of at most n runes; a cut text ends in an ellipsis.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// Store keeps the raw terminal objects in herdr-core order.
type Store struct {
	mu      sync.Mutex
	terms   []map[string]any
	changed chan struct{}
}

func NewStore() *Store { return &Store{changed: make(chan struct{}, 1)} }

func (s *Store) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *Store) Replace(terms []map[string]any) {
	s.mu.Lock()
	s.terms = terms
	s.mu.Unlock()
	s.notify()
}

// Patch merges event data fields into one terminal; false if the terminal is unknown.
func (s *Store) Patch(addr string, data map[string]any) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.terms {
		if str(t["address"]) == addr {
			for k, v := range data {
				t[k] = v
			}
			s.notify()
			return true
		}
	}
	return false
}

// Cols returns the width of a terminal, or 0 if the Store does not know it.
func (s *Store) Cols(addr string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.terms {
		if str(t["address"]) == addr {
			cols, _ := t["cols"].(float64)
			return int(cols)
		}
	}
	return 0
}

func (s *Store) Sessions() []Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Session{}
	for _, t := range s.terms {
		if ss, ok := toSession(t); ok {
			out = append(out, ss)
		}
	}
	return out
}
