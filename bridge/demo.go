package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	demoTick     = time.Second
	demoBoxWidth = 60
	demoHistory  = 300
)

// Demo is a Source with invented sessions that change over time; it never talks to herdr-core.
type Demo struct {
	now     func() time.Time
	changed chan struct{}
	never   chan struct{}

	mu   sync.Mutex
	rng  *rand.Rand
	sess []*demoSession
}

type demoStep struct {
	lines    []string
	msg      string
	bash     string
	question bool
}

type demoSession struct {
	addr, where string
	repo        *demoRepo
	status      string
	kind        string
	msg         string
	turn        uint64
	history     []string
	steps       []demoStep
	pending     *demoStep
	next        time.Time
	taskStart   time.Time
	task        int
	sel         int
	mode        int
	askBash     bool
	errorIn     int
	// puts maps each fake put path to its size; the demo writes no file.
	puts map[string]int
}

type demoSeed struct {
	repo  int
	addr  string
	where string
	turn  uint64
	state string
	kind  string
}

var demoSeeds = []demoSeed{
	{0, "laptop/t1", "api-gateway / 1", 6, "blocked", "permission"},
	{1, "laptop/t2", "docs-site / 1", 3, "working", ""},
	{2, "build-box/t3", "billing-svc / 2", 9, "blocked", "question"},
	{3, "build-box/t4", "billing-svc / 1", 4, "error", ""},
	{4, "laptop/t5", "web-app / 1", 12, "working", ""},
	{5, "build-box/t6", "ingest-worker / 1", 2, "working", ""},
	{6, "laptop/t7", "cli-tools / 1", 5, "idle", ""},
	{7, "build-box/t8", "search-index / 1", 8, "done", ""},
}

// NewDemo builds the fake sessions in their first states; now is the clock (tests pass a fake one).
func NewDemo(now func() time.Time) *Demo {
	d := &Demo{now: now, changed: make(chan struct{}, 1), never: make(chan struct{}), rng: rand.New(rand.NewPCG(7, 42))}
	t := now()
	for _, sd := range demoSeeds {
		s := &demoSession{addr: sd.addr, where: sd.where, repo: &demoRepos[sd.repo], turn: sd.turn - 1, errorIn: -1}
		s.history = demoBanner(s.repo)
		d.seed(s, sd, t)
		d.sess = append(d.sess, s)
	}
	d.notify()
	return d
}

func (d *Demo) seed(s *demoSession, sd demoSeed, t time.Time) {
	d.startTask(s, t, s.repo.prompts[0], false)
	s.steps = d.buildSteps(s.repo, 0, sd.kind == "question")
	s.askBash, s.errorIn = sd.kind == "permission", -1
	switch sd.state {
	case "blocked":
		d.runUntil(s, t, func() bool { return s.status == "blocked" })
	case "error":
		s.errorIn = 2
		d.runUntil(s, t, func() bool { return s.status == "error" })
	case "working":
		for range 1 + int(sd.turn%3) {
			s.next = t
			d.advance(s, t)
		}
	case "idle", "done":
		d.runUntil(s, t, func() bool { return s.status == "done" })
		if sd.state == "idle" {
			s.status, s.msg = "idle", ""
		}
	}
	s.taskStart = t.Add(-time.Duration(10+5*s.turn) * time.Second)
}

func (d *Demo) runUntil(s *demoSession, t time.Time, done func() bool) {
	for range 20 {
		if done() {
			return
		}
		s.next = t
		d.advance(s, t)
	}
}

// Run moves the sessions on until ctx ends.
func (d *Demo) Run(ctx context.Context) {
	tick := time.NewTicker(demoTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			d.step()
		}
	}
}

// step does each change that is due now.
func (d *Demo) step() {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	changed := false
	for _, s := range d.sess {
		if now.Before(s.next) {
			continue
		}
		changed = true
		switch s.status {
		case "working":
			d.advance(s, now)
		case "done":
			if d.rng.IntN(2) == 0 {
				s.status, s.msg = "idle", ""
				s.next = now.Add(d.between(90, 180))
			} else {
				d.nextTask(s, now)
			}
		case "idle":
			d.nextTask(s, now)
		case "blocked":
			d.choose(s, 0, now)
		case "error":
			s.history = append(s.history, "  ⎿  Retried. The API answered.")
			s.status, s.msg = "working", "Retrying"
			s.next = now.Add(3 * time.Second)
		}
	}
	if changed {
		d.notify()
	}
}

