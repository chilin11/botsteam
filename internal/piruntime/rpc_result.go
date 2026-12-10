package piruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"

	"botsteam/internal/core"
)

func (c *Client) notifyResultLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// Prompt accepts only a new, accepted turn. Queued/steered prompts cannot be
// attributed to one FinalResult and are explicitly rejected by this client.
func (c *Client) Prompt(ctx context.Context, message string) (string, error) {
	return c.PromptWithImages(ctx, message, nil)
}

func (c *Client) Abort(ctx context.Context) error {
	_, err := c.Call(ctx, "abort", nil)
	return err
}

// WaitSettled waits for idle, not prompt acceptance and not delta text.
func (c *Client) WaitSettled(ctx context.Context) error {
	for {
		c.resultMu.Lock()
		settled, changed := c.settled, c.changed
		c.resultMu.Unlock()
		if settled {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.doneCh:
			// Reader delivery and teardown can close both channels at once.
			// Recheck the actual receipt instead of depending on select order.
			return c.settleAfterExit()
		case <-changed:
		}
	}
}

const MissingSettleAfterOversize = core.PiFailureDetailSettleMissing

// CapturedUnconfirmedReply is display evidence only. It is never FinalResult
// and must not release deliveries, dependencies, or command-job origins.
func (c *Client) CapturedUnconfirmedReply() string {
	c.resultMu.Lock()
	defer c.resultMu.Unlock()
	if !c.accepted || c.settled || !c.projectedEnd || c.retrying || c.finalErr != nil {
		return ""
	}
	return c.capturedStop
}

func (c *Client) settleAfterExit() error {
	c.resultMu.Lock()
	settled, finalErr, capture := c.settled, c.finalErr, c.accepted && c.projectedEnd && !c.retrying && strings.TrimSpace(c.capturedStop) != ""
	c.resultMu.Unlock()
	if settled {
		return nil
	}
	cause := c.processError()
	var failure *Failure
	if errors.As(cause, &failure) && failure.Code == "process_exit" {
		if finalErr != nil {
			return finalErr // a real later agent/provider error beats the transport symptom
		}
		if capture {
			return &Failure{Source: core.PiFailureSourceTransport, Code: core.PiFailureCodeRecordTooLarge, Detail: MissingSettleAfterOversize, Status: failure.Status,
				text: "Pi did not confirm completion after an oversized terminal record", cause: cause}
		}
	}
	return cause
}

func lastAssistant(messages []json.RawMessage) (string, bool, error) {
	// A previous turn's answer is not a fallback for the current user message.
	for i := len(messages) - 1; i >= 0; i-- {
		var m struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(messages[i], &m) != nil {
			return "", false, errors.New("invalid Pi messages")
		}
		if m.Role == "user" {
			break
		}
		text, ok, err := assistantText(messages[i])
		if ok || err != nil {
			return text, ok, err
		}
	}
	return "", false, nil
}

func (c *Client) trackResult(rec EventRecord) {
	c.resultMu.Lock()
	defer c.resultMu.Unlock()
	if !c.prompted {
		return
	}
	switch rec.Type {
	case "agent_start":
		// A retry or continuation must never inherit the previous attempt's
		// final message or oversized-terminal observation.
		c.finalText, c.capturedStop, c.finalErr = "", "", nil
		c.projectedEnd, c.terminal, c.retrying = false, false, false
	case "message_start", "message_end":
		var e struct {
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(rec.Raw, &e) == nil && len(e.Message) > 0 {
			var boundary struct {
				Role string `json:"role"`
				Stop string `json:"stopReason"`
			}
			if json.Unmarshal(e.Message, &boundary) == nil && (boundary.Role == "assistant" || boundary.Role == "user") {
				c.capturedStop = "" // later speech/input invalidates the old candidate
			}
			if rec.Type == "message_end" {
				text, ok, err := assistantText(e.Message)
				if ok || err != nil {
					c.finalText, c.finalErr = text, err
				}
				if ok && err == nil && boundary.Stop == "stop" {
					c.capturedStop = text
				}
			}
		}
	case "agent_end":
		var e struct {
			Messages []json.RawMessage `json:"messages"`
			Error    json.RawMessage   `json:"error"`
			Retry    bool              `json:"willRetry"`
		}
		if json.Unmarshal(rec.Raw, &e) != nil {
			c.finalErr = errors.New("invalid Pi agent_end")
		} else if len(e.Error) > 0 && !bytes.Equal(e.Error, []byte("null")) {
			c.finalErr = resolveAgentFailure(c.finalErr, e.Messages, e.Error)
		} else if text, ok, err := lastAssistant(e.Messages); ok || err != nil {
			c.finalText, c.finalErr = text, err
		}
		// Compaction is only usable if it agrees with the same observed
		// complete message, with no skipped unobserved assistant content.
		if rec.projectedEnd && c.finalErr == nil && strings.TrimSpace(c.capturedStop) != "" && c.finalText != c.capturedStop {
			c.finalErr = errors.New("Pi oversized terminal reply does not match the completed message")
		}
		c.terminal, c.retrying, c.projectedEnd = !e.Retry, e.Retry, rec.projectedEnd
	case "agent_settled":
		c.settled = true
		if rec.settleAborted && c.finalErr == nil {
			c.finalErr = errors.New("Pi assistant stopped: aborted")
		}
		if c.retrying && c.finalErr == nil {
			c.finalErr = errors.New("Pi settled while retry was still pending")
		}
	default:
		return
	}
	c.notifyResultLocked()
}

// FinalResult waits for terminal/idle state, then returns the final complete
// assistant message. get_messages is used only when terminal text is absent.
func (c *Client) FinalResult(ctx context.Context) (string, error) {
	for {
		c.resultMu.Lock()
		prompted, ready, text, err, changed := c.prompted, c.terminal || c.settled, c.finalText, c.finalErr, c.changed
		c.resultMu.Unlock()
		if !prompted {
			return "", errors.New("Pi has no prompt result")
		}
		if ready {
			if err != nil {
				return "", err
			}
			if strings.TrimSpace(text) != "" {
				return text, nil
			}
			break
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-c.doneCh:
			return "", c.processError()
		case <-changed:
		}
	}
	r, err := c.Call(ctx, "get_messages", nil)
	if err != nil {
		return "", err
	}
	var data struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(r.Data, &data) != nil {
		return "", errors.New("invalid Pi messages response")
	}
	text, ok, err := lastAssistant(data.Messages)
	if err != nil {
		return "", err
	}
	if !ok || strings.TrimSpace(text) == "" {
		return "", errors.New("Pi has no final assistant text")
	}
	c.resultMu.Lock()
	c.finalText = text
	c.resultMu.Unlock()
	return text, nil
}
