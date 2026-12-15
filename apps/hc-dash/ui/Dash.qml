pragma ComponentBehavior: Bound
import QtQuick 2.15
import net.asivery.AppLoad 1.0
import net.asivery.ApploadUtils

Rectangle {
    id: root
    anchors.fill: parent
    color: "white"

    property bool landscape: false
    readonly property int cols: landscape ? 4 : 3
    readonly property int rowsPerPage: landscape ? 4 : 6
    readonly property int margin: 24
    // The bound cols and rowsPerPage may update after this handler, so rebuild later.
    onLandscapeChanged: Qt.callLater(relayout)
    function relayout() {
        const first = (pages[page] || []).find(r => !r.hdr)
        pages = buildPages(sessions)
        const p = first ? pages.findIndex(pg => pg.some(r => !r.hdr && r.addr === first.addr)) : 0
        page = Math.max(0, Math.min(p, pageCount - 1))
        syncPage()
    }
    property string link: "connecting"
    property string linkMsg: ""
    property string lastError: ""
    property bool coreUp: true
    property string coreMsg: ""
    property string screenErr: ""
    property var sessions: []
    property string sessionsKey: ""
    property var pages: [[]]
    property int page: 0
    readonly property int pageCount: pages.length
    property string openAddr: ""
    property string screenText: ""
    property string screenRaw: ""
    // Terminals are often much wider than the tablet: shrink box-drawing runs to fit one line.
    readonly property var glyphMap: ({"\u203b": "*", "\u23f5": ">", "\u23fa": "\u25cf", "\u23f1": "t", "\u23bf": "\u2514", "\u23f8": "||", "\u23f9": "\u25a0"})
    function fitScreen(text) {
        const avail = flick.width - 4
        const wBox = Math.max(1, monoMetrics.advanceWidth("\u2500"))
        const wCh = Math.max(1, monoMetrics.advanceWidth("M"))
        const boxRun = /[\u2500-\u257F]{4,}/g
        return text.split("\n").map(l => {
            let line = l.replace(/\s+$/, "").replace(/[\u203b\u23f5\u23fa\u23f1\u23bf\u23f8\u23f9]/g, c => glyphMap[c])
            const runs = line.match(boxRun)
            if (!runs) return line
            const nBox = runs.reduce((a, r) => a + r.length, 0)
            const nOther = line.length - nBox
            const fit = Math.floor((avail - nOther * wCh) / wBox)
            if (nBox <= fit) return line
            const ratio = Math.max(0, fit) / nBox
            return line.replace(boxRun, r => r.charAt(0).repeat(Math.max(2, Math.floor(r.length * ratio))))
        }).join("\n")
    }
    FontLoader { id: monoFont; source: "../fonts/DejaVuSansMono.ttf" }
    FontMetrics { id: monoMetrics; font.family: monoFont.name; font.pixelSize: 24 }
    readonly property var openSession: findSession(openAddr)

    signal close
    signal reloadRequested
    function unloading() { console.log("HCDASH unloading") }

    function send(obj) { appload.sendMessage(1, JSON.stringify(obj)) }

    function findSession(addr) {
        for (let i = 0; i < sessions.length; i++)
            if (sessions[i].addr === addr) return sessions[i]
        return null
    }

    function norm(s) {
        return {
            addr: String(s.addr || ""), where: String(s.where || s.addr || ""),
            agent: String(s.agent || ""), status: String(s.status || ""),
            turn: s.turn === undefined || s.turn === null ? "" : String(s.turn),
            machine: String(s.machine || ""), kind: String(s.kind || ""), msg: String(s.msg || "")
        }
    }

    // A ListModel needs the same roles in each row, so a section header is a row too.
    readonly property var blankRow: ({ hdr: false, grp: 2, title: "", addr: "", where: "", agent: "", status: "", turn: "", machine: "", kind: "", msg: "" })
    readonly property var sectionNames: ["Needs you", "Running", "Idle"]
    function sectionOf(status) { return status === "blocked" || status === "error" ? 0 : status === "working" ? 1 : 2 }

    // A page holds rowsPerPage card rows; a header starts each section and each page that a section continues on.
    function buildPages(items) {
        const groups = [[], [], []]
        for (let i = 0; i < items.length; i++) groups[sectionOf(items[i].status)].push(items[i])
        const out = [[]]
        let rows = 0
        for (let g = 0; g < groups.length; g++) {
            const list = groups[g]
            for (let i = 0; i < list.length; i += cols) {
                if (rows === rowsPerPage) { out.push([]); rows = 0 }
                const pg = out[out.length - 1]
                if (i === 0 || rows === 0) pg.push(Object.assign({}, blankRow, { hdr: true, grp: g, title: `${sectionNames[g]} (${list.length})` }))
                // msg changes often while an agent works, so a row that does not show it must not carry it.
                for (let j = i; j < i + cols && j < list.length; j++) pg.push(Object.assign({}, blankRow, list[j], { grp: g }, g === 0 ? null : { kind: "", msg: "" }))
                rows += 1
            }
        }
        return out
    }

    // Update only the rows that changed so e-ink redraws as little as possible.
    function syncPage() {
        const rows = pages[page] || []
        const keys = Object.keys(blankRow)
        for (let i = 0; i < rows.length; i++) {
            if (i >= pageModel.count) { pageModel.append(rows[i]); continue }
            const cur = pageModel.get(i)
            const r = rows[i]
            if (keys.some(k => cur[k] !== r[k])) pageModel.set(i, r)
        }
        if (pageModel.count > rows.length) pageModel.remove(rows.length, pageModel.count - rows.length)
    }

    function setPage(p) {
        p = Math.max(0, Math.min(p, pageCount - 1))
        if (p === page) return
        page = p
        syncPage()
    }

    function openSessionPage(addr) {
        console.log(`HCDASH open ${addr}`)
        resetPad()
        ctrlCArmed = false
        ctrlCTimer.stop()
        screenText = ""
        screenRaw = ""
        screenErr = ""
        openAddr = addr
        send({ t: "open", addr: addr })
    }

    function closeSessionPage() {
        if (openAddr === "") return
        console.log(`HCDASH close ${openAddr}`)
        resetPad()
        padMode = "text"
        openAddr = ""
        screenText = ""
        screenRaw = ""
        screenErr = ""
        send({ t: "close" })
    }

    // Write pad. padState: pad, transcribing (or uploading a drawing), transcript, sending, sent, error.
    property string padState: "pad"
    property string padMsg: ""
    property string inkId: ""
    property string inkAddr: ""
    property string transcript: ""
    // padMode: text (transcribe the handwriting) or drawing (send the ink as a PNG path).
    property string padMode: "text"
    property string preparedPath: ""
    property int inkSeq: 0
    property int strokeCount: 0
    property bool redoInk: false
    property var strokes: []
    property var segs: []

    function clearInk() {
        inkTimer.stop()
        for (let i = 0; i < segs.length; i++) segs[i].destroy()
        segs = []
        strokes = []
        strokeCount = 0
    }

    function resetPad() {
        clearInk()
        penIdle.stop()
        penBusy = false
        pendingScreen = null
        sentTimer.stop()
        forgetInk()
    }

    // Drops the transcription in hand; the strokes stay on the pad.
    function forgetInk() {
        watchdog.stop()
        redoInk = false
        padState = "pad"
        padMsg = ""
        inkId = ""
        inkAddr = ""
        transcript = ""
        preparedPath = ""
    }

    function togglePadMode() {
        if (padState !== "pad") return
        inkTimer.stop()
        redoInk = false
        padMode = padMode === "text" ? "drawing" : "text"
        console.log(`HCDASH pad mode ${padMode}`)
    }

    function addSeg(x0, y0, x1, y1) {
        const dx = x1 - x0, dy = y1 - y0
        const s = segComp.createObject(inkLayer, {
            x: x0, y: y0 - 1.5, width: Math.sqrt(dx * dx + dy * dy) + 1,
            rotation: Math.atan2(dy, dx) * 180 / Math.PI
        })
        segs.push(s)
    }

    function penDown(x, y) {
        // The bridge may have put the file already, so a stroke never drops an upload.
        if (padState === "transcribing" && padMode === "drawing") return
        // More writing: drop this transcription; the next ink makes the bridge cancel it.
        if (padState === "transcribing") forgetInk()
        if (padState !== "pad") return
        inkTimer.stop()
        penBusy = true
        penIdle.stop()
        strokes.push([Math.round(x), Math.round(y)])
        strokeCount = strokes.length
    }

    // The backend streams the Wacom digitizer, so a palm on the glass cannot ink.
    property bool penStream: false
    property bool penInStroke: false
    // xochitl turns a palm touch into a mouse click, so a write also needs a pen-down from this stream on the same button.
    readonly property int penTapMs: 500
    readonly property string penHintMsg: "Tap Send and the keys with the pen"
    property string penOn: ""
    property double penOnT: 0
    property string clickOn: ""
    property double clickOnT: 0
    function writeBtnAt(x, y) {
        const sp = sendBtn.mapFromItem(null, x, y)
        if (sendBtn.visible && sp.x >= 0 && sp.y >= 0 && sp.x <= sendBtn.width && sp.y <= sendBtn.height) return "send"
        if (!keyBar.visible) return ""
        const kp = keyRow.mapFromItem(null, x, y)
        const b = keyRow.childAt(kp.x, kp.y)
        return b && b.modelData ? `key:${b.modelData.k}` : ""
    }
    function penConfirmed(name) {
        if (!penStream) return true
        const now = Date.now()
        if (penOn === name && now - penOnT <= penTapMs) { penOn = ""; return true }
        clickOn = name
        clickOnT = now
        penHint.restart()
        return false
    }
    // The click and its pen contact come on two paths, so either can be first.
    function penLate() {
        if (penOn === "" || penOn !== clickOn || penOnT - clickOnT > penTapMs) return
        clickOn = ""
        if (penOn === "send") sendTranscript()
        else pressKey(penOn.slice(4))
    }
    function penTap(x, y) {
        penOn = writeBtnAt(x, y)
        penOnT = Date.now()
        penLate()
        clickOn = ""
    }
    // The click comes when the pen lifts, so the window runs from the last sample of the contact, not from the pen-down.
    function penStay(up) {
        if (penOn === "") return
        penOnT = Date.now()
        if (up) penLate()
    }
    Timer {
        id: penHint
        interval: root.penTapMs
        onTriggered: {
            if (root.clickOn === "") return
            root.clickOn = ""
            if ((root.padState === "pad" || root.padState === "transcript") && root.padMsg === "") root.padMsg = root.penHintMsg
        }
    }
    function onPen(pts) {
        const ok = openAddr !== "" && !padMin && (padState === "pad" || padState === "transcribing")
        for (let i = 0; i < pts.length; i++) {
            const k = pts[i][0]
            if (k === 0) penTap(pts[i][1], pts[i][2])
            else penStay(k === 2)
            const p = inkLayer.mapFromItem(null, pts[i][1], pts[i][2])
            const inside = p.x >= 0 && p.y >= 0 && p.x <= inkLayer.width && p.y <= inkLayer.height
            const cx = Math.max(0, Math.min(p.x, inkLayer.width)), cy = Math.max(0, Math.min(p.y, inkLayer.height))
            if (k === 0) {
                penInStroke = ok && inside
                if (penInStroke) penDown(cx, cy)
            } else if (k === 1) {
                if (penInStroke && ok) penMove(cx, cy)
            } else if (penInStroke) {
                penInStroke = false
                penUp()
            }
        }
    }
    property var ts: ({ state: "", ip: "", busy: false, msg: "" })
    property string linkVia: ""
    property bool tsArmed: false
    Timer { id: tsArmTimer; interval: 3000; onTriggered: root.tsArmed = false }
    function tsLabel() {
        if (ts.busy) return "Tailscale: working…"
        switch (ts.state) {
        case "running": return "Tailscale on"
        case "stopped": return "Tailscale off"
        case "needs-login": return "Tailscale: login needed"
        case "starting": return "Tailscale starting…"
        case "off": return "Tailscale daemon stopped"
        default: return ""
        }
    }
    function tsToggle() {
        const up = ts.state !== "running"
        // Going down while the link uses the tailnet cuts this app off, so ask for a second tap.
        if (!up && linkVia === "tailscale" && !tsArmed) { tsArmed = true; tsArmTimer.restart(); return }
        tsArmed = false
        console.log(`HCDASH tailscale ${up ? "up" : "down"}`)
        appload.sendMessage(1, JSON.stringify({ t: up ? "ts_up" : "ts_down" }))
    }
    property bool showKeys: false
    // A hidden pad gives the terminal the full page; a transcript or error shows it again.
    property bool padMin: false
    onPadStateChanged: if (padState === "transcript" || padState === "error") padMin = false
    property bool ctrlCArmed: false
    Timer { id: ctrlCTimer; interval: 2000; onTriggered: root.ctrlCArmed = false }
    function pressKey(k) {
        if (openAddr === "" || !penConfirmed(`key:${k}`)) return
        // Ctrl+C interrupts the agent, so it needs a second tap within 2 s.
        if (k === "ctrl+c" && !ctrlCArmed) { ctrlCArmed = true; ctrlCTimer.restart(); return }
        ctrlCArmed = false
        ctrlCTimer.stop()
        console.log(`HCDASH key ${k} addr=${openAddr}`)
        send({ t: "key", addr: openAddr, key: k })
        flick.follow = true
    }
    property bool penBusy: false
    property var pendingScreen: null
    function applyScreen(text) {
        screenRaw = text
        const t = fitScreen(text)
        if (t !== screenText) screenText = t
    }
    // The bridge sends a screen only when it changes, so a new width must refit the last one.
    function refitScreen() {
        if (screenRaw === "") return
        if (penBusy) { if (pendingScreen === null) pendingScreen = screenRaw }
        else applyScreen(screenRaw)
    }
    Timer {
        id: penIdle; interval: 1500
        onTriggered: {
            root.penBusy = false
            if (root.pendingScreen !== null) { const t = root.pendingScreen; root.pendingScreen = null; root.applyScreen(t) }
        }
    }
    function penMove(x, y) {
        if (padState !== "pad" || strokes.length === 0) return
        const s = strokes[strokes.length - 1]
        const px = s[s.length - 2], py = s[s.length - 1]
        x = Math.round(x); y = Math.round(y)
        if ((x - px) * (x - px) + (y - py) * (y - py) < 25) return
        s.push(x, y)
        addSeg(px, py, x, y)
    }

    function penUp() {
        // This runs before the state check: a state change in mid-stroke must not hold screen updates forever.
        if (penBusy) penIdle.restart()
        if (padState !== "pad" || strokes.length === 0) return
        const s = strokes[strokes.length - 1]
        if (s.length === 2) addSeg(s[0] - 1, s[1], s[0] + 2, s[1])
        if (padMode === "text") inkTimer.restart()
    }

    // AppLoad's socket drops a record over its 180 KB send buffer, so thin the ink to stay below that.
    readonly property int inkMaxBytes: 150000
    function thinStroke(s, d2) {
        const out = [s[0], s[1]]
        for (let i = 2; i + 1 < s.length; i += 2) {
            const dx = s[i] - out[out.length - 2], dy = s[i + 1] - out[out.length - 1]
            if (dx * dx + dy * dy >= d2 || i + 2 >= s.length) out.push(s[i], s[i + 1])
        }
        return out
    }
    function inkBody() {
        const steps = [0, 16, 36, 64, 100, 144]
        for (let k = 0; k < steps.length; k++) {
            const st = steps[k] === 0 ? strokes : strokes.map(s => thinStroke(s, steps[k]))
            const body = JSON.stringify({ t: "ink", addr: inkAddr, id: inkId, strokes: st, mode: padMode })
            if (body.length <= inkMaxBytes) return body
        }
        return ""
    }

    function transcribe() {
        if (padState !== "pad" || strokes.length === 0 || openAddr === "") return
        inkTimer.stop()
        inkSeq += 1
        inkId = `${inkSeq}-${Date.now()}`
        inkAddr = openAddr
        let pts = 0
        for (let i = 0; i < strokes.length; i++) pts += strokes[i].length / 2
        const body = inkBody()
        console.log(`HCDASH ink strokes=${strokes.length} points=${pts} bytes=${body.length} id=${inkId}`)
        padState = "transcribing"
        if (body === "") { padFailed(padMode === "drawing" ? "too much ink: draw less and prepare again" : "too much ink: write less and transcribe again"); return }
        padMsg = padMode === "drawing" ? "Uploading sketch..." : "Transcribing..."
        watchdog.restart()
        appload.sendMessage(1, body)
    }

    function sendTranscript() {
        if (padState !== "transcript" || transcript === "" || !forPad({ addr: inkAddr, id: inkId }) || !penConfirmed("send")) return
        console.log(`HCDASH send id=${inkId} chars=${transcript.length}`)
        padState = "sending"
        padMsg = "Sending..."
        watchdog.restart()
        send({ t: "send", addr: inkAddr, id: inkId, text: transcript })
    }

    function padFailed(msg) {
        watchdog.stop()
        if (padState === "transcribing") {
            padState = "error"
            padMsg = msg
        } else if (padState === "sending") {
            padState = "transcript"
            padMsg = `Send failed: ${msg}`
        }
    }

    // The outcome of the send is unknown: never offer Send again for this transcript.
    function sendUnknown(msg) {
        watchdog.stop()
        if (padState !== "sending") return
        padState = "error"
        padMsg = `${msg}. The text may have been sent: check the terminal.`
    }

    function forPad(m) { return inkId !== "" && m.id === inkId && m.addr === inkAddr && inkAddr === openAddr }

    Timer { id: inkTimer; interval: 4000; onTriggered: root.transcribe() }
    Timer { id: sentTimer; interval: 2000; onTriggered: root.resetPad() }
    Timer {
        id: watchdog
        // The bridge gives up on terminal.send after 90 s; its answer must come first.
        interval: 100000
        onTriggered: {
            console.log(`HCDASH pad timeout in ${root.padState}`)
            if (root.padState === "sending") root.sendUnknown("No answer from the bridge")
            else root.padFailed("no answer from the bridge")
        }
    }
    Component {
        id: segComp
        Rectangle { color: "black"; height: 3; transformOrigin: Item.Left }
    }

    function handle(m) {
        switch (m.t) {
        case "reload":
            console.log("HCDASH reload")
            reloadRequested()
            return
        case "ts":
            ts = m
            if (m.msg) console.log(`HCDASH tailscale ${m.state} ${m.msg}`)
            break
        case "core":
            if ((m.up !== false) !== coreUp) console.log(`HCDASH core up=${m.up} ${m.msg || ""}`)
            coreUp = m.up !== false
            coreMsg = String(m.msg || "")
            break
        case "link":
            if (m.state !== link) console.log(`HCDASH link ${m.state} ${m.msg || ""}`)
            linkVia = m.via || ""
            link = m.state
            linkMsg = m.msg || ""
            if (m.state !== "online") {
                if (padState === "transcribing") padFailed("lost the link to the bridge")
                else if (padState === "sending") sendUnknown("Lost the link to the bridge")
                else if (padState === "transcript") {
                    // The bridge keeps a transcript for one connection only, so this one can no longer be sent.
                    forgetInk()
                    // A drawing is never put again without a tap on Prepare.
                    padMsg = padMode === "drawing" ? "Link was reset: tap Prepare again" : "Link was reset: tap Transcribe again"
                    redoInk = padMode === "text"
                }
            }
            break
        case "hello_ok":
            lastError = ""
            if (redoInk && padMode === "text" && padState === "pad" && strokes.length > 0 && !penBusy) transcribe()
            redoInk = false
            break
        case "sessions": {
            const items = (m.items || []).map(norm)
            const key = JSON.stringify(items)
            if (key === sessionsKey) return
            sessionsKey = key
            sessions = items
            pages = buildPages(items)
            if (page > pageCount - 1) page = pageCount - 1
            syncPage()
            break
        }
        case "screen":
            if (m.addr !== openAddr) break
            screenErr = ""
            // A terminal relayout blocks the GUI thread, so hold it while the pen writes.
            if (penBusy) { pendingScreen = String(m.text || ""); break }
            applyScreen(String(m.text || ""))
            break
        case "busy":
            if (forPad(m) && (padState === "transcribing" || padState === "sending")) padMsg = m.what === "sending" ? "Sending..." : m.what === "uploading" ? "Uploading sketch..." : "Transcribing..."
            break
        case "transcript":
            if (!forPad(m) || padState !== "transcribing") return
            watchdog.stop()
            console.log(`HCDASH transcript id=${m.id} chars=${String(m.text || "").length}`)
            if ((m.mode === "drawing") !== (padMode === "drawing")) { padFailed("the bridge answered in the wrong mode"); return }
            if (padMode === "drawing" && String(m.path || "") === "") { padFailed("the bridge gave no file path"); return }
            if (String(m.text || "").trim() === "") { padFailed("no text found in the handwriting"); return }
            transcript = String(m.text)
            preparedPath = padMode === "drawing" ? String(m.path) : ""
            padState = "transcript"
            padMsg = ""
            break
        case "pencap":
            // A source switch mid-stroke loses its pen-up, which would hold screen updates forever.
            if ((m.ok === true) !== penStream) {
                penInStroke = false
                if (penBusy && !penIdle.running) penUp()
            }
            penStream = m.ok === true
            console.log(`HCDASH pencap ${penStream}`)
            break
        case "pen":
            if (penStream) onPen(m.s || [])
            break
        case "keyed":
            if (m.addr !== openAddr) break
            console.log(`HCDASH keyed ${m.key} ok=${m.ok} ${m.msg || ""}`)
            if (!m.ok && padState === "pad") padMsg = `Key ${m.key}: ${m.msg || "failed"}`
            else if (m.ok && padState === "pad" && (padMsg.startsWith("Key ") || padMsg === penHintMsg)) padMsg = ""
            break
        case "sent":
            if (!forPad(m) || padState !== "sending") return
            watchdog.stop()
            if (m.ok) {
                console.log(`HCDASH sent ok id=${m.id}`)
                padState = "sent"
                padMsg = "Sent"
                sentTimer.restart()
            } else if (m.retry === true) {
                console.log(`HCDASH sent failed id=${m.id}: ${m.msg}`)
                padState = "transcript"
                padMsg = `Send failed: ${m.msg || "error"}`
            } else {
                console.log(`HCDASH sent unknown id=${m.id}: ${m.msg}`)
                sendUnknown(`Send result unknown: ${m.msg || "no detail"}`)
            }
            break
        case "error":
            console.log(`HCDASH bridge error: ${m.msg}`)
            // A screen error is about the terminal view of the open page, never about the write pad.
            if (m.what === "screen") {
                if (m.addr === openAddr) screenErr = String(m.msg || "error")
                return
            }
            if (m.id !== undefined && m.id !== null && m.id !== "") {
                if (forPad(m)) padFailed(m.msg || "error")
                return
            }
            // An untagged error may fail a transcription, but never a send: that could offer Send for text already sent.
            if (padState === "transcribing") padFailed(m.msg || "error")
            else lastError = m.msg || "error"
            break
        }
    }

    AppLoad {
        id: appload
        applicationID: "hc-dash"
        Component.onCompleted: Qt.callLater(() => root.send({t: "sync"}))
        onMessageReceived: (type, contents) => {
            if (type !== 1) return
            let m
            try { m = JSON.parse(contents) } catch (e) {
                console.log(`HCDASH bad message: ${contents.slice(0, 80)}`)
                return
            }
            root.handle(m)
        }
    }

    ListModel { id: pageModel }

    component Btn: Rectangle {
        property alias label: btnText.text
        property alias family: btnText.font.family
        property alias pixelSize: btnText.font.pixelSize
        signal tapped
        width: Math.max(200, btnText.implicitWidth + 60)
        height: 104
        radius: 12
        border.width: 3
        border.color: enabled ? "black" : "#aaaaaa"
        Text { id: btnText; anchors.centerIn: parent; font.pixelSize: 34; font.bold: true; color: parent.enabled ? "black" : "#aaaaaa" }
        MouseArea { anchors.fill: parent; onClicked: parent.tapped() }
    }

    // The rotated root keeps mapFromItem(null, ...) correct for the raw portrait pen stream.
    Item {
        id: ui
        anchors.centerIn: parent
        width: root.landscape ? parent.height : parent.width
        height: root.landscape ? parent.width : parent.height
        rotation: root.landscape ? 90 : 0

        // Dashboard header
        Item {
            id: header
            anchors { top: parent.top; left: parent.left; right: parent.right; margins: root.margin }
            height: 110
            Text {
                anchors { left: parent.left; verticalCenter: parent.verticalCenter }
                text: "Agents"
                font.pixelSize: 64
                font.bold: true
            }
            Column {
                anchors { right: parent.right; verticalCenter: parent.verticalCenter }
                Text {
                    anchors.right: parent.right
                    text: root.link.toUpperCase() + (root.link === "online" && root.linkVia ? ` · ${root.linkVia === "usb" ? "USB" : "TAILSCALE"}` : "")
                    font.pixelSize: 34
                    font.bold: true
                }
                Text {
                    anchors.right: parent.right
                    text: `${root.sessions.length} session${root.sessions.length === 1 ? "" : "s"}`
                    font.pixelSize: 30
                }
            }
            // A fixed place, so a scripted tap can find it in both orientations.
            Btn {
                id: rotateBtn
                anchors { right: parent.right; rightMargin: 420; verticalCenter: parent.verticalCenter }
                width: 150; height: 80; pixelSize: 30
                label: "Rotate"
                // Landscape is for reading, so the terminal starts with the full screen.
                onTapped: { root.landscape = !root.landscape; root.padMin = root.landscape }
            }
            // Tailscale state and the connect/disconnect button.
            Row {
                id: tsRow
                anchors { left: parent.left; leftMargin: 280; verticalCenter: parent.verticalCenter }
                spacing: 20
                visible: root.ts.state !== "" && root.ts.state !== "missing"
                Btn {
                    width: 230; height: 80; pixelSize: 30
                    anchors.verticalCenter: parent.verticalCenter
                    enabled: !root.ts.busy && root.ts.state !== "off" && root.ts.state !== "starting"
                    label: root.tsArmed ? "Tap again" : root.ts.state === "running" ? "Disconnect" : "Connect"
                    border.width: root.tsArmed ? 6 : 3
                    onTapped: root.tsToggle()
                }
                Column {
                    anchors.verticalCenter: parent.verticalCenter
                    width: Math.min(400, rotateBtn.x - tsRow.x - 230 - 2 * tsRow.spacing)
                    Text { width: parent.width; text: root.tsLabel(); font.pixelSize: 30; font.bold: root.ts.state === "running"; elide: Text.ElideRight }
                    Text { width: parent.width; visible: !!(root.ts.msg || root.ts.ip); text: root.ts.msg || root.ts.ip || ""; font.pixelSize: 24; elide: Text.ElideMiddle }
                }
            }
            Rectangle { anchors { left: parent.left; right: parent.right; bottom: parent.bottom } height: 3; color: "black" }
            DisplayMethodArea { anchors.fill: parent; displayMethod: DisplayMethodArea.Fast }
        }

        Rectangle {
            id: banner
            anchors { top: header.bottom; left: parent.left; right: parent.right; margins: root.margin }
            height: visible ? 80 : 0
            visible: root.link !== "online" || !root.coreUp || root.lastError !== ""
            color: "black"
            Text {
                anchors { fill: parent; leftMargin: 20; rightMargin: 20 }
                verticalAlignment: Text.AlignVCenter
                elide: Text.ElideRight
                color: "white"
                font.pixelSize: 32
                font.bold: true
                textFormat: Text.PlainText
                text: root.link === "offline" ? `OFFLINE: ${root.linkMsg || "no link to the bridge"}. Data is old.`
                    : root.link === "connecting" ? `CONNECTING${root.linkMsg ? ": " + root.linkMsg : ""}`
                    : !root.coreUp ? `CORE DOWN: ${root.coreMsg || "herdr-core is not connected"}. Data is old.`
                    : `ERROR: ${root.lastError}`
            }
            DisplayMethodArea { anchors.fill: parent; displayMethod: DisplayMethodArea.Fast }
        }

        Item {
            id: gridArea
            anchors { top: banner.bottom; bottom: footer.top; left: parent.left; right: parent.right; margins: root.margin }
            readonly property int gap: 18
            readonly property int hdrH: 50
            readonly property real cellW: Math.floor((width - (root.cols - 1) * gap) / root.cols)
            // The fullest page has 3 section headers and rowsPerPage card rows.
            readonly property real cellH: Math.floor((height - 3 * (hdrH + gap) - (root.rowsPerPage - 1) * gap) / root.rowsPerPage)

            Text {
                anchors.centerIn: parent
                visible: pageModel.count === 0
                text: root.link === "online" ? "No agent sessions" : "No data yet"
                font.pixelSize: 44
            }

            Flow {
                width: parent.width
                spacing: gridArea.gap
                Repeater {
                    model: pageModel
                    delegate: Item {
                        id: cell
                        required property bool hdr
                        required property int grp
                        required property string title
                        required property string addr
                        required property string where
                        required property string agent
                        required property string status
                        required property string turn
                        required property string machine
                        required property string kind
                        required property string msg
                        readonly property bool needs: grp === 0
                        readonly property bool working: grp === 1
                        readonly property color ink: working ? "white" : "black"
                        width: hdr ? gridArea.width : gridArea.cellW
                        height: hdr ? gridArea.hdrH : gridArea.cellH

                        Item {
                            anchors.fill: parent
                            visible: cell.hdr
                            Text {
                                anchors { left: parent.left; verticalCenter: parent.verticalCenter }
                                text: cell.title
                                font.pixelSize: 34
                                font.bold: true
                            }
                            Rectangle { anchors { left: parent.left; right: parent.right; bottom: parent.bottom } height: 3; color: "black" }
                        }

                        Rectangle {
                            anchors.fill: parent
                            visible: !cell.hdr
                            radius: 16
                            // E-ink shows no gray: a needs-you card gets a thick border and an inverted strip.
                            border.width: cell.needs ? 6 : 4
                            border.color: "black"
                            color: cell.working ? "black" : "white"

                            Rectangle {
                                visible: cell.needs
                                x: 6
                                y: 6
                                width: parent.width - 12
                                height: 44
                                color: "black"
                                Text {
                                    id: stripLabel
                                    anchors { left: parent.left; leftMargin: 12; verticalCenter: parent.verticalCenter }
                                    text: cell.status === "error" ? "ERROR" : "NEEDS YOU"
                                    color: "white"
                                    font.pixelSize: 28
                                    font.bold: true
                                }
                                Text {
                                    anchors { left: stripLabel.right; leftMargin: 16; right: parent.right; rightMargin: 12; verticalCenter: parent.verticalCenter }
                                    horizontalAlignment: Text.AlignRight
                                    text: cell.machine !== "" ? cell.machine : "local"
                                    textFormat: Text.PlainText
                                    elide: Text.ElideRight
                                    color: "white"
                                    font.pixelSize: 26
                                    font.italic: true
                                }
                            }
                            Column {
                                anchors { fill: parent; margins: 18; topMargin: cell.needs ? 56 : 18 }
                                spacing: 4
                                Text {
                                    width: parent.width
                                    text: cell.where
                                    // A terminal title comes from the program in it, so it must not render as rich text.
                                    textFormat: Text.PlainText
                                    elide: Text.ElideMiddle
                                    font.pixelSize: 40
                                    font.bold: true
                                    color: cell.ink
                                }
                                Text {
                                    width: parent.width
                                    visible: !cell.needs
                                    text: cell.agent + (cell.status ? "  ·  " + cell.status : "")
                                    textFormat: Text.PlainText
                                    elide: Text.ElideRight
                                    font.pixelSize: 32
                                    font.bold: cell.working
                                    color: cell.ink
                                }
                                Text {
                                    width: parent.width
                                    visible: cell.needs && text !== ""
                                    text: cell.status !== "error" && cell.kind !== "" && cell.msg !== "" ? `${cell.kind}  ·  ${cell.msg}` : cell.msg || cell.kind
                                    textFormat: Text.PlainText
                                    wrapMode: Text.WrapAtWordBoundaryOrAnywhere
                                    maximumLineCount: 2
                                    elide: Text.ElideRight
                                    font.pixelSize: 28
                                }
                                Text {
                                    width: parent.width
                                    visible: !cell.needs
                                    text: cell.turn !== "" ? `turn ${cell.turn}` : " "
                                    elide: Text.ElideRight
                                    font.pixelSize: 28
                                    color: cell.ink
                                }
                                Text {
                                    width: parent.width
                                    visible: !cell.needs
                                    text: cell.machine !== "" ? cell.machine : "local"
                                    textFormat: Text.PlainText
                                    elide: Text.ElideRight
                                    font.pixelSize: 28
                                    font.italic: true
                                    color: cell.ink
                                }
                            }
                        }
                        DisplayMethodArea { anchors.fill: parent; displayMethod: DisplayMethodArea.Fast }
                        MouseArea { anchors.fill: parent; enabled: !cell.hdr; onClicked: root.openSessionPage(cell.addr) }
                    }
                }
            }
        }

        Item {
            id: footer
            anchors { bottom: parent.bottom; left: parent.left; right: parent.right; margins: root.margin }
            height: 100
            Row {
                anchors { left: parent.left; verticalCenter: parent.verticalCenter }
                spacing: 24
                visible: root.pageCount > 1
                Btn { label: "Prev"; onTapped: root.setPage(root.page - 1) }
                Text {
                    anchors.verticalCenter: parent.verticalCenter
                    text: `page ${root.page + 1}/${root.pageCount}`
                    font.pixelSize: 34
                }
                Btn { label: "Next"; onTapped: root.setPage(root.page + 1) }
            }
            Btn {
                anchors { right: parent.right; verticalCenter: parent.verticalCenter }
                label: "Close app"
                onTapped: root.close()
            }
            DisplayMethodArea { anchors.fill: parent; displayMethod: DisplayMethodArea.Fast }
        }

        // Session page, shown over the dashboard while a session is open
        Rectangle {
            id: sessionPage
            anchors.fill: parent
            visible: root.openAddr !== ""
            color: "white"
            MouseArea { anchors.fill: parent }

            Item {
                id: pageTop
                anchors { top: parent.top; left: parent.left; right: parent.right; margins: root.margin }
                // The status line is a third line; without the extra height it runs through the rule below.
                height: Math.max(230, backBtn.height + 12 + pageInfo.height + 10)
                Btn { id: backBtn; anchors { left: parent.left; top: parent.top } label: "Back"; onTapped: root.closeSessionPage() }
                Row {
                    anchors { horizontalCenter: parent.horizontalCenter; top: parent.top }
                    spacing: 16
                    Btn { label: "Up"; width: 150; onTapped: flick.by(-flick.height * 0.9) }
                    Btn { label: "Down"; width: 150; onTapped: flick.by(flick.height * 0.9) }
                    Btn { label: "End"; width: 150; onTapped: { flick.follow = true; flick.toEnd() } }
                    Btn { label: root.showKeys ? "Hide keys" : "Keys"; width: 200; onTapped: root.showKeys = !root.showKeys }
                }
                Btn {
                    anchors { right: parent.right; top: parent.top }
                    label: "Close app"
                    onTapped: { root.closeSessionPage(); root.close() }
                }
                Column {
                    id: pageInfo
                    anchors { top: backBtn.bottom; topMargin: 12; left: parent.left; right: parent.right }
                    Text {
                        width: parent.width
                        text: root.openSession ? root.openSession.where : root.openAddr
                        textFormat: Text.PlainText
                        elide: Text.ElideMiddle
                        font.pixelSize: 44
                        font.bold: true
                    }
                    Text {
                        width: parent.width
                        textFormat: Text.PlainText
                        elide: Text.ElideRight
                        font.pixelSize: 30
                        text: {
                            const s = root.openSession
                            if (!s) return `${root.openAddr}  ·  not in the session list`
                            return `${s.addr}  ·  ${s.agent}  ·  ${s.status || "no status"}` + (s.turn !== "" ? `  ·  turn ${s.turn}` : "")
                        }
                    }
                    Text {
                        width: parent.width
                        visible: root.link !== "online" || root.screenErr !== ""
                        text: root.link !== "online" ? `${root.link.toUpperCase()}${root.linkMsg ? ": " + root.linkMsg : ""}` : `SCREEN IS OLD: ${root.screenErr}`
                        textFormat: Text.PlainText
                        elide: Text.ElideRight
                        font.pixelSize: 30
                        font.bold: true
                    }
                }
                Rectangle { anchors { left: parent.left; right: parent.right; bottom: parent.bottom } height: 3; color: "black" }
                DisplayMethodArea { anchors.fill: parent; displayMethod: DisplayMethodArea.Fast }
            }

            Flickable {
                id: flick
                anchors { top: pageTop.bottom; bottom: keyBar.top; left: parent.left; right: parent.right; margins: root.margin }
                clip: true
                contentWidth: width
                contentHeight: screenItem.paintedHeight
                flickableDirection: Flickable.VerticalFlick
                boundsBehavior: Flickable.StopAtBounds
                flickDeceleration: 100000
                property bool follow: true
                onMovementEnded: follow = atYEnd
                // Keys or the pad change the height; keep the last lines in view.
                onHeightChanged: if (follow) Qt.callLater(flick.toEnd)
                onWidthChanged: Qt.callLater(root.refitScreen)

                // Snap to whole lines so the top line is never cut in half.
                function lineH() { return screenItem.paintedHeight / Math.max(1, screenItem.lineCount) }
                function maxY() { return Math.max(0, contentHeight - Math.floor(height / lineH()) * lineH()) }
                function toEnd() { contentY = maxY() }
                function by(dy) {
                    const lh = lineH()
                    contentY = Math.max(0, Math.min(Math.round((contentY + dy) / lh) * lh, maxY()))
                    follow = contentY >= maxY() - 1
                }

                Text {
                    id: screenItem
                    width: flick.width
                    text: root.screenText !== "" ? root.screenText : "Waiting for screen..."
                    textFormat: Text.PlainText
                    wrapMode: Text.WrapAtWordBoundaryOrAnywhere
                    font.family: monoFont.name
                    font.pixelSize: 24
                    onTextChanged: if (flick.follow) Qt.callLater(flick.toEnd)
                }
            }
            DisplayMethodArea { anchors.fill: flick; displayMethod: DisplayMethodArea.Content }

            // Quick keys for Claude Code; each tap presses one allowlisted key in the open session.
            Item {
                id: keyBar
                anchors { bottom: writeArea.top; left: parent.left; right: parent.right; leftMargin: root.margin; rightMargin: root.margin }
                height: root.showKeys ? keyRow.height + 16 : 0
                visible: root.showKeys
                Flow {
                    id: keyRow
                    anchors { left: parent.left; bottom: parent.bottom }
                    width: parent.width
                    spacing: 12
                    Repeater {
                        model: [
                            { k: "esc", l: "Esc" }, { k: "enter", l: "Enter" }, { k: "up", l: "▲" }, { k: "down", l: "▼" },
                            { k: "tab", l: "Tab" }, { k: "shift+tab", l: "⇧Tab" }, { k: "1", l: "1" }, { k: "2", l: "2" },
                            { k: "3", l: "3" }, { k: "ctrl+c", l: "^C" }
                        ]
                        Btn {
                            required property var modelData
                            width: 124; height: 100; pixelSize: 30
                            family: monoFont.name
                            label: modelData.k === "ctrl+c" && root.ctrlCArmed ? "^C?" : modelData.l
                            border.width: modelData.k === "ctrl+c" && root.ctrlCArmed ? 6 : 3
                            onTapped: root.pressKey(modelData.k)
                        }
                    }
                }
                DisplayMethodArea { anchors.fill: parent; displayMethod: DisplayMethodArea.Fast }
            }

            Item {
                id: writeArea
                anchors { bottom: parent.bottom; left: parent.left; right: parent.right; margins: root.margin }
                height: root.padMin ? padLabel.height : Math.round(sessionPage.height * (root.landscape ? 0.38 : 0.45)) - root.margin
                readonly property bool inking: root.padState === "pad" || root.padState === "transcribing"
                readonly property bool drawing: root.padMode === "drawing"

                Item {
                    id: padLabel
                    anchors { top: parent.top; left: parent.left; right: parent.right }
                    height: 80
                    Text {
                        id: padTitle
                        anchors { left: parent.left; verticalCenter: parent.verticalCenter }
                        text: root.padMin ? "Prompt pad hidden" : writeArea.inking ? (writeArea.drawing ? "Draw a sketch" : "Write your prompt") : root.padState === "error" ? "Error" : writeArea.drawing ? "Ready to send" : "Transcript"
                        font.pixelSize: 34
                        font.bold: true
                    }
                    Btn {
                        id: padToggle
                        anchors { right: parent.right; verticalCenter: parent.verticalCenter }
                        width: 220; height: 72; pixelSize: 30
                        label: root.padMin ? "Write" : "Hide pad"
                        onTapped: root.padMin = !root.padMin
                    }
                    Btn {
                        id: modeBtn
                        anchors { right: padToggle.left; rightMargin: 20; verticalCenter: parent.verticalCenter }
                        visible: !root.padMin
                        width: 200; height: 72; pixelSize: 30
                        label: writeArea.drawing ? "Drawing" : "Text"
                        enabled: root.padState === "pad"
                        onTapped: root.togglePadMode()
                    }
                    Text {
                        anchors { right: modeBtn.visible ? modeBtn.left : padToggle.left; rightMargin: 20; verticalCenter: parent.verticalCenter; left: padTitle.right; leftMargin: 20 }
                        horizontalAlignment: Text.AlignRight
                        elide: Text.ElideRight
                        visible: root.padState !== "error"
                        text: root.padMsg
                        textFormat: Text.PlainText
                        font.pixelSize: 34
                        font.bold: true
                    }
                    DisplayMethodArea { anchors.fill: parent; displayMethod: DisplayMethodArea.Fast }
                }

                Rectangle {
                    id: pad
                    visible: !root.padMin
                    anchors { top: padLabel.bottom; topMargin: 8; bottom: padButtons.top; bottomMargin: 16; left: parent.left; right: parent.right }
                    color: "white"
                    border.width: 2
                    border.color: "black"

                    Item {
                        id: inkLayer
                        anchors { fill: parent; margins: 2 }
                        clip: true
                        visible: writeArea.inking || (writeArea.drawing && root.padState !== "error")
                    }
                    // With the backend pen stream this only blocks touches; without it, it is the fallback pen input.
                    MouseArea {
                        id: penArea
                        anchors.fill: inkLayer
                        preventStealing: true
                        readonly property bool draws: !root.penStream && (root.padState === "pad" || root.padState === "transcribing")
                        onPressed: mouse => { if (draws) root.penDown(Math.max(0, Math.min(mouse.x, width)), Math.max(0, Math.min(mouse.y, height))) }
                        onPositionChanged: mouse => { if (draws) root.penMove(Math.max(0, Math.min(mouse.x, width)), Math.max(0, Math.min(mouse.y, height))) }
                        onReleased: if (draws) root.penUp()
                        onCanceled: if (draws) root.penUp()
                    }

                    Flickable {
                        id: transcriptFlick
                        anchors { fill: parent; margins: 20 }
                        visible: !writeArea.inking && (!writeArea.drawing || root.padState === "error")
                        clip: true
                        contentWidth: width
                        contentHeight: transcriptText.paintedHeight
                        flickableDirection: Flickable.VerticalFlick
                        boundsBehavior: Flickable.StopAtBounds
                        flickDeceleration: 100000
                        Text {
                            id: transcriptText
                            width: transcriptFlick.width
                            text: root.padState === "error" ? root.padMsg : root.transcript
                            textFormat: Text.PlainText
                            wrapMode: Text.WrapAtWordBoundaryOrAnywhere
                            font.pixelSize: 36
                            font.bold: root.padState === "error"
                        }
                    }
                    // The exact text the bridge will paste, under the frozen sketch.
                    Rectangle {
                        id: drawingBox
                        anchors { left: parent.left; right: parent.right; bottom: parent.bottom; margins: 12 }
                        visible: writeArea.drawing && !writeArea.inking && root.padState !== "error"
                        height: drawingText.paintedHeight + 24
                        color: "white"
                        border.width: 2
                        border.color: "black"
                        Text {
                            id: drawingText
                            anchors { left: parent.left; right: parent.right; top: parent.top; margins: 12 }
                            text: root.transcript
                            textFormat: Text.PlainText
                            wrapMode: Text.WrapAtWordBoundaryOrAnywhere
                            font.pixelSize: 28
                        }
                    }
                    DisplayMethodArea {
                        anchors.fill: parent
                        displayMethod: writeArea.inking ? DisplayMethodArea.UFast : DisplayMethodArea.Content
                    }
                }

                Item {
                    id: padButtons
                    visible: !root.padMin
                    anchors { bottom: parent.bottom; left: parent.left; right: parent.right }
                    height: 110
                    Row {
                        anchors.left: parent.left
                        spacing: 24
                        visible: writeArea.inking
                        Btn { label: "Clear"; height: 110; width: root.landscape ? 200 : 260; enabled: root.strokeCount > 0 || root.padState === "transcribing"; onTapped: root.resetPad() }
                        Btn { label: writeArea.drawing ? "Prepare" : "Transcribe"; height: 110; width: root.landscape ? 240 : 300; enabled: root.padState === "pad" && root.strokeCount > 0; onTapped: root.transcribe() }
                    }
                    Row {
                        anchors.left: parent.left
                        spacing: 24
                        visible: !writeArea.inking
                        Btn { label: "Rewrite"; height: 110; width: root.landscape ? 200 : 260; enabled: root.padState !== "sending" && root.padState !== "sent"; onTapped: root.resetPad() }
                        Btn { label: "Cancel"; height: 110; width: root.landscape ? 200 : 260; enabled: root.padState !== "sending" && root.padState !== "sent"; onTapped: root.forgetInk() }
                    }
                    // Send sits far from Clear, so a late tap on Clear never sends.
                    Btn {
                        id: sendBtn
                        anchors.right: parent.right
                        visible: !writeArea.inking && root.padState !== "error"
                        label: writeArea.drawing ? "Send drawing" : "Send"; height: 110; width: root.landscape && !writeArea.drawing ? 240 : 300
                        enabled: root.padState === "transcript"
                        onTapped: root.sendTranscript()
                    }
                    DisplayMethodArea { anchors.fill: parent; displayMethod: DisplayMethodArea.Fast }
                }
            }

            onVisibleChanged: if (visible) flick.follow = true
        }
    }
}
