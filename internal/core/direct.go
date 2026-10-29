package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// DirectorylessProjectID is a private, path-safe identity, not a workspace path.
func DirectorylessProjectID(employeeID string) string {
	h := sha256.Sum256([]byte(employeeID))
	return "direct_" + hex.EncodeToString(h[:16])
}

// IsDirectorylessProject deliberately does not reinterpret legacy empty roots.
func IsDirectorylessProject(p *Project) bool {
	return p != nil && p.RootPath == "" && p.Mode == ModeDirect && p.DefaultEmployeeID != "" && p.ID == DirectorylessProjectID(p.DefaultEmployeeID)
}

// DirectorylessSessionGeneration fences persisted Pi history after attachment.
// Missing generation is the initial conversation, never a random per-run CWD.
func DirectorylessSessionGeneration(p *Project) string {
	var settings struct {
		Generation string `json:"direct_session_generation"`
	}
	if p != nil {
		_ = json.Unmarshal([]byte(p.SettingsJSON), &settings)
	}
	return settings.Generation
}
