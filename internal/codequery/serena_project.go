package codequery

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// Keep Serena's project configuration outside the repository. Launch only the
// language needed for a file-scoped query; otherwise a missing unrelated LSP in
// a mixed project can prevent even Python symbol lookup. For a workspace-wide
// search, Serena detects the primary language (prefer the managed Python LSP).
func serenaProject(root, tmp, meta string, p plan, dirs []string) error {
	cfg := map[string]any{"projects": []string{}, "trusted_project_path_patterns": []string{}, "project_serena_folder_location": meta}
	languages := map[string]string{".go": "go", ".py": "python", ".pyi": "python", ".js": "typescript", ".jsx": "typescript", ".ts": "typescript", ".tsx": "typescript", ".rs": "rust", ".java": "java", ".kt": "kotlin", ".c": "cpp", ".cpp": "cpp", ".h": "cpp", ".cs": "csharp", ".rb": "ruby", ".php": "php", ".swift": "swift"}
	file, _ := p.args["relative_path"].(string)
	lang := languages[strings.ToLower(filepath.Ext(file))]
	if ty, err := findExecutable(root, dirs, "ty"); err == nil {
		cfg["ls_specific_settings"] = map[string]any{"python_ty": map[string]string{"ls_path": ty}}
		cfg["ls_priorities"] = map[string]int{"python": 0, "python_ty": 2}
		if lang == "python" {
			lang = "python_ty"
		}
	}
	if err := os.Mkdir(meta, 0700); err != nil {
		return err
	}
	if lang != "" {
		conf, _ := json.Marshal(map[string]any{"project_name": "codequery", "read_only": true, "language_servers": []string{lang}})
		if err := os.WriteFile(filepath.Join(meta, "project.yml"), conf, 0600); err != nil {
			return err
		}
	}
	data, _ := json.Marshal(cfg)
	return os.WriteFile(filepath.Join(tmp, "serena_config.yml"), data, 0600)
}
