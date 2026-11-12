package depsaudit

import (
	"bytes"
	"encoding/json"
	"errors"
	"iter"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// OSV ecosystem names.
const (
	ecoNpm       = "npm"
	ecoPyPI      = "PyPI"
	ecoGo        = "Go"
	ecoCrates    = "crates.io"
	ecoMaven     = "Maven"
	ecoRubyGems  = "RubyGems"
	ecoPackagist = "Packagist"
	ecoPub       = "Pub"
	ecoNuGet     = "NuGet"
)

const (
	maxNameLen     = 200
	maxVersionLen  = 100
	maxPkgsPerFile = 20000
)

// pkg is one resolved dependency. Dev is nil when the lockfile does not say.
type pkg struct {
	Ecosystem string
	Name      string
	Version   string
	Dev       *bool
}

// parsed is the outcome of one lockfile.
type parsed struct {
	pkgs      []pkg
	skipped   int      // entries without a concrete registry version
	notes     []string // remarks without any path; the caller prefixes the file
	truncated bool
}

var (
	errMalformedJSON = errors.New("malformed JSON")
	boolTrue         = true
	boolFalse        = false
	npmNameRe        = regexp.MustCompile(`^(@[^/@\s]+/)?[^/@\s]+$`)
	pypiSepRe        = regexp.MustCompile(`[-_.]+`)
	goReleaseRe      = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	reqPinRe         = regexp.MustCompile(`^([A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?)\s*(?:\[[^\]]*\])?\s*===?\s*([A-Za-z0-9][A-Za-z0-9._+!-]*)$`)
)

func devFlag(dev bool) *bool {
	if dev {
		return &boolTrue
	}
	return &boolFalse
}

func normalizePyPI(name string) string {
	return strings.ToLower(pypiSepRe.ReplaceAllString(name, "-"))
}

// cleanToken reports whether text is a plain printable token of 1..limit bytes.
func cleanToken(text string, limit int) bool {
	if text == "" || len(text) > limit || !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func startsWithDigit(text string) bool {
	return text != "" && text[0] >= '0' && text[0] <= '9'
}

// concreteVersion reports whether version is a single released version in the
// ecosystem's notation, as opposed to a range, tag, URL or path.
func concreteVersion(ecosystem, version string) bool {
	if !cleanToken(version, maxVersionLen) || strings.ContainsAny(version, "*<>=^~|,/:\"'") {
		return false
	}
	switch ecosystem {
	case ecoGo:
		return len(version) > 1 && version[0] == 'v' && startsWithDigit(version[1:])
	case ecoMaven, ecoNuGet:
		return true
	}
	return startsWithDigit(version)
}

// add records one package, or counts it as skipped when it is not a concrete
// registry release.
func (p *parsed) add(ecosystem, name, version string, dev *bool) bool {
	name, version = strings.TrimSpace(name), strings.TrimSpace(version)
	if ecosystem == ecoPyPI {
		name = normalizePyPI(name)
	}
	if !cleanToken(name, maxNameLen) || !concreteVersion(ecosystem, version) || ecosystem == ecoNpm && !npmNameRe.MatchString(name) {
		p.skipped++
		return false
	}
	if len(p.pkgs) >= maxPkgsPerFile {
		p.truncated = true
		return false
	}
	p.pkgs = append(p.pkgs, pkg{Ecosystem: ecosystem, Name: name, Version: version, Dev: dev})
	return true
}

// lines yields text lines without their terminator; CRLF is tolerated.
func lines(data []byte) iter.Seq[string] {
	return func(yield func(string) bool) {
		for raw := range bytes.Lines(data) {
			if !yield(string(bytes.TrimRight(raw, "\r\n"))) {
				return
			}
		}
	}
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}

// unquote trims blanks and one pair of matching quotes.
func unquote(text string) string {
	text = strings.TrimSpace(text)
	if len(text) >= 2 && (text[0] == '"' || text[0] == '\'') && text[len(text)-1] == text[0] {
		return text[1 : len(text)-1]
	}
	return text
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ---------------------------------------------------------------- go.mod

func parseGoMod(data []byte) (parsed, error) {
	var out parsed
	type module struct{ path, version string }
	var requires []module
	replaced := map[string]module{}
	local := map[string]bool{}
	goVersion, toolchain := "", ""

	handle := func(directive string, fields []string) {
		switch directive {
		case "require":
			if len(fields) >= 2 {
				requires = append(requires, module{unquote(fields[0]), fields[1]})
			} else if len(fields) == 1 {
				out.skipped++
			}
		case "replace":
			arrow := -1
			for i, field := range fields {
				if field == "=>" {
					arrow = i
					break
				}
			}
			if arrow < 1 || arrow > 2 || len(fields)-arrow-1 < 1 {
				return
			}
			key := unquote(fields[0])
			if arrow == 2 {
				key += "@" + fields[1]
			}
			if target := fields[arrow+1:]; len(target) >= 2 {
				replaced[key] = module{unquote(target[0]), target[1]}
			} else {
				local[key] = true
			}
		case "go":
			if len(fields) == 1 {
				goVersion = fields[0]
			}
		case "toolchain":
			if len(fields) == 1 {
				toolchain = strings.TrimPrefix(fields[0], "go")
			}
		}
	}

	block := ""
	for line := range lines(data) {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if block != "" {
			if fields[0] == ")" {
				block = ""
				continue
			}
			handle(block, fields)
			continue
		}
		if len(fields) == 2 && fields[1] == "(" {
			block = fields[0]
			continue
		}
		if len(fields) == 1 && strings.HasSuffix(fields[0], "(") && len(fields[0]) > 1 {
			block = strings.TrimSuffix(fields[0], "(")
			continue
		}
		handle(fields[0], fields[1:])
	}

	localSkipped := 0
	for _, module := range requires {
		versioned := module.path + "@" + module.version
		switch {
		case local[versioned] || local[module.path] && replaced[versioned].path == "":
			localSkipped++
			continue
		case replaced[versioned].path != "":
			module = replaced[versioned]
		case replaced[module.path].path != "":
			module = replaced[module.path]
		}
		out.add(ecoGo, module.path, module.version, nil)
	}
	if localSkipped > 0 {
		out.notes = append(out.notes, plural(localSkipped, "module")+" replaced by a local path not audited")
	}
	switch {
	case goReleaseRe.MatchString(toolchain):
		out.add(ecoGo, "stdlib", "v"+toolchain, nil)
	case goReleaseRe.MatchString(goVersion):
		out.add(ecoGo, "stdlib", "v"+goVersion, nil)
	case goVersion != "" || toolchain != "":
		out.notes = append(out.notes, "go/toolchain directive names no patch release (like 1.22.3); the Go standard library was not audited")
	}
	return out, nil
}

// ------------------------------------------------------ package-lock.json

type npmLockEntry struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Dev     bool   `json:"dev"`
	Link    bool   `json:"link"`
}

type npmLegacyEntry struct {
	Version      string                    `json:"version"`
	Dev          bool                      `json:"dev"`
	Dependencies map[string]npmLegacyEntry `json:"dependencies"`
}

func jsonPresent(raw json.RawMessage) bool {
	text := strings.TrimSpace(string(raw))
	return text != "" && text != "null" && text != "{}"
}

func parseNpmLock(data []byte) (parsed, error) {
	var out parsed
	var lock struct {
		Packages     json.RawMessage `json:"packages"`
		Dependencies json.RawMessage `json:"dependencies"`
	}
	if json.Unmarshal(data, &lock) != nil {
		return out, errMalformedJSON
	}
	if jsonPresent(lock.Packages) {
		var entries map[string]npmLockEntry
		if json.Unmarshal(lock.Packages, &entries) != nil {
			return out, errMalformedJSON
		}
		for _, key := range sortedKeys(entries) {
			entry := entries[key]
			at := strings.LastIndex(key, "node_modules/")
			if key == "" || entry.Link || at < 0 {
				continue // the root project, workspace links and workspace folders
			}
			name := key[at+len("node_modules/"):]
			if entry.Name != "" {
				name = entry.Name // npm alias: the folder is the alias
			}
			out.add(ecoNpm, name, entry.Version, devFlag(entry.Dev))
		}
		return out, nil
	}
	if !jsonPresent(lock.Dependencies) {
		return out, nil
	}
	var entries map[string]npmLegacyEntry
	if json.Unmarshal(lock.Dependencies, &entries) != nil {
		return out, errMalformedJSON
	}
	var walk func(entries map[string]npmLegacyEntry, depth int)
	walk = func(entries map[string]npmLegacyEntry, depth int) {
		for _, name := range sortedKeys(entries) {
			entry := entries[name]
			version := entry.Version
			if alias, ok := strings.CutPrefix(version, "npm:"); ok {
				if at := strings.LastIndexByte(alias, '@'); at > 0 {
					name, version = alias[:at], alias[at+1:]
				}
			}
			out.add(ecoNpm, name, version, devFlag(entry.Dev))
			if depth < 64 {
				walk(entry.Dependencies, depth+1)
			}
		}
	}
	walk(entries, 0)
	return out, nil
}

// --------------------------------------------------------- pnpm-lock.yaml

// yamlKey extracts the mapping key of a line such as `'@a/b@1.0.0':` or
// `/a/1.0.0: {}`.
func yamlKey(body string) (string, bool) {
	if body == "" {
		return "", false
	}
	if quote := body[0]; quote == '\'' || quote == '"' {
		end := strings.IndexByte(body[1:], quote)
		if end < 0 || !strings.HasPrefix(body[end+2:], ":") {
			return "", false
		}
		return body[1 : end+1], true
	}
	if key, ok := strings.CutSuffix(body, ":"); ok {
		return key, true
	}
	if i := strings.Index(body, ": "); i > 0 {
		return body[:i], true
	}
	return "", false
}

// pnpmKey splits a `packages:` key of lockfile versions 5, 6 and 9.
func pnpmKey(key string, major int) (name, version string, ok bool) {
	slash := strings.HasPrefix(key, "/")
	key = strings.TrimPrefix(key, "/")
	if i := strings.IndexByte(key, '('); i >= 0 {
		key = key[:i]
	}
	pathStyle := major > 0 && major < 6
	if major == 0 && slash {
		if i := strings.LastIndexByte(key, '/'); i > 0 && startsWithDigit(key[i+1:]) {
			pathStyle = true
		}
	}
	if pathStyle {
		i := strings.LastIndexByte(key, '/')
		if i <= 0 {
			return "", "", false
		}
		name, version = key[:i], key[i+1:]
		if j := strings.IndexByte(version, '_'); j >= 0 {
			version = version[:j]
		}
	} else {
		i := strings.LastIndexByte(key, '@')
		if i <= 0 {
			return "", "", false
		}
		name, version = key[:i], key[i+1:]
		if j := strings.IndexByte(version, '_'); j >= 0 {
			version = version[:j]
		}
	}
	return name, version, name != "" && version != ""
}

func parsePnpmLock(data []byte) (parsed, error) {
	var out parsed
	major, inPackages, current := 0, false, -1
	for line := range lines(data) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := indentOf(line)
		body := line[indent:]
		if strings.HasPrefix(body, "#") {
			continue
		}
		if indent == 0 {
			inPackages, current = strings.TrimSpace(body) == "packages:", -1
			if value, ok := strings.CutPrefix(body, "lockfileVersion:"); ok {
				major = 0
				for _, r := range unquote(value) {
					if r < '0' || r > '9' || major > 99 {
						break
					}
					major = major*10 + int(r-'0')
				}
			}
			continue
		}
		if !inPackages {
			continue
		}
		if indent == 2 {
			current = -1
			key, ok := yamlKey(body)
			if !ok {
				continue
			}
			name, version, ok := pnpmKey(key, major)
			if !ok {
				out.skipped++
				continue
			}
			if out.add(ecoNpm, name, version, nil) {
				current = len(out.pkgs) - 1
			}
			continue
		}
		if indent == 4 && current >= 0 {
			if value, ok := strings.CutPrefix(body, "dev:"); ok {
				switch strings.TrimSpace(value) {
				case "true":
					out.pkgs[current].Dev = &boolTrue
				case "false":
					out.pkgs[current].Dev = &boolFalse
				}
			}
		}
	}
	return out, nil
}

// -------------------------------------------------------------- yarn.lock

const (
	yarnRegistry = iota
	yarnIgnore   // __metadata, workspaces, patches, links: nothing to audit
	yarnForeign  // git, URL, file: not a registry release
)

// yarnSpec splits `name@range`, `name@npm:range` or `alias@npm:real@range`.
func yarnSpec(spec string) (name string, kind int) {
	spec = strings.TrimLeft(strings.TrimSpace(spec), `"'`)
	if len(spec) < 2 {
		return "", yarnIgnore
	}
	at := strings.IndexByte(spec[1:], '@')
	if at < 0 {
		return "", yarnIgnore
	}
	name, rest := spec[:at+1], strings.TrimRight(spec[at+2:], `"'`)
	for _, protocol := range []string{"workspace:", "portal:", "link:", "patch:", "exec:"} {
		if strings.HasPrefix(rest, protocol) {
			return "", yarnIgnore
		}
	}
	if real, ok := strings.CutPrefix(rest, "npm:"); ok {
		if len(real) > 1 {
			if i := strings.IndexByte(real[1:], '@'); i >= 0 {
				name = real[:i+1]
			}
		}
		return name, yarnRegistry
	}
	if strings.ContainsAny(rest, ":/") {
		return "", yarnForeign
	}
	return name, yarnRegistry
}

func parseYarnLock(data []byte) (parsed, error) {
	var out parsed
	name, version, kind, open := "", "", yarnIgnore, false
	flush := func() {
		if open {
			switch {
			case kind == yarnForeign:
				out.skipped++
			case kind == yarnRegistry:
				out.add(ecoNpm, name, version, nil)
			}
		}
		name, version, kind, open = "", "", yarnIgnore, false
	}
	for line := range lines(data) {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			flush()
			header, ok := strings.CutSuffix(strings.TrimSpace(line), ":")
			if !ok {
				continue
			}
			name, kind = yarnSpec(header)
			open = true
			continue
		}
		if !open || indentOf(line) != 2 {
			continue
		}
		body := line[2:]
		if value, ok := strings.CutPrefix(body, "version"); ok && value != "" && (value[0] == ' ' || value[0] == ':') {
			version = unquote(strings.TrimPrefix(strings.TrimSpace(value), ":"))
		} else if value, ok := strings.CutPrefix(body, "resolution:"); ok && kind == yarnRegistry {
			// Berry: the resolution names the real package of an alias.
			if resolved, resolvedKind := yarnSpec(unquote(value)); resolvedKind == yarnRegistry && resolved != "" {
				name = resolved
			} else if resolvedKind == yarnForeign {
				kind = yarnForeign
			}
		}
	}
	flush()
	return out, nil
}

