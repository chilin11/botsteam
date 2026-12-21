package permissions

import "regexp"

// publishCommand matches commands that ship work outside this machine: pushes,
// PR merges, releases and package publishing. It is a conservative text match,
// not a shell parser: a false positive only adds one approval prompt.
var publishCommand = regexp.MustCompile(`(?i)` +
	`\bgit(\s+(-[Cc]\s+\S+|--?[\w-]+(=\S+)?))*\s+push\b` +
	`|\bgh\s+(pr\s+merge|release\s+(create|upload|edit|delete))\b` +
	`|\bglab\s+(mr\s+merge|release\s+create)\b` +
	`|\b(npm|pnpm|bun)\s+publish\b|\byarn\s+(npm\s+)?publish\b` +
	`|\b(cargo|poetry|uv)\s+publish\b|\btwine\s+upload\b|\bgem\s+push\b|\bdocker\s+push\b`)

// PublishCommand reports whether an unattended run must confirm this shell
// command individually, regardless of project or default grants.
func PublishCommand(command string) bool { return publishCommand.MatchString(command) }

var sudoCommand = regexp.MustCompile(`(?i)\bsudo\b`)

const unattendedPublishReason = "Unattended Loop run: pushes, merges and releases always need your one-time approval. "
