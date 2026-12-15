package main

import "encoding/json"

// relay holds the link state between the QML UI and the bridge; one goroutine owns it.
type relay struct {
	toUI     func(string)
	toBridge func(string) bool // false when there is no bridge connection
	onSync   func()            // adds the lines only main knows (pencap, ts) to a replay
	onLocal  func(string) bool // true when main handled this message type itself (ts_up, ts_down)

	frontend bool // false after the last UI unloaded; AppLoad then gets no writes
	link     string
	linkMsg  string
	via      string // "usb" or "tailscale" while connected
	openAddr string
	sessions string // last raw sessions line, replayed to a new frontend
}

func (r *relay) linkLine() string {
	via := ""
	if r.link != "offline" {
		via = r.via
	}
	return encode(map[string]string{"t": "link", "state": r.link, "msg": r.linkMsg, "via": via})
}

func newRelay(toUI func(string), toBridge func(string) bool) *relay {
	return &relay{toUI: toUI, toBridge: toBridge, link: "connecting", frontend: true}
}

// UI writes one line to the frontend, if there is one.
func (r *relay) UI(s string) {
	if r.frontend {
		r.toUI(s)
	}
}

func msgType(line string) string {
	var m struct {
		T string `json:"t"`
	}
	if json.Unmarshal([]byte(line), &m) != nil {
		return ""
	}
	return m.T
}

func encode(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func (r *relay) setLink(state, msg string) {
	if state == r.link && msg == r.linkMsg {
		return
	}
	r.link, r.linkMsg = state, msg
	r.UI(r.linkLine())
}

// FromUI handles a type-1 message from QML.
func (r *relay) FromUI(body string) {
	var m struct {
		T    string `json:"t"`
		Addr string `json:"addr"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		logf("bad message from UI: %v", err)
		return
	}
	// Any other message also proves a frontend, so a lost sync cannot leave a reopened UI without data.
	if !r.frontend && m.T != "sync" && m.T != "close" && m.T != "" {
		r.NewFrontend()
	}
	switch m.T {
	case "open":
		if m.Addr == "" {
			return
		}
		r.openAddr = m.Addr
		r.toBridge(encode(map[string]string{"t": "open", "addr": m.Addr}))
	case "close":
		r.openAddr = ""
		r.toBridge(encode(map[string]string{"t": "close"}))
	case "sync":
		// A new Dash has no open page; after a hot reload the page of the old Dash is still set.
		r.closePage()
		// AppLoad does not always send NEW_COORDINATOR on the first frontend, so the UI asks.
		r.NewFrontend()
	case "":
		logf("UI message without a type")
	default:
		if r.onLocal != nil && r.onLocal(m.T) {
			return
		}
		// ink, send and later types go to the bridge unchanged.
		if !r.toBridge(body) {
			e := map[string]string{"t": "error", "msg": "not connected to the bridge"}
			if m.ID != "" {
				e["addr"], e["id"] = m.Addr, m.ID
			}
			r.UI(encode(e))
		}
	}
}

// FromBridge handles one line from the bridge.
func (r *relay) FromBridge(line string) {
	switch msgType(line) {
	case "hello_ok":
		r.setLink("online", "")
		if r.openAddr != "" {
			r.toBridge(encode(map[string]string{"t": "open", "addr": r.openAddr}))
		}
	case "sessions":
		r.sessions = line
	case "pong":
		return
	case "":
		logf("bad line from bridge: %.80q", line)
		return
	}
	r.UI(line)
}

func (r *relay) Connecting(msg string) { r.setLink("connecting", msg) }
func (r *relay) Offline(msg string)    { r.setLink("offline", msg) }

// NewFrontend replays the current state to a UI that just loaded.
func (r *relay) NewFrontend() {
	r.frontend = true
	r.toUI(r.linkLine())
	if r.sessions != "" {
		r.toUI(r.sessions)
	}
	if r.onSync != nil {
		r.onSync()
	}
}

func (r *relay) closePage() {
	if r.openAddr != "" {
		r.openAddr = ""
		r.toBridge(encode(map[string]string{"t": "close"}))
	}
}

// NoFrontends stops screen refreshes and UI writes when the last UI unloads.
func (r *relay) NoFrontends() {
	r.closePage()
	r.frontend = false
}
