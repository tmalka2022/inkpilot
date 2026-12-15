package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
)

// rpcKind returns the stable data.kind of a herdr-core error, or "".
func rpcKind(err error) string {
	var re *rpcError
	if !errors.As(err, &re) {
		return ""
	}
	var d struct {
		Kind string `json:"kind"`
	}
	json.Unmarshal(re.Data, &d)
	return d.Kind
}

var kindText = map[string]string{
	"not_found":       "herdr-core does not know that session",
	"machine_unknown": "herdr-core does not know that machine",
	"finished":        "that session has ended",
	"unavailable":     "herdr-core cannot reach that session now",
	"blocked":         "the agent waits for an answer",
}

// plainErr turns an error into text for the tablet, without Go or JSON-RPC wording.
func plainErr(err error) string {
	var re *rpcError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "herdr-core did not answer in time"
	case errors.Is(err, os.ErrClosed), errors.Is(err, io.ErrClosedPipe), errors.Is(err, syscall.EPIPE):
		return "herdr-core connection closed"
	case errors.As(err, &re):
		kind := rpcKind(err)
		if t := kindText[kind]; t != "" {
			return t
		}
		if re.Message != "" {
			return re.Message
		}
		return strings.TrimSpace("herdr-core error " + kind)
	}
	return err.Error()
}

// sendRefused holds the kinds that terminal.send raises before it types a byte, with the text for the user.
var sendRefused = map[string]string{
	"blocked":         "the agent waits for an answer: use the keys, then tap Send again",
	"status_mismatch": "the agent changed its state: tap Send again",
	"finished":        kindText["finished"],
	"not_found":       kindText["not_found"],
	"machine_unknown": kindText["machine_unknown"],
	"invalid_params":  "herdr-core refused the text",
}

// sendFailure classifies a failed terminal.send; retry is true only when the text surely did not reach the terminal.
func sendFailure(err error) (retry bool, msg string) {
	if errors.Is(err, errNotConnected) {
		return true, "herdr-core is not connected: tap Send again later"
	}
	if t, ok := sendRefused[rpcKind(err)]; ok {
		return true, t
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return false, fmt.Sprintf("herdr-core did not answer in %d s", int(sendTimeout.Seconds()))
	}
	return false, plainErr(err)
}

const errNoPut = "that machine's herdr-core cannot take files: run hc machine update"

// putRefused holds the terminal.put error kinds with the text for the user.
var putRefused = map[string]string{
	"not_found":              kindText["not_found"],
	"machine_unknown":        kindText["machine_unknown"],
	"finished":               kindText["finished"],
	"unavailable":            kindText["unavailable"],
	"invalid_params":         "drawing upload refused by herdr-core",
	"internal":               "herdr-core could not store the drawing",
	"needs_update":           errNoPut,
	"incompatible":           errNoPut,
	"unsupported_generation": errNoPut,
}

// putFailure turns a failed terminal.put into text for the tablet.
func putFailure(err error) string {
	var re *rpcError
	switch {
	case errors.Is(err, errNotConnected):
		return "herdr-core is not connected: tap Prepare again later"
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("herdr-core did not store the drawing in %d s", int(putTimeout.Seconds()))
	case errors.As(err, &re) && re.Code == -32601:
		return errNoPut
	}
	if t, ok := putRefused[rpcKind(err)]; ok {
		return t
	}
	return "drawing upload failed: " + plainErr(err)
}
