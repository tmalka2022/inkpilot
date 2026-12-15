package main

import (
	"errors"
	"strings"
	"testing"
)

func TestLoginURL(t *testing.T) {
	got := loginURL.FindString("To authenticate, visit:\n\n\thttps://login.tailscale.com/a/abc123\n")
	if got != "https://login.tailscale.com/a/abc123" {
		t.Fatalf("got %q", got)
	}
}

// The field set of "tailscale status --json --peers=false" from 1.106.5; names, keys and addresses are made up.
const tsSampleRunning = `{
  "Version": "1.106.5-t051131ddb-g0123456789",
  "TUN": false,
  "BackendState": "Running",
  "HaveNodeKey": true,
  "AuthURL": "",
  "TailscaleIPs": ["100.64.0.7", "fd7a:115c:a1e0::1234:5678"],
  "Self": {
    "ID": "nABCDEF1CNTRL",
    "NodeID": 1234567890,
    "PublicKey": "nodekey:0000000000000000000000000000000000000000000000000000000000000000",
    "HostName": "remarkable",
    "DNSName": "remarkable.tail0000.ts.net.",
    "OS": "linux",
    "UserID": 1111,
    "TailscaleIPs": ["100.64.0.7", "fd7a:115c:a1e0::1234:5678"],
    "AllowedIPs": ["100.64.0.7/32", "fd7a:115c:a1e0::1234:5678/128"],
    "Addrs": ["192.168.1.20:41641"],
    "CurAddr": "",
    "Relay": "fra",
    "PeerRelay": "",
    "RxBytes": 0,
    "TxBytes": 0,
    "Created": "2026-12-14T10:00:00Z",
    "LastWrite": "0001-01-01T00:00:00Z",
    "LastSeen": "0001-01-01T00:00:00Z",
    "LastHandshake": "0001-01-01T00:00:00Z",
    "Online": true,
    "ExitNode": false,
    "ExitNodeOption": false,
    "Active": false,
    "PeerAPIURL": ["http://100.64.0.7:40000", "http://[fd7a:115c:a1e0::1234:5678]:40000"],
    "TaildropTarget": 0,
    "NoFileSharingReason": "",
    "Capabilities": ["https://tailscale.com/cap/ssh"],
    "CapMap": {"https://tailscale.com/cap/ssh": null},
    "InNetworkMap": true,
    "InMagicSock": false,
    "InEngine": false,
    "KeyExpiry": "2027-06-12T10:00:00Z"
  },
  "Health": [],
  "MagicDNSSuffix": "tail0000.ts.net",
  "CurrentTailnet": {"Name": "example.com", "MagicDNSSuffix": "tail0000.ts.net", "MagicDNSEnabled": true},
  "CertDomains": ["remarkable.tail0000.ts.net"],
  "ExtraRecords": null,
  "Peer": null,
  "User": {"1111": {"ID": 1111, "LoginName": "user@example.com", "DisplayName": "User"}},
  "ClientVersion": {"RunningLatest": true}
}`

const tsSampleStopped = `{
  "Version": "1.106.5-t051131ddb-g0123456789",
  "TUN": false,
  "BackendState": "Stopped",
  "HaveNodeKey": true,
  "AuthURL": "",
  "TailscaleIPs": ["100.64.0.7", "fd7a:115c:a1e0::1234:5678"],
  "Self": {
    "ID": "nABCDEF1CNTRL",
    "HostName": "remarkable",
    "TailscaleIPs": ["fd7a:115c:a1e0::1234:5678", "100.64.0.7"],
    "Online": false
  },
  "Health": ["Tailscale is stopped."],
  "Peer": null
}`

const tsSampleNeedsLogin = `{
  "Version": "1.106.5-t051131ddb-g0123456789",
  "TUN": false,
  "BackendState": "NeedsLogin",
  "HaveNodeKey": false,
  "AuthURL": "https://login.tailscale.com/a/1a2b3c4d5e6f",
  "TailscaleIPs": null,
  "Self": {
    "ID": "",
    "HostName": "remarkable",
    "TailscaleIPs": null,
    "Online": false
  },
  "Health": ["You are logged out."],
  "Peer": null
}`