func (d *Demo) between(lo, hi int) time.Duration {
	return time.Duration(lo+d.rng.IntN(hi-lo+1)) * time.Second
}

func (d *Demo) notify() {
	select {
	case d.changed <- struct{}{}:
	default:
	}
}

func (d *Demo) nextTask(s *demoSession, now time.Time) {
	s.task++
	d.startTask(s, now, s.repo.prompts[s.task%len(s.repo.prompts)], false)
}

// startTask adds a user turn and queues the fake reply; quick is the short reply to a tablet send.
func (d *Demo) startTask(s *demoSession, now time.Time, prompt string, quick bool) {
	s.turn++
	if n := len(s.history); n > demoHistory {
		s.history = append([]string(nil), s.history[n-demoHistory:]...)
	}
	s.history = append(s.history, "", "> "+prompt, "")
	s.status, s.kind, s.msg, s.pending, s.sel = "working", "", "Thinking", nil, 0
	s.taskStart = now
	s.askBash = d.rng.IntN(2) == 0
	s.errorIn = -1
	if quick {
		s.steps = d.quickSteps(s.repo)
		s.next = now.Add(2 * time.Second)
		return
	}
	if d.rng.IntN(8) == 0 {
		s.errorIn = 1 + d.rng.IntN(3)
	}
	s.steps = d.buildSteps(s.repo, s.task, s.repo.question != "" && d.rng.IntN(3) == 0)
	s.next = now.Add(d.between(3, 6))
}

func (d *Demo) buildSteps(r *demoRepo, task int, question bool) []demoStep {
	f0, f1 := r.files[0], r.files[1]
	steps := []demoStep{
		{lines: []string{"● " + demoReplies[d.rng.IntN(len(demoReplies))]}, msg: "Thinking"},
		{lines: []string{"● Read(" + f0 + ")", fmt.Sprintf("  ⎿  Read %d lines", 40+d.rng.IntN(200))}, msg: "Read " + f0},
		{lines: []string{fmt.Sprintf(`● Search(pattern: "%s", path: ".")`, r.symbol), fmt.Sprintf("  ⎿  Found %d files", 2+d.rng.IntN(6))}, msg: "Search " + r.symbol},
	}
	if question {
		steps = append(steps, demoStep{question: true, msg: r.question})
	}
	adds, dels := 0, 0
	for _, l := range r.diff {
		switch f := strings.Fields(l); {
		case len(f) > 1 && f[1] == "+":
			adds++
		case len(f) > 1 && f[1] == "-":
			dels++
		}
	}
	update := []string{"● Update(" + f1 + ")", fmt.Sprintf("  ⎿  Updated %s with %d additions and %d removals", f1, adds, dels)}
	update = append(update, r.diff...)
	steps = append(steps,
		demoStep{lines: update, msg: "Edit " + f1},
		demoStep{lines: []string{"● Bash(" + r.test + ")", "  ⎿  " + r.testOut}, msg: "Bash: " + r.test, bash: r.test},
		demoStep{lines: []string{"● " + r.summaries[task%len(r.summaries)]}, msg: "Writing the summary"},
	)
	return steps
}

func (d *Demo) quickSteps(r *demoRepo) []demoStep {
	return []demoStep{
		{lines: []string{"● " + demoReplies[d.rng.IntN(len(demoReplies))]}, msg: "Thinking"},
		{lines: []string{"● Read(" + r.files[0] + ")", fmt.Sprintf("  ⎿  Read %d lines", 40+d.rng.IntN(200))}, msg: "Read " + r.files[0]},
		{lines: append([]string{"● Update(" + r.files[1] + ")", "  ⎿  Updated " + r.files[1]}, r.diff[:1]...), msg: "Edit " + r.files[1]},
		{lines: []string{"● Done. The change is in " + r.files[1] + "."}, msg: "Writing the summary"},
	}
}

