package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"

	"botsteam/internal/browserhost"
	"botsteam/internal/core"
	"botsteam/internal/permissions"
	"botsteam/internal/sshmcp"
)

// prepareACPBrowser binds this chat's Browser panel page (the page a Pi Bot's
// Browser tool drives) to a local ACP Run as the botsteam-browser MCP endpoint.
// The Run is registered with the permission broker WITHOUT exporting a token,
// so every call is authorized like Pi's: role tool group, browser_control /
// browser_observe grants or a user approval, and the Run's real task scope.
// It returns no socket (and no error) when the desktop Browser host, the app
// origin or the role's browser tools are unavailable; agy then keeps its
// isolated headless browser.
func (s *Server) prepareACPBrowser(ctx context.Context, task *core.Task, project *core.Project, emp *core.Employee, runID, root string) (string, func(), error) {
	if s == nil || s.engine == nil || s.services.Permissions == nil || !s.services.Browser.Available() || task == nil || project == nil || emp == nil || runID == "" || root == "" {
		return "", nil, nil
	}
	appHost := appBrowserHost(s.services.AppBaseURL)
	if appHost == "" {
		return "", nil, nil
	}
	run := permissions.Run{RunID: runID, TaskID: task.ID, ProjectID: project.ID, EmployeeID: emp.ID, Root: root, ToolCapabilities: slices.Clone(emp.ToolCapabilities), ReadOnly: task.ReadOnly, AutoApprove: s.engine.AutoApproveTask(ctx, task)}
	if !run.AllowsTool("Browser") {
		return "", nil, nil
	}
	token, unregister := s.services.Permissions.Register(ctx, run)
	taskID := task.ID
	socket, closeHost, err := sshmcp.BrowserHost(ctx, func(callCtx context.Context, name string, raw json.RawMessage) (any, error) {
		current, err := s.services.Permissions.Lookup(token)
		if err != nil || !sshmcp.BrowserTool(name) || !current.AllowsTool(name) || !s.engine.ACPRunActive(taskID, runID) {
			return nil, errors.New("this Run is no longer active, or Browser is disabled for this task; do not retry")
		}
		if name == "BrowserPreview" {
			return s.executeBrowserPreview(callCtx, current, raw, appHost)
		}
		var input browserhost.Input
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&input) != nil {
			return nil, errors.New("invalid Browser input; use the advertised schema")
		}
		result, err := s.executeBrowser(callCtx, current, input, appHost)
		if err != nil {
			return nil, err
		}
		return browserMCPResult(result), nil
	})
	if err != nil {
		unregister()
		return "", nil, err
	}
	return socket, func() { closeHost(); unregister() }, nil
}

// appBrowserHost is the loopback app origin (host:port) the guest loads
// /preview/ from and must otherwise never navigate to.
func appBrowserHost(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || !localHost(u.Host) || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" {
		return ""
	}
	return u.Host
}

// browserMCPResult mirrors control.ts: a screenshot becomes image content
// plus its metadata; every other result stays the host's JSON.
func browserMCPResult(raw json.RawMessage) any {
	var fields map[string]json.RawMessage
	var data string
	if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(fields["image_base64"], &data) != nil || data == "" {
		return raw
	}
	delete(fields, "image_base64")
	mime := "image/jpeg"
	for _, key := range []string{"image_mime_type", "mime_type"} {
		var value string
		if json.Unmarshal(fields[key], &value) == nil && value != "" {
			mime = value
			break
		}
	}
	return sshmcp.BrowserImage{Data: data, MimeType: mime, Meta: fields}
}
