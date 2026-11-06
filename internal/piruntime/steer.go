package piruntime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// Steer queues input on the current Pi run. A queued acknowledgement is not
// evidence that Pi consumed it: callers must observe the user message boundary
// and handle a concurrent settle or process exit without replaying blindly.
func (c *Client) Steer(ctx context.Context, message string) error {
	if strings.TrimSpace(message) == "" {
		return errors.New("steering message is empty")
	}
	if !c.SteeringActive() {
		return errors.New("Pi has no active prompt to steer")
	}
	r, err := c.Call(ctx, "steer", map[string]any{"message": message})
	if err != nil {
		return err
	}
	var data struct {
		Disposition string `json:"disposition"`
	}
	if json.Unmarshal(r.Data, &data) != nil || data.Disposition != "queued" {
		return errors.New("Pi did not confirm that steering was queued")
	}
	return nil
}

// SteeringActive is a snapshot; a racing settle still requires confirmation.
func (c *Client) SteeringActive() bool {
	c.resultMu.Lock()
	defer c.resultMu.Unlock()
	return c.prompted && c.accepted && !c.settled && !c.terminal
}