// ------------------------------------------------------- requirements.txt

func parseRequirements(data []byte) (parsed, error) {
	var out parsed
	unpinned := 0
	pending := ""
	handle := func(line string) {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			return
		}
		for _, marker := range []string{" #", "\t#"} {
			if i := strings.Index(line, marker); i >= 0 {
				line = line[:i]
			}
		}
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "-") {
			return // options: -r, -c, -e, --index-url, --hash
		}
		for _, marker := range []string{" --", "\t--", ";"} {
			if i := strings.Index(line, marker); i >= 0 {
				line = line[:i]
			}
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return
		}
		match := reqPinRe.FindStringSubmatch(line)
		if match == nil || strings.Contains(line, "://") {
			unpinned++
			return
		}
		out.add(ecoPyPI, match[1], match[2], nil)
	}
	for line := range lines(data) {
		if joined, ok := strings.CutSuffix(line, "\\"); ok {
			if len(pending) < 1<<20 {
				pending += joined + " "
			}
			continue
		}
		handle(pending + line)
		pending = ""
	}
	if pending != "" {
		handle(pending)
	}
	out.skipped += unpinned
	return out, nil
}

// ----------------------------------------------------------- Pipfile.lock

func parsePipfileLock(data []byte) (parsed, error) {
	var out parsed
	var lock map[string]json.RawMessage
	if json.Unmarshal(data, &lock) != nil {
		return out, errMalformedJSON
	}
	for _, section := range []string{"default", "develop"} {
		if !jsonPresent(lock[section]) {
			continue
		}
		var entries map[string]json.RawMessage
		if json.Unmarshal(lock[section], &entries) != nil {
			return out, errMalformedJSON
		}
		for _, name := range sortedKeys(entries) {
			var entry struct {
				Version string `json:"version"`
			}
			if json.Unmarshal(entries[name], &entry) != nil || !strings.HasPrefix(entry.Version, "==") {
				out.skipped++
				continue
			}
			out.add(ecoPyPI, name, strings.TrimPrefix(entry.Version, "=="), devFlag(section == "develop"))
		}
	}
	return out, nil
}

