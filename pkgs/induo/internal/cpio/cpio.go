// Package cpio implements a minimal SVR4 "newc" (070701) CPIO overlay builder
// for appending runtime configuration and ephemeral keys to a Linux initrd.
package cpio

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"
)

const trailerName = "TRAILER!!!"

// Entry represents a single file or directory in a newc archive.
type Entry struct {
	Name string
	Mode uint32
	Body []byte
}

// Writer emits SVR4 newc entries aligned to 4-byte boundaries.
type Writer struct {
	w   io.Writer
	ino uint32
	now uint32
}

func NewWriter(w io.Writer) *Writer {
	return &Writer{
		w:   w,
		ino: 1,
		now: uint32(time.Now().Unix()),
	}
}

func padLen(n int) int {
	return (4 - (n % 4)) % 4
}

func (cw *Writer) WriteEntry(e Entry) error {
	name := strings.TrimPrefix(e.Name, "/")
	if name == "" {
		return fmt.Errorf("cpio: empty entry name")
	}
	nameBytes := append([]byte(name), 0)
	hdr := fmt.Sprintf(
		"070701%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x",
		cw.ino,
		e.Mode,
		0, // uid
		0, // gid
		1, // nlink
		cw.now,
		len(e.Body),
		0, // devmajor
		0, // devminor
		0, // rdevmajor
		0, // rdevminor
		len(nameBytes),
		0, // check
	)
	cw.ino++

	var buf bytes.Buffer
	buf.WriteString(hdr)
	buf.Write(nameBytes)
	buf.Write(make([]byte, padLen(buf.Len())))
	buf.Write(e.Body)
	buf.Write(make([]byte, padLen(len(e.Body))))

	_, err := cw.w.Write(buf.Bytes())
	return err
}

func (cw *Writer) Close() error {
	return cw.WriteEntry(Entry{
		Name: trailerName,
		Mode: 0,
	})
}

// AppendOverlay strips the trailing TRAILER!!! record from an uncompressed
// newc initrd image (when present) and appends entries followed by a fresh trailer.
func AppendOverlay(base []byte, entries []Entry) ([]byte, error) {
	trimmed := base
	if idx := bytes.LastIndex(base, []byte(trailerName)); idx >= 110 {
		// Verify the 110-byte newc magic precedes TRAILER!!!
		if bytes.HasPrefix(base[idx-110:], []byte("070701")) {
			trimmed = base[:idx-110]
		}
	}

	var out bytes.Buffer
	out.Grow(len(trimmed) + 4096)
	out.Write(trimmed)

	cw := NewWriter(&out)
	for _, e := range entries {
		if err := cw.WriteEntry(e); err != nil {
			return nil, err
		}
	}
	if err := cw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
