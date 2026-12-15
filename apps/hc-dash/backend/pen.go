package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"
)

const (
	penDevice  = "/dev/input/event1"
	screenW    = 1404
	screenH    = 1872
	penMaxX    = 20966 // raw ABS_X runs along the screen's long side, inverted
	penMaxY    = 15725
	evSyn      = 0
	evKey      = 1
	evAbs      = 3
	absX       = 0
	absY       = 1
	btnTouch   = 330
	btnRubber  = 321
	btnToolPen = 320
	synDropped = 3
	penDown    = 0
	penMove    = 1
	penUp      = 2
	inputEvLen = 16 // armv7 struct input_event

	penBatchEvery = 12 * time.Millisecond
)

// penPoint is one pen sample in screen pixels; kind is penDown, penMove or penUp.
type penPoint struct {
	kind, x, y int
}

func penToScreen(rawX, rawY int) (int, int) {
	return rawY * screenW / penMaxY, (penMaxX - rawX) * screenH / penMaxX
}

// readPen decodes evdev records from r and sends a point at each SYN while the pen touches.
// Only the Wacom digitizer feeds it, so a palm on the glass never produces points.
func readPen(r io.Reader, out chan<- penPoint) error {
	buf := make([]byte, inputEvLen*64)
	var rawX, rawY int
	touching, wasTouching, rubber, dropping := false, false, false, false
	seen := 0
	for {
		n, err := io.ReadAtLeast(r, buf, inputEvLen)
		if err != nil {
			return err
		}
		for i := 0; i+inputEvLen <= n; i += inputEvLen {
			typ := binary.LittleEndian.Uint16(buf[i+8:])
			code := binary.LittleEndian.Uint16(buf[i+10:])
			val := int(int32(binary.LittleEndian.Uint32(buf[i+12:])))
			switch {
			case typ == evSyn && code == synDropped:
				dropping = true
			case dropping:
				// Events up to the next SYN_REPORT are partial; end any stroke since BTN_TOUCH 0 may be lost.
				if typ == evSyn && code == 0 {
					dropping, touching = false, false
					if wasTouching {
						out <- penPoint{penUp, 0, 0}
						wasTouching = false
					}
				}
			case typ == evAbs && code == absX:
				rawX, seen = val, seen|1
			case typ == evAbs && code == absY:
				rawY, seen = val, seen|2
			case typ == evKey && code == btnRubber:
				rubber = val != 0
			case typ == evKey && code == btnToolPen && val != 0:
				// A tool change clears a rubber flag whose release a SYN_DROPPED lost.
				rubber = false
			case typ == evKey && code == btnTouch:
				touching = val != 0
			case typ == evSyn && code == 0:
				x, y := penToScreen(rawX, rawY)
				if !wasTouching && (rubber || seen != 3) {
					touching = false
				}
				switch {
				case touching && !wasTouching:
					out <- penPoint{penDown, x, y}
				case touching:
					out <- penPoint{penMove, x, y}
				case wasTouching:
					out <- penPoint{penUp, x, y}
				}
				wasTouching = touching
			}
		}
		if n%inputEvLen != 0 {
			// A partial record cannot come from evdev; resync on the next read.
			continue
		}
	}
}

// penSource is the open digitizer; it lives only while a session page is open.
type penSource struct {
	f  *os.File
	ch chan penPoint
}

func openPen(path string) (*penSource, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	p := &penSource{f: f, ch: make(chan penPoint, 1024)}
	go func() {
		defer f.Close()
		defer close(p.ch)
		if err := readPen(f, p.ch); err != nil && !errors.Is(err, os.ErrClosed) {
			logf("pen: %v", err)
		}
	}()
	return p, nil
}

// Close ends the reader; the drain frees a reader that waits on a full channel.
func (p *penSource) Close() {
	p.f.Close()
	go func() {
		for range p.ch {
		}
	}()
}

// penBatcher groups pen moves into one UI message; a pen-down and a pen-up go out at once.
type penBatcher struct {
	out   func(string)
	pts   [][3]int
	armed bool // the caller has a flush timer pending
}

// Add reports true when the caller must call Flush after penBatchEvery.
func (b *penBatcher) Add(p penPoint) bool {
	if p.kind == penDown {
		b.Flush()
	}
	b.pts = append(b.pts, [3]int{p.kind, p.x, p.y})
	if p.kind != penMove {
		b.Flush()
		return false
	}
	if b.armed {
		return false
	}
	b.armed = true
	return true
}

func (b *penBatcher) Flush() {
	b.armed = false
	if len(b.pts) == 0 {
		return
	}
	line, _ := json.Marshal(map[string]any{"t": "pen", "s": b.pts})
	b.pts = b.pts[:0]
	b.out(string(line))
}

// Reset drops points that belong to a page that closed.
func (b *penBatcher) Reset() {
	b.pts, b.armed = b.pts[:0], false
}
