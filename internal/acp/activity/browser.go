// Package activity projects browser metadata for both ACP and persisted tool events.
package activity

import (
	"io/fs"
	"net/url"
	"strings"
	"unicode"

	"botsteam/internal/permissions"
)

// Both /preview/<project>/<token>/... and /preview/wt/... carry authority
// in the path itself, even when navigation is rejected before dispatch.
func previewPath(path string) bool {
	return strings.Contains("/"+strings.ToLower(strings.ReplaceAll(path, `\`, "/")), "/preview/")
}

func BrowserAction(value string) string {
	switch value {
	case "navigate", "snapshot", "screenshot", "console", "click", "fill", "press", "evaluate", "cdp", "back", "forward", "reload":
		return value
	default:
		return ""
	}
}

func BrowserURL(value string) string {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	origin := u.Scheme + "://" + u.Host
	if previewPath(u.Path) || strings.Contains(u.Path, "%") {
		return origin
	}
	return origin + u.EscapedPath()
}

func PreviewFile(value string) string {
	if value == "." || !fs.ValidPath(value) || strings.TrimSpace(value) != value || strings.ContainsAny(value, `\:?#%`) || previewPath(value) || strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		return ""
	}
	if permissions.ClassifyPath(value) != permissions.PathNormal {
		return ""
	}
	return value
}