// advance runs the next step of a working session, or ends the task.
func (d *Demo) advance(s *demoSession, now time.Time) {
	if len(s.steps) == 0 {
		s.status, s.msg = "done", s.repo.summaries[s.task%len(s.repo.summaries)]
		s.next = now.Add(d.between(60, 120))
		return
	}
	if s.errorIn == 0 {
		s.errorIn = -1
		s.history = append(s.history, "  ⎿  API Error (529 overloaded) · Retrying in 30 seconds… (attempt 3/10)")
		s.status, s.msg = "error", "API Error: 529 overloaded"
		s.next = now.Add(d.between(60, 90))
		return
	}
	if s.errorIn > 0 {
		s.errorIn--
	}
	st := s.steps[0]
	s.steps = s.steps[1:]
	switch {
	case st.question:
		s.pending, s.sel = &st, 0
		s.status, s.kind, s.msg = "blocked", "question", s.repo.question
		s.next = now.Add(d.between(150, 240))
		return
	case st.bash != "" && s.askBash:
		s.history = append(s.history, "", st.lines[0])
		s.pending, s.sel = &st, 0
		s.status, s.kind, s.msg = "blocked", "permission", "Allow Bash: "+st.bash+"?"
		s.next = now.Add(d.between(150, 240))
		return
	}
	s.history = append(s.history, "")
	s.history = append(s.history, st.lines...)
	s.msg = st.msg
	s.next = now.Add(d.between(4, 9))
}

// choose answers the open dialog with option i (0-based).
func (d *Demo) choose(s *demoSession, i int, now time.Time) {
	st := s.pending
	if st == nil {
		return
	}
	s.pending, s.sel, s.kind = nil, 0, ""
	switch {
	case st.question:
		s.history = append(s.history, "", "● User answered: "+s.repo.options[i])
	case i == 2:
		s.history = append(s.history, "  ⎿  User rejected the command")
		d.stop(s, now)
		return
	default:
		if i == 1 {
			s.askBash = false
		}
		s.history = append(s.history, st.lines[1:]...)
	}
	s.status, s.msg = "working", st.msg
	s.next = now.Add(3 * time.Second)
}

// stop ends the task and waits for the user, as Claude Code does after Esc.
func (d *Demo) stop(s *demoSession, now time.Time) {
	s.status, s.kind, s.msg, s.steps, s.pending = "idle", "", "", nil, nil
	s.next = now.Add(d.between(90, 180))
}

func (d *Demo) find(addr string) *demoSession {
	for _, s := range d.sess {
		if s.addr == addr {
			return s
		}
	}
	return nil
}

func demoErr(kind string) error {
	data, _ := json.Marshal(map[string]string{"kind": kind})
	return &rpcError{Code: -32000, Message: kind, Data: data}
}

func (d *Demo) CoreName() string { return "demo" }

func (d *Demo) CoreState() (bool, string) { return true, "" }

func (d *Demo) CoreChanged() <-chan struct{} { return d.never }

func (d *Demo) SessionsChanged() <-chan struct{} { return d.changed }

func (d *Demo) Sessions() []Session {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Session, 0, len(d.sess))
	for _, s := range d.sess {
		machine, _, _ := strings.Cut(s.addr, "/")
		out = append(out, Session{
			Addr: s.addr, Where: s.where, Agent: "claude", Status: s.status, Kind: s.kind,
			Msg: clip(s.msg, maxStatusMsg), Turn: s.turn, Cwd: s.repo.home + "/" + s.repo.name, Machine: machine,
		})
	}
	return out
}

func (d *Demo) Read(ctx context.Context, addr string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.find(addr)
	if s == nil {
		return "", demoErr("not_found")
	}
	return lastLines(strings.Join(d.render(s, d.now()), "\n"), maxScreenLines), nil
}

// Send types text as a new user turn; like herdr-core, it refuses while a dialog waits.
func (d *Demo) Send(ctx context.Context, addr, text string) (sendResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.find(addr)
	switch {
	case s == nil:
		return sendResult{}, demoErr("not_found")
	case s.status == "blocked":
		return sendResult{}, demoErr("blocked")
	}
	d.startTask(s, d.now(), text, true)
	if p, ok := strings.CutPrefix(text, drawingPrefix); ok {
		if n, ok := s.puts[p]; ok {
			s.steps = d.sketchSteps(p, n)
		}
	}
	d.notify()
	return sendResult{Turn: s.turn}, nil
}

