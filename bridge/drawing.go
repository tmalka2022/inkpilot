package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log"
	"strings"
	"unicode/utf8"
)

const (
	drawingPrefix  = "Look at this hand-drawn sketch: "
	maxPathRunes   = 512
	maxSketchIDLen = 40
)

// drawMaxPNG stays far under the 8 MB of terminal.put; tests lower it.
var drawMaxPNG = 2 << 20

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// sketchName gives the file name for terminal.put: only [A-Za-z0-9-] of the id, at most 40 of them.
func sketchName(id string) string {
	var b strings.Builder
	for _, r := range id {
		if b.Len() >= maxSketchIDLen {
			break
		}
		if r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "sketch.png"
	}
	return "sketch-" + b.String() + ".png"
}

func isAbsPath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && p[2] == '\\' && (p[0] >= 'A' && p[0] <= 'Z' || p[0] >= 'a' && p[0] <= 'z')
}

// drawingText builds the one line that Send pastes; the path comes from herdr-core, so it gets the transcript checks.
func drawingText(path string) (string, error) {
	switch {
	case !isAbsPath(path):
		return "", errors.New("herdr-core gave a path that is not absolute")
	case utf8.RuneCountInString(path) > maxPathRunes:
		return "", fmt.Errorf("herdr-core gave a path longer than %d characters", maxPathRunes)
	}
	text, err := cleanTranscript(drawingPrefix + path)
	if err != nil {
		return "", errors.New("herdr-core gave a path with hidden characters")
	}
	return text, nil
}

// prepareDrawing renders the strokes and puts the PNG beside the terminal; it types nothing.
func prepareDrawing(ctx context.Context, src Source, id, addr string, strokes [][]float64) (text, path string, err error) {
	img, err := renderInk(strokes, drawPen)
	if err != nil {
		return "", "", err
	}
	data, err := encodePNG(img)
	if err != nil {
		return "", "", err
	}
	if len(data) > drawMaxPNG {
		return "", "", fmt.Errorf("drawing is larger than %d KB: draw less", drawMaxPNG>>10)
	}
	path, err = src.Put(ctx, addr, sketchName(id), data)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("terminal.put %s %s: %v", addr, id, err)
		}
		return "", "", errors.New(putFailure(err))
	}
	text, err = drawingText(path)
	if err != nil {
		log.Printf("terminal.put %s %s: bad path %q", addr, id, path)
		return "", "", err
	}
	return text, path, nil
}

// handleDrawing runs one drawing put for an open page; the caller checked addr, id and the open page.
func (s *Server) handleDrawing(ctx context.Context, c *client, m inMsg) {
	jctx, gen := c.ink.start(ctx)
	c.send(map[string]any{"t": "busy", "addr": m.Addr, "id": m.ID, "what": "uploading"})
	go func() {
		text, path, err := prepareDrawing(jctx, s.src, m.ID, m.Addr, m.Strokes)
		if !c.ink.finish(gen) {
			return
		}
		if err != nil {
			log.Printf("client %s: drawing %s: %v", c.conn.RemoteAddr(), m.ID, err)
			c.send(map[string]any{"t": "error", "addr": m.Addr, "id": m.ID, "msg": err.Error()})
			return
		}
		c.transcripts.add(m.ID, m.Addr, text)
		c.send(map[string]any{"t": "transcript", "addr": m.Addr, "id": m.ID, "text": text, "mode": "drawing", "path": path})
	}()
}
