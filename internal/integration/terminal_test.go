package integration

import (
	"bytes"
	"io"
	"testing"
	"time"
)

type terminalOutput struct {
	chunks chan []byte
	buffer bytes.Buffer
}

func readTerminal(r io.Reader) *terminalOutput {
	out := &terminalOutput{chunks: make(chan []byte, 32)}
	go func() {
		defer close(out.chunks)
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				out.chunks <- bytes.Clone(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	return out
}

func (o *terminalOutput) waitFor(t *testing.T, want string) {
	t.Helper()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for !bytes.Contains(o.buffer.Bytes(), []byte(want)) {
		select {
		case chunk, ok := <-o.chunks:
			if !ok {
				t.Fatalf("terminal closed waiting for %q, output %q", want, o.buffer.String())
			}
			o.buffer.Write(chunk)
		case <-timeout.C:
			t.Fatalf("terminal missing %q, output %q", want, o.buffer.String())
		}
	}
}

func wantDimensions(t *testing.T, changes <-chan dimensions, cols, rows uint32) {
	t.Helper()
	select {
	case got := <-changes:
		if got.Cols != cols || got.Rows != rows {
			t.Fatalf("remote PTY %dx%d, want %dx%d", got.Cols, got.Rows, cols, rows)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("remote PTY did not report %dx%d", cols, rows)
	}
}
