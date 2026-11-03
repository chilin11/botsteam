package piruntime

// ProcessGroup identifies the local Pi process group for resource sampling.
// It returns 0 when this client has no local supervised process.
func (c *Client) ProcessGroup() (pgid int, creation string) {
	if c == nil || c.supervisor == nil {
		return 0, ""
	}
	_, creation = c.supervisor.Identity()
	return c.supervisor.GroupID(), creation
}
