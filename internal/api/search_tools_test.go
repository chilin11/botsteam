package api

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestBlockedPathAppDataOnly(t *testing.T) {
	for name, want := range map[string]bool{
		"android/app/src/main/java/com/chi/botsteam/android/Main.java": false,
		"botsteam/README.md":                     false,
		"Library/Application Support/BotsTeam/x": true,
		".config/botsteam/settings":              true,
		".local/share/BotsTeam/logs":             true,
		"AppData/Roaming/BotsTeam/Desktop/Prefs": true,
		"src/.env.local":                         true,
		"pkg/.git/config":                        true,
		"data/app.db":                            true,
		"internal/api/files.go":                  false,
	} {
		if got := blockedPath(name); got != want {
			t.Errorf("blockedPath(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestSearchHideWithholdsDataDir(t *testing.T) {
	root := t.TempDir()
	s := &Server{services: Services{DataDir: filepath.Join(root, "var", "app")}}
	hide := s.searchHide(root)
	for rel, want := range map[string]bool{"var/app": true, "var/app/log.txt": true, "VAR/APP/log.txt": runtime.GOOS == "windows", "var/apple": false, "src/main.go": false, ".ssh/id": true} {
		if got := hide(rel, false); got != want {
			t.Errorf("hide(%q) = %v, want %v", rel, got, want)
		}
	}
}
