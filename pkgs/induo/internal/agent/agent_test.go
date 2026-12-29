package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/ocfox/induo/internal/protocol"
)

func TestRPCNewlineFollowedByZstdStream(t *testing.T) {
	var wire bytes.Buffer
	if err := json.NewEncoder(&wire).Encode(protocol.Request{
		Op:         "write-disk",
		Disk:       "/dev/null",
		Compressed: true,
	}); err != nil {
		t.Fatal(err)
	}
	zw, err := zstd.NewWriter(&wire, zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.Repeat([]byte("induo-stream-test!"), 4096)
	if _, err := zw.Write(want); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	br := bufio.NewReader(&wire)
	line, err := br.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var req protocol.Request
	if err := json.Unmarshal(bytes.TrimSpace(line), &req); err != nil {
		t.Fatal(err)
	}
	if req.Op != "write-disk" || !req.Compressed {
		t.Fatalf("unexpected req: %+v", req)
	}

	zr, err := zstd.NewReader(br, zstd.WithDecoderConcurrency(0), zstd.WithDecoderLowmem(true))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("zstd read failed: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("decoded payload mismatch: got %d bytes, want %d", len(got), len(want))
	}
}
