package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	tsBinary   = "/home/root/tailscale/tailscale"
	tsPollIdle = 15 * time.Second
	tsCmdLimit = 20 * time.Second
)

// tsState is what the UI shows: state is running, stopped, needs-login, starting, off (no daemon) or missing.
type tsState struct {
	T     string `json:"t"`
	State string `json:"state"`
	IP    string `json:"ip"`
	Login string `json:"login,omitempty"`
	Busy  bool   `json:"busy"`
	Msg   string `json:"msg,omitempty"`
}

var loginURL = regexp.MustCompile(`https://login\.tailscale\.com/\S+`)

// parseTSStatus reads the output of "tailscale status --json"; ok is false when it is not a status.
func parseTSStatus(out []byte) (tsState, bool) {
	st := tsState{T: "ts"}
	var s struct {
		BackendState string
		AuthURL      string
		Self         *struct{ TailscaleIPs []string }
	}
	if json.Unmarshal(out, &s) != nil || s.BackendState == "" {
		return st, false
	}
	switch s.BackendState {
	case "Running":
		st.State = "running"
	case "Stopped":
		st.State = "stopped"
	case "NeedsLogin", "NeedsMachineAuth":
		st.State = "needs-login"
		st.Login = s.AuthURL
	default:
		st.State = "starting"
	}
	if s.Self != nil {
		for _, ip := range s.Self.TailscaleIPs {
			if len(ip) > 0 && ip[0] != 'f' { // the IPv4 address; IPv6 tailnet addresses start with fd7a:
				st.IP = ip
				break
			}
		}
	}
	return st, true
}

// tsStatus returns ok false when the answer says nothing (a slow CLI on a busy CPU); the caller keeps the old state.
func tsStatus(ctx context.Context) (tsState, bool) {
	st := tsState{T: "ts"}
	if _, err := os.Stat(tsBinary); err != nil {
		st.State = "missing"
		return st, true
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tsBinary, "status", "--json", "--peers=false")
	cmd.WaitDelay = time.Second // Output must return, or the tracker never polls again
	out, err := cmd.Output()
	if ctx.Err() != nil {
		logf("tailscale status: no answer in 5 s")
		return st, false
	}
	if parsed, ok := parseTSStatus(out); ok {
		return parsed, true
	}
	if err != nil && len(out) == 0 {
		st.State = "off"
		return st, true
	}
	logf("tailscale status: unreadable output (%v): %.80q", err, out)
	return st, false
}

// tsMsg turns the output of tailscale up or down into a short message for the UI.
func tsMsg(out []byte, err error) string {
	if u := loginURL.Find(out); u != nil {
		return "log in at " + string(u)
	}
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(string(out))
	if strings.Contains(msg, "failed to connect to local tailscaled") {
		return "Tailscale daemon is not running"
	}
	if len(msg) > 160 {
		msg = msg[:160]
	}
	if msg == "" {
		msg = err.Error()
	}
	return msg
}

func upArgs(inbound bool) []string {
	return []string{"up", "--hostname=remarkable", "--timeout=15s", fmt.Sprintf("--shields-up=%t", !inbound)}
}

func tsRun(ctx context.Context, up bool) string {
	ctx, cancel := context.WithTimeout(ctx, tsCmdLimit)
	defer cancel()
	args := []string{"down"}
	if up {
		args = upArgs(loadDialConf(bridgeConfPath).inbound)
	}
	out, err := exec.CommandContext(ctx, tsBinary, args...).CombinedOutput()
	if err != nil {
		logf("tailscale %s: %v: %.300q", args[0], err, loginURL.ReplaceAll(out, []byte("<login URL>")))
	}
	return tsMsg(out, err)
}

// tsAct is what main must do after a Tailscale event.
type tsAct struct {
	send      bool // send the ts line to the UI
	closeLink bool // the tailnet link is dead; close it
	dial      bool // the tailnet is back; dial now
	poll      bool // start a status command
}

// tsTracker holds the Tailscale state for the header; one goroutine owns it.
type tsTracker struct {
	st       tsState
	busy     bool
	msgFresh bool // Msg came from the last up/down and no status came since
	polling  bool // a status command runs
	again    bool // that status started before an up/down ended, so its result is old
}

func (t *tsTracker) Line() string {
	st := t.st
	st.T, st.Busy = "ts", t.busy
	return encode(st)
}

// Start marks an up/down as running; it returns false while one runs already.
func (t *tsTracker) Start() bool {
	if t.busy {
		return false
	}
	t.busy = true
	t.st.Msg = ""
	return true
}

// Poll reports whether the caller must start a status command now; one runs at a time.
func (t *tsTracker) Poll() bool {
	if t.polling {
		t.again = true
		return false
	}
	t.polling = true
	return true
}

// OnStatus takes one poll result; via and connected describe the bridge link.
func (t *tsTracker) OnStatus(st tsState, ok bool, via string, connected bool) tsAct {
	t.polling = false
	if t.again {
		t.again = false
		return tsAct{poll: t.Poll()}
	}
	if !ok {
		return tsAct{}
	}
	old := t.st
	fresh := t.msgFresh
	t.msgFresh = false
	t.st = st
	t.st.Msg = old.Msg
	if st.State == old.State && st.IP == old.IP && st.Login == old.Login {
		return tsAct{}
	}
	// A message such as "log in at ..." is about the state it came with.
	if st.State != old.State && !fresh {
		t.st.Msg = ""
	}
	return tsAct{
		send: true,
		// A userspace tailnet connection outlives "tailscale down", so drop it and dial again.
		closeLink: st.State != "running" && via == "tailscale" && connected,
		dial:      st.State == "running" && old.State != "running" && !connected,
	}
}

// OnDone takes the message of a finished up/down.
func (t *tsTracker) OnDone(msg string) tsAct {
	t.busy = false
	t.st.Msg = msg
	t.msgFresh = true
	return tsAct{send: true, poll: t.Poll()}
}
