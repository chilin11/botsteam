package piruntime

import "context"

// Fast never opts into an automatic second paid request. Native Pi must accept
// this command before prompting; unsupported runtimes fail closed, not fall back.
func (c *Client) ConfigureServiceTierRetry(ctx context.Context, snapshot ServiceTierSnapshot) error {
	if snapshot.Preference != "fast" {
		return nil
	}
	_, err := c.Call(ctx, "set_auto_retry", map[string]any{"enabled": false})
	return err
}
