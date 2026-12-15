package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	inkMargin        = 16
	inkPen           = 3
	drawPen          = 4
	inkMaxSide       = 1600
	transcribeLimit  = 60 * time.Second
	transcribePrompt = "Read the image at %s. It is a handwritten prompt for a coding agent. " +
		"Output only the transcribed text, with no quotes and no comments. If a word is unclear, give your best guess. " +
		"If the image has no readable text, output exactly " + noTextMarker
)

// renderInk draws strokes black on white, cropped to their bounding box plus a margin, longest side at most inkMaxSide.
func renderInk(strokes [][]float64, pen int) (*image.Gray, error) {
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, s := range strokes {
		for i := 0; i+1 < len(s); i += 2 {
			x, y := s[i], s[i+1]
			if math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) {
				return nil, errors.New("bad coordinate")
			}
			minX, maxX = min(minX, x), max(maxX, x)
			minY, maxY = min(minY, y), max(maxY, y)
		}
	}
	if math.IsInf(minX, 1) {
		return nil, errors.New("no ink")
	}
	bw := maxX - minX + 2*inkMargin
	bh := maxY - minY + 2*inkMargin
	if math.IsInf(bw, 0) || math.IsInf(bh, 0) {
		return nil, errors.New("ink too large")
	}
	scale := min(1, inkMaxSide/max(bw, bh))
	w := min(inkMaxSide, int(math.Ceil(bw*scale))+1)
	h := min(inkMaxSide, int(math.Ceil(bh*scale))+1)
	img := image.NewGray(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	tx := func(x float64) float64 { return (x - minX + inkMargin) * scale }
	ty := func(y float64) float64 { return (y - minY + inkMargin) * scale }
	for _, s := range strokes {
		if len(s) < 2 {
			continue
		}
		px, py := tx(s[0]), ty(s[1])
		stamp(img, px, py, pen)
		for i := 2; i+1 < len(s); i += 2 {
			x, y := tx(s[i]), ty(s[i+1])
			line(img, px, py, x, y, pen)
			px, py = x, y
		}
	}
	return img, nil
}

// line stamps the pen every half pixel; coordinates are already in output space, so the loop is bounded.
func line(img *image.Gray, x0, y0, x1, y1 float64, pen int) {
	n := int(math.Ceil(math.Hypot(x1-x0, y1-y0)*2)) + 1
	for i := 0; i <= n; i++ {
		f := float64(i) / float64(n)
		stamp(img, x0+(x1-x0)*f, y0+(y1-y0)*f, pen)
	}
}

func stamp(img *image.Gray, x, y float64, pen int) {
	cx, cy := int(math.Round(x)), int(math.Round(y))
	r := pen / 2
	for dy := -r; dy < pen-r; dy++ {
		for dx := -r; dx < pen-r; dx++ {
			if p := image.Pt(cx+dx, cy+dy); p.In(img.Rect) {
				img.SetGray(p.X, p.Y, color.Gray{})
			}
		}
	}
}

// Transcriber turns the PNG at path into text.
type Transcriber func(ctx context.Context, path string) (string, error)

// commandTranscriber runs exe with the PNG path as argv[1], or the built-in claude command when exe is empty.
func commandTranscriber(exe string) Transcriber {
	return func(ctx context.Context, path string) (string, error) {
		var cmd *exec.Cmd
		if exe != "" {
			cmd = exec.CommandContext(ctx, exe, path)
		} else {
			cmd = exec.CommandContext(ctx, claudePath(),
				"-p", "--model", "sonnet", "--setting-sources", "", "--strict-mcp-config",
				"--disable-slash-commands", "--tools", "Read", "--allowedTools", "Read", "--no-session-persistence",
				fmt.Sprintf(transcribePrompt, path))
		}
		cmd.Dir = filepath.Dir(path)
		// Kill the whole group: claude and shell scripts leave children that hold stdout open.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = 2 * time.Second
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if ctx.Err() != nil {
			return "", fmt.Errorf("transcribe: %w", ctx.Err())
		}
		if err != nil {
			msg := strings.TrimSpace(stderr.String())
			if len(msg) > 300 {
				msg = msg[len(msg)-300:]
			}
			return "", fmt.Errorf("%v: %s", err, msg)
		}
		text := strings.TrimSpace(string(out))
		if text == "" {
			return "", errors.New("empty transcript")
		}
		return text, nil
	}
}

const noTextMarker = "<<NO_TEXT>>"

func claudePath() string {
	if p, err := exec.LookPath("claude"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local/bin/claude")
}

// transcribeInk renders the strokes to a private temp PNG, runs tr on it, and deletes it.
func transcribeInk(ctx context.Context, tr Transcriber, strokes [][]float64) (string, error) {
	img, err := renderInk(strokes, inkPen)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "hc-ink-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "ink.png")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	err = png.Encode(f, img)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, transcribeLimit)
	defer cancel()
	text, err := tr(ctx, path)
	if err != nil {
		return "", err
	}
	if strings.Contains(text, noTextMarker) {
		return "", errors.New("no readable text: write again")
	}
	// Handwritten line breaks are pad wrapping; a pasted newline would submit early.
	return cleanTranscript(strings.Join(strings.Fields(text), " "))
}

const maxTranscriptRunes = 2000

// cleanTranscript refuses text that the tablet cannot show in full, so the user confirms exactly what gets pasted.
func cleanTranscript(text string) (string, error) {
	if !utf8.ValidString(text) {
		return "", errHidden
	}
	for _, r := range text {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", errHidden
		}
	}
	if utf8.RuneCountInString(text) > maxTranscriptRunes {
		return "", fmt.Errorf("transcript is longer than %d characters: write less", maxTranscriptRunes)
	}
	return text, nil
}

var errHidden = errors.New("transcript has hidden characters: write again")
