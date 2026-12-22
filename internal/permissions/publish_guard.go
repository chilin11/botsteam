package permissions

import (
	"regexp"
	"strings"
)

const (
	flagWords = `(\s+(-[CcR]\s+\S+|--repo\s+\S+|--?[\w-]+(=\S+)?))*`
	ghCLI     = `\bgh(\.exe)?` + flagWords
	glabCLI   = `\bglab(\.exe)?` + flagWords
)

// publishCommand matches commands that ship work outside this machine: pushes,
// PR merges, releases, pipeline dispatches and package publishing. It is a
// conservative text match, not a shell parser: a false positive only adds one
// approval prompt.
var publishCommand = regexp.MustCompile(`(?i)` +
	`\bgit(\.exe)?` + flagWords + `\s+push\b` +
	`|` + ghCLI + `\s+(pr` + flagWords + `\s+merge|release` + flagWords + `\s+(create|upload|edit|delete)|workflow` + flagWords + `\s+run)\b` +
	`|` + glabCLI + `\s+(mr` + flagWords + `\s+(merge|accept)|release` + flagWords + `\s+(create|upload|delete)|(ci|pipeline)` + flagWords + `\s+(run|trigger))\b` +
	`|\b(npm|pnpm|bun)\s+publish\b|\byarn\s+(npm\s+)?publish\b` +
	`|\b(cargo|poetry|uv)\s+publish\b|\btwine\s+upload\b|\bgem\s+push\b|\bdocker\s+push\b`)

// The raw API spells the same operations as an endpoint plus an HTTP method.
// Reads and other writes (comments, labels, issues) keep their normal grant.
var (
	forgeAPI       = regexp.MustCompile(`(?i)(` + ghCLI + `|` + glabCLI + `)\s+api\b`)
	apiMethod      = regexp.MustCompile(`(?:^|\s)(?:-[A-Za-z]*X|--method)[\s=]*["']?([^\s"']+)`)
	apiFields      = regexp.MustCompile(`(?:^|\s)(?:-[fF]|--(?:raw-)?field\b|--form\b|--input\b)`)
	apiPublishPath = regexp.MustCompile(`(?i)/(merges?|releases|dispatches|deployments|contents|git/refs|` +
		`repository/(commits|files|branches|tags)|pipeline|trigger/pipeline)\b`)
	apiPublishMutation = regexp.MustCompile(`(?i)\b(mergePullRequest|enablePullRequestAutoMerge|enqueuePullRequest|mergeBranch|` +
		`createCommitOnBranch|(create|update|delete)Refs?|createDeployment|mergeRequestAccept)\b`)
)

// PublishCommand reports whether an unattended run must confirm this shell
// command individually, regardless of project or default grants.
func PublishCommand(command string) bool {
	command = strings.NewReplacer("\\\r\n", " ", "\\\n", " ").Replace(command)
	if publishCommand.MatchString(command) {
		return true
	}
	for _, at := range forgeAPI.FindAllStringIndex(command, -1) {
		if publishAPICall(shellSegment(command[at[1]:])) {
			return true
		}
	}
	return false
}

func publishAPICall(args string) bool {
	if apiPublishMutation.MatchString(args) {
		return true
	}
	if !apiPublishPath.MatchString(args) {
		return false
	}
	if method := apiMethod.FindStringSubmatch(args); method != nil {
		return !strings.EqualFold(method[1], "GET") && !strings.EqualFold(method[1], "HEAD")
	}
	return apiFields.MatchString(args) // fields without a method default to POST
}

// shellSegment returns the arguments up to the next unquoted command separator.
func shellSegment(args string) string {
	var quote rune
	for i, c := range args {
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case strings.ContainsRune(";|&\n", c):
			return args[:i]
		}
	}
	return args
}

var sudoCommand = regexp.MustCompile(`(?i)\bsudo\b`)

const unattendedPublishReason = "Unattended Loop run: pushes, merges and releases always need your one-time approval. "
