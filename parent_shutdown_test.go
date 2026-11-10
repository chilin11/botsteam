package main

import (
	"io"
	"testing"
	"time"
)

func TestParentShutdownWaitsForEOF(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	done := parentShutdown(reader)
	if _, err := writer.Write([]byte("not a command\n")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
		t.Fatal("data must not request shutdown before EOF")
	default:
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("host pipe EOF did not request shutdown")
	}
}
