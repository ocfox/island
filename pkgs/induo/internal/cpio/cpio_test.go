package cpio

import (
	"bytes"
	"testing"
)

func TestAppendOverlayStripsTrailerAndReaddsIt(t *testing.T) {
	var base bytes.Buffer
	cw := NewWriter(&base)
	if err := cw.WriteEntry(Entry{Name: "init", Mode: 0o100755, Body: []byte("#!/bin/sh\n")}); err != nil {
		t.Fatal(err)
	}
	if err := cw.Close(); err != nil {
		t.Fatal(err)
	}

	out, err := AppendOverlay(base.Bytes(), []Entry{
		{Name: "etc/induo/host_ed25519", Mode: 0o100600, Body: []byte("KEY")},
	})
	if err != nil {
		t.Fatal(err)
	}

	if count := bytes.Count(out, []byte("TRAILER!!!")); count != 1 {
		t.Fatalf("expected exactly 1 TRAILER!!!, got %d", count)
	}
	if !bytes.Contains(out, []byte("etc/induo/host_ed25519")) {
		t.Fatalf("overlay entry missing")
	}
	if len(out)%4 != 0 {
		t.Fatalf("archive not 4-byte aligned: len=%d", len(out))
	}
}
