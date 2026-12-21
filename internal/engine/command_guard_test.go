package engine

import (
	"strings"
	"testing"
)

func TestLocalBashDetachGuidance(t *testing.T) {
	refused := map[string]string{
		"npm run dev &":                       "background job",
		"python3 -m http.server 8000 &  # bg": "background job",
		"cd web && (vite --port 5173 &)":      "background job",
		"nohup node server.js > log 2>&1":     "nohup",
		"PORT=3000 nohup npm start":           "nohup",
		"setsid python3 app.py":               "setsid",
		"cd app; exec setsid ./serve":         "setsid",
		"./serve & disown":                    "disown",
		"if true; then nohup ./x; fi":         "nohup",
		"sudo -E nohup ./x":                   "nohup",
	}
	for command, want := range refused {
		got := LocalBashDetachGuidance(command)
		if !strings.Contains(got, want) || !strings.Contains(got, "preview_service") {
			t.Errorf("%q: guidance %q, want mention of %q", command, got, want)
		}
	}
	allowed := []string{
		"go test ./... 2>&1 | tail -20",
		"make build && make test",
		"server & pid=$!; sleep 2; curl -fsS http://127.0.0.1:8000/; kill $pid",
		"a & b & wait",
		`echo "run nohup later &"`,
		"echo 'setsid &'",
		"git log --grep nohup",
		"grep -rn setsid internal | head",
		"ls # trailing comment &",
		"cmd |& tee log",
		"cat <<'EOF' > notes.txt\nnohup x &\nEOF\necho done",
		"printf 'x' >&2",
		"echo \\&",
	}
	for _, command := range allowed {
		if got := LocalBashDetachGuidance(command); got != "" {
			t.Errorf("%q refused: %s", command, got)
		}
	}
}