// ---------------------------------------------------------- composer.lock

func parseComposerLock(data []byte) (parsed, error) {
	var out parsed
	type entry struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	var lock struct {
		Packages    []entry `json:"packages"`
		PackagesDev []entry `json:"packages-dev"`
	}
	if json.Unmarshal(data, &lock) != nil {
		return out, errMalformedJSON
	}
	for i, list := range [][]entry{lock.Packages, lock.PackagesDev} {
		for _, entry := range list {
			version := entry.Version
			if len(version) > 1 && (version[0] == 'v' || version[0] == 'V') && startsWithDigit(version[1:]) {
				version = version[1:]
			}
			out.add(ecoPackagist, entry.Name, version, devFlag(i == 1))
		}
	}
	return out, nil
}

// ----------------------------------------------------------- Gemfile.lock

func parseGemfileLock(data []byte) (parsed, error) {
	var out parsed
	section, inSpecs := "", false
	for line := range lines(data) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line[0] != ' ' {
			section, inSpecs = strings.TrimSpace(line), false
			continue
		}
		if section != "GEM" {
			continue
		}
		if strings.TrimRight(line, " ") == "  specs:" {
			inSpecs = true
			continue
		}
		if !inSpecs || indentOf(line) != 4 {
			continue
		}
		body := strings.TrimRight(line[4:], " ")
		open := strings.Index(body, " (")
		if open <= 0 || !strings.HasSuffix(body, ")") {
			out.skipped++
			continue
		}
		version := body[open+2 : len(body)-1]
		if i := strings.IndexByte(version, '-'); i > 0 {
			version = version[:i] // platform suffix such as -x86_64-linux
		}
		out.add(ecoRubyGems, body[:open], version, nil)
	}
	return out, nil
}

