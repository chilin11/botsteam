// Package depsaudit audits resolved registry dependencies against OSV. It never
// installs dependencies, executes a package manager, or writes project files.
package depsaudit

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"botsteam/internal/pluginkit"
)

type parser func([]byte) (parsed, error)

func parserFor(name string) (string, parser) {
	switch name {
	case "go.mod":
		return ecoGo, parseGoMod
	case "package-lock.json", "npm-shrinkwrap.json":
		return ecoNpm, parseNpmLock
	case "pnpm-lock.yaml":
		return ecoNpm, parsePnpmLock
	case "yarn.lock":
		return ecoNpm, parseYarnLock
	case "poetry.lock":
		return ecoPyPI, parsePoetryLock
	case "uv.lock":
		return ecoPyPI, parseUvLock
	case "Pipfile.lock":
		return ecoPyPI, parsePipfileLock
	case "Cargo.lock":
		return ecoCrates, parseCargoLock
	case "composer.lock":
		return ecoPackagist, parseComposerLock
	case "Gemfile.lock":
		return ecoRubyGems, parseGemfileLock
	case "gradle.lockfile":
		return ecoMaven, parseGradleLock
	case "pubspec.lock":
		return ecoPub, parsePubspecLock
	}
	if strings.HasPrefix(name, "requirements") && strings.HasSuffix(name, ".txt") {
		return ecoPyPI, parseRequirements
	}
	return "", nil
}

type fileInfo struct {
	Path      string `json:"path"`
	Ecosystem string `json:"ecosystem"`
	Packages  int    `json:"packages"`
}
type dependency struct {
	pkg
	Files []string
}
type inventory struct {
	Files        []fileInfo     `json:"files"`
	Packages     int            `json:"packages"`
	Ecosystems   map[string]int `json:"ecosystems"`
	Unsupported  []string       `json:"unsupported"`
	Truncated    bool           `json:"truncated"`
	Notes        []string       `json:"notes"`
	dependencies []dependency
}

func plural(n int, name string) string {
	if n != 1 {
		name += "s"
	}
	return fmt.Sprintf("%d %s", n, name)
}
func key(p pkg) string { return p.Ecosystem + "\x00" + p.Name + "\x00" + p.Version }

func collect(ctx pluginkit.Context, path string, includeDev bool) (inventory, error) {
	out := inventory{Files: []fileInfo{}, Ecosystems: map[string]int{}, Unsupported: []string{}, Notes: []string{}}
	root, err := pluginkit.Workspace(ctx)
	if err != nil {
		return out, err
	}
	defer root.Close()
	if path == "" {
		path = "."
	}
	rel, err := pluginkit.Rel(root, path)
	if err != nil {
		return out, err
	}
	st, err := root.Lstat(rel)
	if err != nil {
		return out, errors.New("project path is unavailable")
	}
	var candidates []string
	manifests := []string{}
	visit := func(rel string, _ int64) error {
		name := filepath.Base(rel)
		if _, parse := parserFor(name); parse != nil {
			if len(candidates) < 128 {
				candidates = append(candidates, rel)
			} else {
				out.Truncated = true
			}
		} else if name == "package.json" || name == "build.gradle" || name == "build.gradle.kts" || name == "pom.xml" || name == "pyproject.toml" {
			if len(manifests) < 100 {
				manifests = append(manifests, rel)
			}
		}
		return nil
	}
	if st.IsDir() {
		truncated, e := pluginkit.Walk(root, path, 5, 20000, visit)
		if e != nil {
			return out, e
		}
		out.Truncated = out.Truncated || truncated
	} else {
		if _, parse := parserFor(filepath.Base(rel)); parse == nil {
			return out, errors.New("supported lockfile or project directory required")
		}
		candidates = append(candidates, filepath.ToSlash(rel))
	}
	seen := map[string]*dependency{}
	dirs := map[string]bool{}
	bytesRead := 0
	for _, file := range candidates {
		ecosystem, parse := parserFor(filepath.Base(file))
		if bytesRead >= 64<<20 {
			out.Truncated = true
			out.Notes = append(out.Notes, "Total lockfile read limit (64 MiB) reached")
			break
		}
		raw, e := pluginkit.ReadFile(root, file, 32<<20)
		if e != nil {
			out.Unsupported = append(out.Unsupported, file+": "+e.Error())
			continue
		}
		bytesRead += len(raw)
		result, e := parse(raw)
		if e != nil {
			out.Unsupported = append(out.Unsupported, file+": cannot parse lockfile")
			continue
		}
		dirs[filepath.Dir(file)+"\x00"+ecosystem] = true
		count := 0
		for _, p := range result.pkgs {
			if !includeDev && p.Dev != nil && *p.Dev {
				continue
			}
			count++
			k := key(p)
			if prior := seen[k]; prior != nil {
				// Production wins; otherwise unknown must not become definitely dev-only.
				if p.Dev != nil && !*p.Dev {
					prior.Dev = devFlag(false)
				} else if p.Dev == nil && (prior.Dev == nil || *prior.Dev) {
					prior.Dev = nil
				}
				if len(prior.Files) < 32 && (len(prior.Files) == 0 || prior.Files[len(prior.Files)-1] != file) {
					prior.Files = append(prior.Files, file)
				}
				continue
			}
			if len(seen) >= 5000 {
				out.Truncated = true
				continue
			}
			seen[k] = &dependency{pkg: p, Files: []string{file}}
		}
		out.Files = append(out.Files, fileInfo{file, ecosystem, count})
		if result.skipped > 0 {
			out.Notes = append(out.Notes, file+": "+plural(result.skipped, "entry")+" without a resolved registry version skipped")
		}
		for _, note := range result.notes {
			if len(out.Notes) < 100 {
				out.Notes = append(out.Notes, file+": "+note)
			}
		}
		out.Truncated = out.Truncated || result.truncated
	}
	for _, file := range manifests {
		eco := ""
		switch filepath.Base(file) {
		case "package.json":
			eco = ecoNpm
		case "pyproject.toml":
			eco = ecoPyPI
		default:
			eco = ecoMaven
		}
		if !dirs[filepath.Dir(file)+"\x00"+eco] {
			out.Unsupported = append(out.Unsupported, file+": no supported resolved lockfile; version ranges are not audited")
		}
	}
	for _, k := range sortedKeys(seen) {
		d := *seen[k]
		out.dependencies = append(out.dependencies, d)
		out.Ecosystems[d.Ecosystem]++
	}
	out.Packages = len(out.dependencies)
	if out.Truncated {
		out.Notes = append(out.Notes, "Partial inventory: discovery or package limits reached; narrow path for full coverage")
	}
	sort.Strings(out.Unsupported)
	out.Notes = append(out.Notes, "Lockfile parsing is best-effort; unsupported entries are not proof of safety. Go directives name a minimum/requested toolchain, not the verified runtime.")
	return out, nil
}

// Tools returns the native tool handlers. All arguments are revalidated here
// even when a caller bypasses the host's manifest-schema gate.
func Tools() pluginkit.Tools {
	return pluginkit.Tools{
		"inventory": func(ctx pluginkit.Context, raw json.RawMessage) (any, error) {
			var args struct {
				Path string `json:"path"`
			}
			if err := pluginkit.DecodeArgs(raw, &args); err != nil {
				return nil, err
			}
			return collect(ctx, args.Path, true)
		},
		"scan":  scan,
		"query": query,
	}
}