// Put records a fake file for laptop sessions; build-box acts as a machine whose herdr-core has no terminal.put.
func (d *Demo) Put(ctx context.Context, addr, name string, data []byte) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.find(addr)
	if s == nil {
		return "", demoErr("not_found")
	}
	machine, t, _ := strings.Cut(addr, "/")
	if machine == "build-box" {
		return "", &rpcError{Code: -32601, Message: "method not found"}
	}
	if name == "" || strings.ContainsAny(name, `/\`) || len(data) == 0 {
		return "", demoErr("invalid_params")
	}
	if s.puts == nil {
		s.puts = map[string]int{}
	}
	base := "/tmp/hc-demo/" + t + "/"
	p, ext := base+name, path.Ext(name)
	for i := 2; ; i++ {
		if _, taken := s.puts[p]; !taken {
			break
		}
		p = fmt.Sprintf("%s%s-%d%s", base, strings.TrimSuffix(name, ext), i, ext)
	}
	s.puts[p] = len(data)
	return p, nil
}

func (d *Demo) sketchSteps(path string, size int) []demoStep {
	return []demoStep{
		{lines: []string{"● Read(" + path + ")", fmt.Sprintf("  ⎿  Read image (%d KB)", max(1, (size+1023)/1024))}, msg: "Read " + path},
		{lines: []string{"● " + demoSketchReplies[d.rng.IntN(len(demoSketchReplies))]}, msg: "Thinking"},
	}
}

func (d *Demo) Keys(ctx context.Context, addr string, keys []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.find(addr)
	if s == nil {
		return demoErr("not_found")
	}
	now := d.now()
	for _, k := range keys {
		d.key(s, k, now)
	}
	d.notify()
	return nil
}

func (d *Demo) key(s *demoSession, k string, now time.Time) {
	if s.status == "blocked" {
		switch k {
		case "up":
			s.sel = max(s.sel-1, 0)
		case "down":
			s.sel = min(s.sel+1, 2)
		case "enter":
			d.choose(s, s.sel, now)
		case "1", "2", "3":
			d.choose(s, int(k[0]-'1'), now)
		case "esc", "ctrl+c":
			s.history = append(s.history, "  ⎿  Interrupted by user")
			d.stop(s, now)
		}
		return
	}
	switch k {
	case "shift+tab":
		s.mode = (s.mode + 1) % 3
	case "esc", "ctrl+c":
		if s.status == "working" {
			s.history = append(s.history, "  ⎿  Interrupted by user")
			d.stop(s, now)
		}
	}
}

func demoBanner(r *demoRepo) []string {
	return demoBox([]string{
		"✻ Welcome to Claude Code!",
		"",
		"  /help for help, /status for your current setup",
		"",
		"  cwd: " + r.home + "/" + r.name,
	})
}

func demoBox(rows []string) []string {
	out := []string{"╭" + strings.Repeat("─", demoBoxWidth-2) + "╮"}
	for _, r := range rows {
		pad := max(demoBoxWidth-4-utf8.RuneCountInString(r), 0)
		out = append(out, "│ "+r+strings.Repeat(" ", pad)+" │")
	}
	return append(out, "╰"+strings.Repeat("─", demoBoxWidth-2)+"╯")
}

var demoModes = []string{"  ? for shortcuts", "  ⏵⏵ accept edits on (shift+tab to cycle)", "  ⏸ plan mode on (shift+tab to cycle)"}

func (d *Demo) render(s *demoSession, now time.Time) []string {
	lines := append([]string(nil), s.history...)
	lines = append(lines, "")
	switch {
	case s.status == "blocked" && s.pending != nil && s.pending.question:
		rows := []string{"☐ " + s.repo.name, "", s.repo.question}
		lines = append(lines, demoBox(append(rows, demoChoices(s.sel, s.repo.options[:])...))...)
		return lines
	case s.status == "blocked" && s.pending != nil:
		r := s.repo
		rows := []string{"Bash command", "", "  " + r.test, "  " + r.testDesc, "", "Do you want to proceed?"}
		opts := []string{"Yes", "Yes, and don't ask again for " + r.test, "No, and tell Claude what to do (esc)"}
		lines = append(lines, demoBox(append(rows, demoChoices(s.sel, opts)...))...)
		return lines
	case s.status == "working":
		secs := int(now.Sub(s.taskStart)/(5*time.Second)) * 5
		lines = append(lines, fmt.Sprintf("✻ %s… (%ds · esc to interrupt)", demoVerbs[s.turn%uint64(len(demoVerbs))], secs), "")
	}
	lines = append(lines, demoBox([]string{">"})...)
	return append(lines, demoModes[s.mode])
}

func demoChoices(sel int, opts []string) []string {
	out := make([]string, len(opts))
	for i, o := range opts {
		mark := "  "
		if i == sel {
			mark = "❯ "
		}
		out[i] = fmt.Sprintf("%s%d. %s", mark, i+1, o)
	}
	return out
}