func TestParseTSStatus(t *testing.T) {
	cases := []struct {
		name, in string
		want     tsState
		ok       bool
	}{
		{"running", tsSampleRunning, tsState{T: "ts", State: "running", IP: "100.64.0.7"}, true},
		{"stopped, IPv6 listed first", tsSampleStopped, tsState{T: "ts", State: "stopped", IP: "100.64.0.7"}, true},
		{"needs login", tsSampleNeedsLogin, tsState{T: "ts", State: "needs-login", Login: "https://login.tailscale.com/a/1a2b3c4d5e6f"}, true},
		{"machine auth", `{"BackendState":"NeedsMachineAuth","Self":null}`, tsState{T: "ts", State: "needs-login"}, true},
		{"starting", `{"BackendState":"Starting"}`, tsState{T: "ts", State: "starting"}, true},
		{"no state yet", `{"BackendState":"NoState"}`, tsState{T: "ts", State: "starting"}, true},
		{"only IPv6", `{"BackendState":"Running","Self":{"TailscaleIPs":["fd7a:115c:a1e0::1"]}}`, tsState{T: "ts", State: "running"}, true},
		{"empty", ``, tsState{T: "ts"}, false},
		{"cut short", tsSampleRunning[:200], tsState{T: "ts"}, false},
		{"not a status", `{"error":"x"}`, tsState{T: "ts"}, false},
	}
	for _, c := range cases {
		got, ok := parseTSStatus([]byte(c.in))
		if got != c.want || ok != c.ok {
			t.Errorf("%s: got %+v %v, want %+v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestTSMsg(t *testing.T) {
	failed := errors.New("exit status 1")
	cases := []struct {
		name, out string
		err       error
		want      string
	}{
		{"ok", "", nil, ""},
		{"ok with noise", "Some peers are advertising routes\n", nil, ""},
		{"login", "\nTo authenticate, visit:\n\n\thttps://login.tailscale.com/a/abc123\n\n", failed, "log in at https://login.tailscale.com/a/abc123"},
		{"no daemon", "failed to connect to local tailscaled; it doesn't appear to be running (sudo systemctl start tailscaled ?)\n", failed, "Tailscale daemon is not running"},
		{"other", "  timeout waiting for Tailscale service to enter a Running state\n", failed, "timeout waiting for Tailscale service to enter a Running state"},
		{"long", strings.Repeat("x", 500), failed, strings.Repeat("x", 160)},
		{"no output", "", failed, "exit status 1"},
	}
	for _, c := range cases {
		if got := tsMsg([]byte(c.out), c.err); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestTSTrackerStatus(t *testing.T) {
	var tr tsTracker
	running := tsState{T: "ts", State: "running", IP: "100.64.0.7"}
	stopped := tsState{T: "ts", State: "stopped", IP: "100.64.0.7"}

	// Running at the start with no link: tell the UI, and dial at once.
	if a := tr.OnStatus(running, true, "", false); a != (tsAct{send: true, dial: true}) {
		t.Fatalf("first status = %+v", a)
	}
	if a := tr.OnStatus(running, true, "tailscale", true); a != (tsAct{}) {
		t.Fatalf("same status = %+v", a)
	}
	// A slow or unreadable status keeps the state and the tailnet link.
	if a := tr.OnStatus(tsState{T: "ts"}, false, "tailscale", true); a != (tsAct{}) || tr.st.State != "running" {
		t.Fatalf("status without an answer = %+v, state %q", a, tr.st.State)
	}
	// Stopped closes only a tailnet link.
	if a := tr.OnStatus(stopped, true, "usb", true); a != (tsAct{send: true}) {
		t.Fatalf("stop on USB = %+v", a)
	}
	tr.st = running
	if a := tr.OnStatus(stopped, true, "tailscale", true); a != (tsAct{send: true, closeLink: true}) {
		t.Fatalf("stop on the tailnet = %+v", a)
	}
	// Back to running with a link up: no dial.
	if a := tr.OnStatus(running, true, "usb", true); a != (tsAct{send: true}) {
		t.Fatalf("running with a link = %+v", a)
	}
	if got, want := tr.Line(), `{"t":"ts","state":"running","ip":"100.64.0.7","busy":false}`; got != want {
		t.Fatalf("line = %s, want %s", got, want)
	}
}

func TestTSTrackerMessage(t *testing.T) {
	var tr tsTracker
	stopped := tsState{T: "ts", State: "stopped"}
	login := tsState{T: "ts", State: "needs-login", Login: "https://login.tailscale.com/a/abc"}
	running := tsState{T: "ts", State: "running", IP: "100.64.0.7"}
	status := func(st tsState) tsAct {
		t.Helper()
		if !tr.Poll() {
			t.Fatal("a poll runs already")
		}
		return tr.OnStatus(st, true, "", true)
	}
	status(stopped)

	if !tr.Start() || tr.Start() {
		t.Fatal("Start must succeed once while idle")
	}
	if !strings.Contains(tr.Line(), `"busy":true`) {
		t.Fatalf("line = %s", tr.Line())
	}
	if a := tr.OnDone("log in at https://login.tailscale.com/a/abc"); a != (tsAct{send: true, poll: true}) {
		t.Fatalf("done = %+v", a)
	}
	// The status that follows the command brings the state of the message, so the message stays.
	if a := tr.OnStatus(login, true, "", true); !a.send || tr.st.Msg == "" {
		t.Fatalf("message lost at once: %+v %q", a, tr.st.Msg)
	}
	status(login)
	if tr.st.Msg == "" {
		t.Fatal("message lost without a state change")
	}
	// The login is complete: the old message goes.
	if a := status(running); !a.send || tr.st.Msg != "" {
		t.Fatalf("old message kept: %+v %q", a, tr.st.Msg)
	}
	// A new command clears the message of the last one.
	tr.OnDone("x")
	tr.OnStatus(running, true, "", true)
	if !tr.Start() || tr.st.Msg != "" {
		t.Fatalf("message after Start = %q", tr.st.Msg)
	}
}

func TestTSTrackerDropsAStatusFromBeforeTheCommandEnded(t *testing.T) {
	var tr tsTracker
	stopped := tsState{T: "ts", State: "stopped"}
	if !tr.Poll() {
		t.Fatal("first poll refused")
	}
	tr.OnStatus(stopped, true, "", true)

	tr.Start()
	if !tr.Poll() || tr.Poll() {
		t.Fatal("one status command at a time")
	}
	if a := tr.OnDone("log in at u"); a != (tsAct{send: true}) {
		t.Fatalf("done during a poll = %+v", a)
	}
	// This result is from before the command ended: poll again and keep the state.
	if a := tr.OnStatus(tsState{T: "ts", State: "starting"}, true, "", true); a != (tsAct{poll: true}) || tr.st.State != "stopped" {
		t.Fatalf("old status = %+v, state %q", a, tr.st.State)
	}
	tr.OnStatus(tsState{T: "ts", State: "needs-login"}, true, "", true)
	if tr.st.Msg != "log in at u" || tr.st.State != "needs-login" {
		t.Fatalf("state %q msg %q", tr.st.State, tr.st.Msg)
	}
	if !tr.Poll() {
		t.Fatal("the tracker stopped polling")
	}
}

func TestUpArgsShields(t *testing.T) {
	if got := strings.Join(upArgs(false), " "); !strings.HasSuffix(got, "--shields-up=true") {
		t.Fatalf("default must block inbound: %s", got)
	}
	if got := strings.Join(upArgs(true), " "); !strings.HasSuffix(got, "--shields-up=false") {
		t.Fatalf("shields=off must allow inbound: %s", got)
	}
}