// -------------------------------------------------------- gradle.lockfile

func parseGradleLock(data []byte) (parsed, error) {
	var out parsed
	for line := range lines(data) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		coordinate, configurations, _ := strings.Cut(line, "=")
		parts := strings.Split(coordinate, ":")
		if len(parts) != 3 {
			if coordinate != "empty" {
				out.skipped++
			}
			continue
		}
		var dev *bool
		if configurations != "" {
			onlyTest := true
			for _, configuration := range strings.Split(configurations, ",") {
				if !strings.Contains(strings.ToLower(configuration), "test") {
					onlyTest = false
					break
				}
			}
			dev = devFlag(onlyTest)
		}
		out.add(ecoMaven, parts[0]+":"+parts[1], parts[2], dev)
	}
	return out, nil
}

// ----------------------------------------------------------- pubspec.lock

func parsePubspecLock(data []byte) (parsed, error) {
	var out parsed
	var key, name, source, version, dependency string
	inPackages, open := false, false
	flush := func() {
		if open {
			switch source {
			case "hosted":
				if name == "" {
					name = key
				}
				var dev *bool
				switch dependency {
				case "direct dev":
					dev = &boolTrue
				case "direct main":
					dev = &boolFalse
				}
				out.add(ecoPub, name, version, dev)
			case "git":
				out.skipped++
			}
		}
		key, name, source, version, dependency, open = "", "", "", "", "", false
	}
	for line := range lines(data) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := indentOf(line)
		body := line[indent:]
		if strings.HasPrefix(body, "#") {
			continue
		}
		switch {
		case indent == 0:
			flush()
			inPackages = strings.TrimSpace(body) == "packages:"
		case !inPackages:
		case indent == 2:
			flush()
			if entry, ok := yamlKey(strings.TrimRight(body, " ")); ok {
				key, open = entry, true
			}
		case indent == 4 || indent == 6:
			field, value, ok := strings.Cut(body, ":")
			if !ok || !open {
				continue
			}
			value = unquote(value)
			switch {
			case indent == 4 && field == "dependency":
				dependency = value
			case indent == 4 && field == "source":
				source = value
			case indent == 4 && field == "version":
				version = value
			case indent == 6 && field == "name":
				name = value
			}
		}
	}
	flush()
	return out, nil
}
