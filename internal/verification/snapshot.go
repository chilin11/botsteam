// Package verification fingerprints private, executor-observed process receipts.
package verification

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"botsteam/internal/permissions"
	"botsteam/internal/safefile"
)

// Digest length-frames each field, including absent vs empty arguments.
func Digest(fields ...string) string {
	h := sha256.New()
	for _, s := range fields {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(len(s)))
		h.Write(b[:])
		io.WriteString(h, s)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func validDigest(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func EnvironmentDigest(toolchain string, env map[string]string) string {
	fields := []string{"env-v1", toolchain}
	for _, key := range strings.Fields("PATH GOOS GOARCH GOAMD64 GOARM GOARM64 GO386 GOEXPERIMENT CGO_ENABLED CC CXX CGO_CFLAGS CGO_CPPFLAGS CGO_CXXFLAGS CGO_LDFLAGS GOFLAGS GOTOOLCHAIN GOENV GOROOT GOPATH GOMODCACHE GOCACHE GOWORK GOPROXY GOSUMDB GOMAXPROCS GODEBUG NODE_ENV NODE_OPTIONS NODE_PATH npm_config_offline npm_config_ignore_scripts npm_config_omit CI LANG LC_ALL TZ") {
		if v, ok := env[key]; ok {
			fields = append(fields, key, v)
		}
	}
	return Digest(fields...)
}

var (
	shell    = regexp.MustCompile(`[^a-zA-Z0-9_./= -]`)
	pkg      = regexp.MustCompile(`^(\.|\./(\.\.\.|[a-zA-Z0-9_][a-zA-Z0-9_-]*(/[a-zA-Z0-9_][a-zA-Z0-9_-]*)*(/\.\.\.)?))$`)
	nodeTest = regexp.MustCompile(`^(scripts|desktop)/[a-zA-Z0-9_-]+\.test\.(js|cjs|mjs)$`)
	testName = regexp.MustCompile(`^-run=[A-Za-z0-9_]+$`)
)

// Classify returns an exclusion reason. An empty reason only admits a command
// for further checks; test code and npm scripts are not inherently pure.
func Classify(command string) string {
	if shell.MatchString(command) {
		return "shell_syntax"
	}
	a := strings.Fields(command)
	if len(a) < 2 {
		return "command_not_allowed"
	}
	switch a[0] {
	case "sudo", "curl", "wget", "ssh", "psql", "mysql":
		return "external_state"
	case "npm":
		if command == "npm run check" {
			return ""
		}
	case "node":
		if len(a) >= 5 && a[1] == "--test" && a[2] == "--require" && a[3] == "./scripts/test-network-guard.cjs" {
			for _, p := range a[4:] {
				if !nodeTest.MatchString(p) {
					return "command_not_allowed"
				}
			}
			return ""
		}
	case "go":
		if a[1] != "test" && a[1] != "vet" {
			break
		}
		for _, v := range a[2:] {
			if pkg.MatchString(v) || a[1] == "test" && (v == "-race" || v == "-short" || v == "-count=1" || testName.MatchString(v)) {
				continue
			}
			return "command_not_allowed"
		}
		return ""
	}
	return "command_not_allowed"
}

// Inputs must come from the execution host, never from tool arguments. Identity
// includes root identity, binding generation, authority/epoch and permissions.
// ClosedInputs attests all non-tree inputs are pinned (including dependencies,
// executable resolution, stdin and env outside the whitelist). WriteEpoch is
// a trusted mutation counter or exclusive lease, not a timestamp or Git HEAD.
type Inputs struct {
	Identity, Command, CWD, Toolchain    string            `json:"-"`
	Environment                          map[string]string `json:"-"`
	ExternalDependencies, StdinDigest    string            `json:"-"`
	ClosedInputs, Offline, Deterministic bool              `json:"-"`
	WriteEpoch                           string            `json:"-"`
}

type Snapshot struct {
	WorkspaceIdentity, ScopeDigest, DependencyDigest, EnvironmentDigest, CommandDigest, InputDigest string
	WriteEpoch                                                                                      string
	InvalidationReason                                                                              string
}

// ProcessSnapshot identifies an execution without claiming to have observed
// its inputs. A write-isolated launcher alone cannot attest to offline tests.
func ProcessSnapshot(root, identity, command string) Snapshot {
	return Snapshot{
		WorkspaceIdentity:  Digest("workspace-v1", Digest(root, identity)),
		CommandDigest:      Digest("command-v1", command, "."),
		InvalidationReason: "external_state",
	}
}

// Fingerprint is shared by local and remote samplers. Both tree arguments are
// SHA-256 digests of complete, canonical manifests, never caller-supplied paths.
func Fingerprint(in Inputs, tree, dependencies string) Snapshot {
	s := Snapshot{
		WorkspaceIdentity:  Digest("workspace-v1", in.Identity),
		ScopeDigest:        tree,
		DependencyDigest:   Digest("dependencies-v1", dependencies, in.ExternalDependencies),
		EnvironmentDigest:  EnvironmentDigest(in.Toolchain, in.Environment),
		CommandDigest:      Digest("command-v1", in.Command, in.CWD),
		WriteEpoch:         Digest("write-epoch-v1", in.WriteEpoch),
		InvalidationReason: Classify(in.Command),
	}
	s.InputDigest = Digest("input-v1", s.WorkspaceIdentity, s.ScopeDigest, s.DependencyDigest, s.EnvironmentDigest, s.CommandDigest, in.StdinDigest)
	switch {
	case s.InvalidationReason != "":
		return s
	case !in.Offline || !in.Deterministic:
		s.InvalidationReason = "external_state"
	case !in.ClosedInputs || in.Identity == "" || in.Toolchain == "" || in.Environment == nil || !validDigest(tree) || !validDigest(dependencies) || in.StdinDigest != "" && !validDigest(in.StdinDigest) || in.ExternalDependencies != "" && !validDigest(in.ExternalDependencies):
		s.InvalidationReason = "incomplete_inputs"
	case !safePath(in.CWD):
		s.InvalidationReason = "unsafe_path"
	case in.WriteEpoch == "":
		s.InvalidationReason = "writes_untracked"
	}
	return s
}

func safePath(p string) bool {
	return fs.ValidPath(p) && !strings.ContainsAny(p, "\\:\x00") && permissions.ClassifyPath(p) == permissions.PathNormal
}

func dependency(name string) bool {
	switch strings.ToLower(path.Base(name)) {
	case "go.mod", "go.sum", "go.work", "go.work.sum", "package.json", "package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml", "tsconfig.json", "gradle.properties", "settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts", "cargo.toml", "cargo.lock", "pyproject.toml", "requirements.txt":
		return true
	}
	return strings.HasSuffix(name, ".lock") || strings.Contains(path.Base(name), ".config.")
}

var errIncomplete = errors.New("verification snapshot incomplete")

// Sample hashes the full frozen root (including ignored and untracked inputs),
// excluding only reserved VCS and application metadata. No partial manifests.
func Sample(ctx context.Context, root string, in Inputs) (Snapshot, error) {
	fail := func(reason string) (Snapshot, error) { return Snapshot{InvalidationReason: reason}, errIncomplete }
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || permissions.ClassifyPath(root) != permissions.PathNormal || !safePath(in.CWD) {
		return fail("unsafe_path")
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil || canonical != root {
		return fail("unsafe_path")
	}
	if in.Identity != "" {
		in.Identity = Digest(root, in.Identity)
	}
	st, err := os.Lstat(root)
	if err != nil || !st.IsDir() {
		return fail("unsafe_path")
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return fail("snapshot_incomplete")
	}
	defer r.Close()
	var foundCWD bool
	all, deps := []string{"tree-v1"}, []string{"deps-v1"}
	remaining := int64(512 << 20)
	reason := "snapshot_incomplete"
	err = fs.WalkDir(r.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil || len(all) > 100000 {
			return errIncomplete
		}
		if d.Type()&os.ModeSymlink != 0 {
			reason = "unsafe_path"
			return errIncomplete
		}
		if p == ".git" || p == ".botsteam" || p == ".pi" {
			if d.IsDir() {
				return fs.SkipDir
			}
			if d.Type().IsRegular() {
				return nil
			}
			return errIncomplete
		}
		if !safePath(p) {
			reason = "unsafe_path"
			return errIncomplete
		}
		before, err := r.Lstat(p)
		if err != nil || d.IsDir() != before.IsDir() {
			return errIncomplete
		}
		var content string
		if before.IsDir() {
			if p == in.CWD {
				foundCWD = true
			}
			content = "directory"
		} else {
			if !before.Mode().IsRegular() || before.Size() > remaining {
				return errIncomplete
			}
			f, err := safefile.OpenRegular(r, p)
			if err != nil {
				return errIncomplete
			}
			defer f.Close()
			h := sha256.New()
			n, err := io.Copy(h, io.LimitReader(f, before.Size()+1))
			if err != nil || n != before.Size() {
				return errIncomplete
			}
			remaining -= n
			after, err := r.Lstat(p)
			if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
				return errIncomplete
			}
			content = hex.EncodeToString(h.Sum(nil))
		}
		item := Digest(p, strconv.FormatUint(uint64(before.Mode()), 10), content)
		all = append(all, item)
		if dependency(p) {
			deps = append(deps, item)
		}
		return nil
	})
	end, statErr := os.Lstat(root)
	opened, openErr := r.Stat(".")
	if err != nil || statErr != nil || openErr != nil || !os.SameFile(st, end) || !os.SameFile(st, opened) {
		return fail(reason)
	}
	if !foundCWD {
		return fail("unsafe_path")
	}
	slices.Sort(all)
	slices.Sort(deps)
	return Fingerprint(in, Digest(all...), Digest(deps...)), nil
}
