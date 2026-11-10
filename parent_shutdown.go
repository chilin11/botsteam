package main

import "io"

// parentShutdown is opt-in for a desktop-owned anonymous pipe, never a network
// endpoint or a PID lookup. Closing the pipe (including host crash) requests the
// same bounded worker drain as a native signal. Bytes do not execute commands.
func parentShutdown(parent io.Reader) <-chan struct{} {
	closed := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, parent)
		close(closed)
	}()
	return closed
}
