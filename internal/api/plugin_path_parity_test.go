package api

import (
	"testing"

	"botsteam/internal/pluginkit"
)

// Official plugins read project files through pluginkit; they must refuse
// exactly the paths the workbench file API refuses.
func TestPluginProtectedPathParity(t *testing.T) {
	for _, name := range []string{
		"main.go", "docs/report.docx", "src/.env", ".env.production", "a/.ENV.local", ".git/config", "x/.git", ".botsteam/botsteam.db",
		".pi/agent", ".ssh/id_rsa", ".aws/credentials", ".gnupg/key", "auth.json", "cfg/models.json", "models-store.json",
		"credentials", "credentials.json", "Credentials.JSON", "data/app.db", "data/app.DB-wal", "app.db-shm", "tls/server.pem",
		"tls/server.key", "cert.p12", "cert.pfx", "Library/Application Support/BotsTeam/x", ".config/botsteam/x", "botsteam/main.go",
		"share/BotsTeam", "roaming/botsteam", "local/botsteam/a", "environment.md", "keys.txt", "db/schema.sql", "package-lock.json",
	} {
		if got, want := pluginkit.Protected(name), blockedPath(name); got != want {
			t.Errorf("%q: pluginkit.Protected=%v, blockedPath=%v", name, got, want)
		}
	}
}
