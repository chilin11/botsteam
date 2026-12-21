package api

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"botsteam/internal/core"
	"botsteam/internal/engine"
	"botsteam/internal/permissions"
)

func (s *Server) ReviewProbe(ctx context.Context, t *core.Task, root string, visit func() error) error {
	if s == nil || ctx.Err() != nil {
		return errors.New("review host unavailable")
	}
	release, ok := s.publications.Begin()
	if !ok {
		return errors.New("workspace changing")
	}
	leave, ok := s.workspaceGate.enter(workspaceClaim{project: t.ProjectID, review: true, roots: []string{root}})
	release()
	if !ok {
		return errors.New("workspace busy")
	}
	defer leave()
	st := localPreviews.Status("local:" + t.ProjectID)
	if st.Running || st.Cleanup == "unknown" {
		return errors.New("workspace preview active")
	}
	engine.ProvideReviewRenderer(ctx, s.renderReview)
	return visit()
}

func (s *Server) renderReview(root, path string, before, after []byte) (string, string) {
	if !utf8.ValidString(path) || !validTurnPatchPath(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 || s.allowedFile(root, path) != nil {
		return "", "private"
	}
	if permissions.ClassifyPath(path) != permissions.PathNormal || privatePath.MatchString(path) || auditSecret(path) || credentialLine.MatchString(path) || opaqueToken.MatchString(path) {
		return "", "private"
	}
	if before == nil && after == nil {
		return "", ""
	}
	if !isText(before) || !isText(after) {
		return "", "binary"
	}
	for _, raw := range [][]byte{before, after} {
		if credentialLine.Match(raw) || opaqueToken.Match(raw) || auditSecret(string(raw)) {
			return "", "private"
		}
	}
	text, _, _, ok := unifiedDiff(splitLines(string(before)), splitLines(string(after)))
	if !ok {
		return "", "limit"
	}
	if credentialLine.MatchString(text) || auditSecret(text) {
		return "", "private"
	}
	return text, ""
}
