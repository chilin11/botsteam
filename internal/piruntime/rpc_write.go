package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// beforeWrite is optional and synchronous. Until it succeeds no bytes of this
// command can have reached Pi; once it succeeds a write or ACK error is ambiguous.
func (c *Client) send(ctx context.Context, record any, beforeWrite func() error) error {
	b, err := json.Marshal(record)
	if err != nil {
		return errors.New("encode Pi command failed")
	}
	if len(b) >= maxRecordBytes {
		return errors.New("Pi command exceeds 8 MiB limit")
	}
	select {
	case c.writeSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.doneCh:
		return c.processError()
	}
	c.mu.Lock()
	stdin := c.stdin
	valid := c.started && !c.closed.Load()
	c.mu.Unlock()
	if !valid || stdin == nil {
		<-c.writeSem
		return errors.New("Pi client is not running")
	}
	if err := ctx.Err(); err != nil {
		<-c.writeSem
		return err
	}
	if beforeWrite != nil {
		if err := beforeWrite(); err != nil {
			<-c.writeSem
			return err
		}
	}
	result := make(chan error, 1)
	go func() {
		defer func() { <-c.writeSem }()
		wire := append(b, '\n')
		cmd, ok := record.(commandEnvelope)
		first := ok && cmd.Type == "prompt" && c.observer != nil && c.firstPromptID.CompareAndSwap(nil, new(cmd.ID))
		if first && c.observer.WriteStart != nil {
			c.observer.WriteStart(time.Now())
		}
		n, err := stdin.Write(wire)
		if err == nil && n != len(wire) {
			err = io.ErrShortWrite
		}
		if first && err == nil && c.observer.WriteComplete != nil {
			c.observer.WriteComplete(time.Now())
		}
		result <- err
	}()
	select {
	case err := <-result:
		if err != nil {
			return errors.New("write Pi command failed")
		}
		return nil
	case <-ctx.Done():
		c.requestStop() // a partly written RPC stream cannot be reused safely
		return ctx.Err()
	case <-c.doneCh:
		return c.processError()
	}
}
