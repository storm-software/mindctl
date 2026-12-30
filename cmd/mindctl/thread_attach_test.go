package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAttachedTerminalShowsEachByteOnce(t *testing.T) {
	stream := func(lines ...string) *strings.Reader {
		return strings.NewReader("data: " + strings.Join(lines, "\n\n: ping\n\ndata: ") + "\n\n")
	}
	var out bytes.Buffer
	v := &ttyViewer{thread: "T", out: &out}
	_ = v.read(stream(
		`{"type":"snapshot","threads":[{"id":"T","tty":true}],"tty":{"id":"one","seq":5,"data":"aGVsbG8="}}`,
		`{"type":"thread","thread":{"id":"other"}}`,
		`{"type":"tty","id":"one","seq":7,"data":"ICE="}`))
	// A new stream repeats the end of what was shown.
	err := v.read(stream(
		`{"type":"snapshot","tty":{"id":"one","seq":9,"data":"aGVsbG8gISEh"}}`,
		`{"type":"thread","thread":{"id":"T"}}`))
	if out.String() != "hello !!!" || !errors.Is(err, errEnded) {
		t.Fatalf("showed %q, %v", out.String(), err)
	}

	// On another machine, the router's own snapshot says nothing about it.
	out.Reset()
	v = &ttyViewer{thread: "T", device: "box", out: &out}
	err = v.read(stream(`{"type":"snapshot"}`, `{"type":"remote","device":"box","event":{"type":"snapshot","tty":{"id":"x","seq":2,"data":"b2s="}}}`,
		`{"type":"remote","device":"box","event":{"type":"threadDeleted","id":"T"}}`))
	if out.String() != "ok" || !errors.Is(err, errEnded) {
		t.Fatalf("showed %q, %v", out.String(), err)
	}
}

func TestAttachedTerminalTypesInOrderUntilDetached(t *testing.T) {
	var typed string
	v := &ttyViewer{thread: "T", call: func(_ context.Context, _, _ string, body, _ any) error {
		typed += body.(map[string]string)["input"]
		return nil
	}}
	keys := make(chan []byte, 4)
	keys <- []byte("a")
	keys <- []byte("b\r")
	keys <- []byte("c\x1dignored")
	if err := v.typeKeys(t.Context(), keys); !errors.Is(err, errDetached) || typed != "ab\rc" {
		t.Fatalf("typed %q, %v", typed, err)
	}
}
