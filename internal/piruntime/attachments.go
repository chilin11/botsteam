package piruntime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"botsteam/internal/core"
)

// ImageContent is Pi's native ImageContent RPC shape, not a filename or a text
// placeholder. Never marshal it into an audit/event payload.
type ImageContent struct {
	Type     string `json:"type"`
	Data     string `json:"data"`
	MIMEType string `json:"mimeType"`
}

func (c *Client) checkImageInput(ctx context.Context, images []ImageContent) error {
	if len(images) > core.MaxAttachments {
		return errors.New("at most four images per prompt")
	}
	total := 0
	for _, im := range images {
		if im.Type != "image" || !slices.Contains([]string{"image/png", "image/jpeg", "image/webp"}, im.MIMEType) {
			return errors.New("unsupported Pi image content")
		}
		if len(im.Data) > base64.StdEncoding.EncodedLen(core.MaxAttachmentImageBytes) {
			return errors.New("Pi image input budget exceeded")
		}
		data, err := base64.StdEncoding.Strict().DecodeString(im.Data)
		if err != nil || len(data) == 0 {
			return errors.New("invalid Pi image encoding")
		}
		total += len(data)
	}
	if total > core.MaxAttachmentImageBytes {
		return errors.New("combined Pi images exceed 4 MiB")
	}
	// The private configuration snapshot is the one this exact Pi process loads.
	// Respect explicit disablement rather than allowing Pi to substitute text.
	if c.cfg.AgentDir != "" {
		raw, err := os.ReadFile(filepath.Join(c.cfg.AgentDir, "settings.json"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.New("cannot verify Pi image settings")
		}
		if err == nil {
			var settings struct {
				Images struct {
					BlockImages bool `json:"blockImages"`
				} `json:"images"`
			}
			if json.Unmarshal(raw, &settings) != nil {
				return errors.New("cannot verify Pi image settings")
			}
			if settings.Images.BlockImages {
				return errors.New("image input is explicitly disabled by Pi images.blockImages")
			}
		}
	}
	reply, err := c.Call(ctx, "get_state", nil)
	if err != nil {
		return err
	}
	var state struct {
		Model struct {
			Input []string `json:"input"`
		} `json:"model"`
	}
	if json.Unmarshal(reply.Data, &state) != nil || !slices.Contains(state.Model.Input, "image") {
		return errors.New("selected Pi model does not confirm image input capability; select an image-capable model")
	}
	return nil
}

// PromptWithImages accepts only a new turn, never a queued or steered prompt.
func (c *Client) PromptWithImages(ctx context.Context, message string, images []ImageContent) (string, error) {
	return c.PromptWithImagesBeforeWrite(ctx, message, images, nil)
}

// A negative prompt response is a preflight rejection (Pi RPC Commands,
// Prompting). A timeout, lost ACK or unsupported disposition is not.
type PromptRejected struct{ Cause error }

func (r *PromptRejected) Error() string { return r.Cause.Error() }
func (r *PromptRejected) Unwrap() error { return r.Cause }

// PromptWithImagesBeforeWrite calls beforeWrite synchronously after local validation,
// just before writing the prompt to Pi. A hook error prevents the write.
func (c *Client) PromptWithImagesBeforeWrite(ctx context.Context, message string, images []ImageContent, beforeWrite func() error) (string, error) {
	c.promptMu.Lock()
	defer c.promptMu.Unlock()
	if len(images) > 0 {
		if err := c.checkImageInput(ctx, images); err != nil {
			return "", err
		}
	}
	c.resultMu.Lock()
	if c.prompted && !c.settled {
		c.resultMu.Unlock()
		return "", errors.New("Pi already has an unsettled prompt")
	}
	c.prompted, c.settled, c.terminal = true, false, false
	c.accepted = false
	c.finalText, c.capturedStop, c.finalErr = "", "", nil
	c.projectedEnd, c.retrying = false, false
	c.notifyResultLocked()
	c.resultMu.Unlock()
	fields := map[string]any{"message": message}
	if len(images) > 0 {
		fields["images"] = images
	}
	r, err := c.call(ctx, "prompt", fields, beforeWrite)
	if err != nil && r != nil && r.Command == "prompt" && !core.IsACPProvider(c.cfg.ProviderID) {
		var ack struct {
			Success *bool `json:"success"`
		}
		if json.Unmarshal(r.Raw, &ack) == nil && ack.Success != nil && !*ack.Success {
			err = &PromptRejected{Cause: err}
		}
	}
	var data struct {
		Disposition string `json:"disposition"`
	}
	if err == nil && json.Unmarshal(r.Data, &data) != nil {
		err = errors.New("invalid Pi prompt response")
	}
	// Standalone Pi uses started; normalize both supported dispositions.
	if err == nil && data.Disposition != "accepted" && data.Disposition != "started" {
		err = errors.New("Pi prompt was not explicitly accepted (unsupported disposition)")
	}
	if err != nil {
		c.resultMu.Lock()
		c.finalErr, c.terminal = err, true
		c.notifyResultLocked()
		c.resultMu.Unlock()
		return data.Disposition, err
	}
	c.resultMu.Lock()
	c.accepted = true
	c.resultMu.Unlock()
	return "accepted", nil
}
