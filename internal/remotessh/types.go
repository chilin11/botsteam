// Package remotessh provides application-owned SSH, SFTP bootstrap and a
// stateless, root-confined helper protocol. It never schedules work or grants
// permissions. Client platforms and remote execution capabilities are separate.
package remotessh

import (
	"botsteam/internal/search"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"botsteam/internal/credentialhost"
	"botsteam/internal/piruntime"
)

var (
	ErrCleanupUnknown  = piruntime.ErrCleanupUnknown
	ErrUnsupported     = errors.New("remote target unsupported")
	ErrConflict        = errors.New("file version conflict")
	ErrVersionRequired = errors.New("expected file version required")
	ErrEscape          = errors.New("path outside workspace or symlink/special file")
	ErrOffline         = errors.New("remote connection offline")
	// A Run's tool session is fenced after an interrupted call; the shared SSH
	// connection is unaffected, so this must not read as a disconnect.
	ErrToolSessionClosed = errors.New("this Run's SSH tool session was closed after an interrupted or timed-out call; the SSH connection itself may still be ready, so do not ask the user to reconnect. Finish this turn; continuing in a new turn starts a fresh session. The interrupted command was stopped and is not replayed")
	ErrNotFound          = errors.New("remote file not found")
	// ErrPermission is the SSH user's OS permission, never a workspace escape.
	ErrPermission = errors.New("permission denied for the SSH user")
	// ErrNotStarted is definitive: no remote process exists for this Run.
	ErrNotStarted = errors.New("remote Run not started")
	// ErrHelperOutdated means the installed helper predates a requested feature.
	ErrHelperOutdated = errors.New("remote helper is outdated; reconnect to reinstall it")
)

// Profile is an explicit application profile, never an ssh_config or command.
// Only one directly connected host is supported; no implicit agent/config lookup.
type Profile struct {
	ID          string `json:"id"`
	Hostname    string `json:"hostname"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	OS          string `json:"os"`           // explicit probe hint: linux, darwin, windows
	Arch        string `json:"arch"`         // amd64 or arm64
	Shell       string `json:"shell"`        // posix, cmd, powershell
	InstallPath string `json:"install_path"` // explicit absolute native private path
	SFTPPath    string `json:"sftp_path"`    // explicit mapping; must be verified by helper
}

// Credentials are borrowed only for Connect, copied into memory, then cleared.
// IdentityPath is explicit; neither HOME/.ssh nor SSH_AUTH_SOCK is consulted.
type Credentials struct {
	Password     []byte
	PrivateKey   []byte
	Passphrase   []byte
	IdentityPath string
}
type TrustChallenge struct {
	ChallengeID       string    `json:"challenge_id"`
	AttemptID         string    `json:"attempt_id"`
	Hop               int       `json:"hop"`
	Target            string    `json:"target"`
	Algorithm         string    `json:"algorithm"`
	Fingerprint       string    `json:"fingerprint"`
	KnownFingerprints []string  `json:"known_fingerprints"`
	ExpiresAt         time.Time `json:"expires_at"`
}
type TrustDecision struct {
	AttemptID, ChallengeID, Fingerprint string
	Accept                              bool
}
type ConnectionStatus struct {
	ID        string `json:"id"`
	ProfileID string `json:"profile_id"`
	Epoch     uint64 `json:"epoch"`
	Stage     string `json:"stage"`
	Reason    string `json:"reason,omitempty"`
	Platform  string `json:"platform"`
	// HostKey is the SHA256 fingerprint verified against the application trust store.
	HostKey         string          `json:"host_key,omitempty"`
	Challenge       *TrustChallenge `json:"challenge,omitempty"`
	Install         *InstallPlan    `json:"install,omitempty"`
	CredentialState string          `json:"credential_state,omitempty"`
}
type InstallPlan struct {
	ManifestHash string `json:"manifest_hash"`
	Platform     string `json:"platform"`
	PiURL        string `json:"pi_url"`
	PiSHA256     string `json:"pi_sha256"`
	HelperSHA256 string `json:"helper_sha256"`
	NativePath   string `json:"native_path"`
	SFTPPath     string `json:"sftp_path"`
	// Upgrade: the private install directory already holds an earlier helper
	// release of this App, so only a new verified helper version is missing.
	// A first install (missing directory) is never an upgrade.
	Upgrade bool `json:"upgrade,omitempty"`
}
type InstallConsent struct {
	ManifestHash string
	Platform     string
}

// Callback is bound by the local caller to the REAL Run identity. The helper
// supplies no task/project/Bot identity and cannot select local HTTP endpoints.
type RuntimeCallback func(ctx context.Context, kind string, body json.RawMessage) (json.RawMessage, error)
type Options struct {
	Credentials   *credentialhost.Host
	TrustFile     string // application-owned pins; parent directory must already be private
	AssetsDir     string // generated helper binaries + manifest.json (build-remote script)
	PiArchivesDir string // explicitly provisioned, fixed official archives; no auto-download
	OnStatus      func(ConnectionStatus)
	OnTrust       func(context.Context, TrustChallenge) (bool, error) // optional; otherwise RespondTrust
	// SupportedTargets names remote OS/arch:shell capabilities, independent of
	// client OS. Supporting a target is not a claim that every matrix cell was tested.
	SupportedTargets map[string]bool
	// ValidatedTargets is only for explicitly opted-in acceptance runs of exact
	// client->remote cells. An empty supported/acceptance configuration fails closed.
	ValidatedTargets map[string]string
	Timeout          time.Duration
}

type WorkspaceRef struct {
	Kind          string `json:"kind"`
	AuthorityID   string `json:"authority_id"`
	RemoteOS      string `json:"remote_os"`
	PathFlavor    string `json:"path_flavor"`
	CanonicalRoot string `json:"canonical_root"`
	RootIdentity  string `json:"root_identity"`
}
type FileEntry struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
	Size      int64  `json:"size"`
}
type FileSnapshot struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Version string `json:"version"`
}
type RuleSnapshot struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	SHA256  string `json:"sha256"`
}
type FileDiff struct {
	Before  string `json:"before"`
	After   string `json:"after"`
	Version string `json:"version"`
}
type WorkspaceIO interface {
	Ref() WorkspaceRef
	List(context.Context, string) ([]FileEntry, error)
	Read(context.Context, string) (FileSnapshot, error)
	Apply(context.Context, string, string, string) (FileSnapshot, error) // path, expected version, content
	Diff(context.Context, string, string) (FileDiff, error)              // path, proposed content; not repository scripts
	Rules(context.Context) ([]RuleSnapshot, error)
	// GitHead returns the HEAD blob for one path via fixed plumbing commands.
	GitHead(context.Context, string) (GitBaseline, error)
	Close() error
}

// MaxChunkBytes bounds one binary read so a base64 frame stays well inside the
// transport frame limit.
const MaxChunkBytes = 512 * 1024

// FileChunk is one raw byte range of a regular file for user downloads.
// Identity (device, inode, size, mtime) lets callers detect a file that changed
// between chunks; Mode carries permission bits so executables stay executable.
type FileChunk struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Identity string    `json:"identity"`
	Mode     uint32    `json:"mode"`
	Modified time.Time `json:"modified"`
	Offset   int64     `json:"offset"`
	Data     []byte    `json:"data"`
}

// ChunkReader reads raw bytes of one root-confined regular file (no symlinks or
// special files). It is optional so older helpers fail with a clear message.
type ChunkReader interface {
	ReadChunk(ctx context.Context, path string, offset int64, length int) (FileChunk, error)
}

// Searcher runs the bounded read-only grep/find tools on the helper. It is
// optional so older helpers fail with ErrHelperOutdated instead of a vague error.
type Searcher interface {
	Grep(ctx context.Context, req search.GrepRequest) (search.GrepResult, error)
	Find(ctx context.Context, req search.FindRequest) (search.FindResult, error)
}

// StartRequest contains only this Run's explicitly selected nonpersistent data.
// AgentSettings is nonsecret models/settings JSON. Provider secrets belong in
// Env only; session/auth/config discovery and remote plugins/MCP are disabled.
type StartRequest struct {
	RunHandle       string            `json:"run_handle"`
	RunNonce        string            `json:"run_nonce"`
	Workspace       WorkspaceRef      `json:"workspace"`
	SystemPrompt    string            `json:"system_prompt"`
	ProviderID      string            `json:"provider_id"`
	ModelID         string            `json:"model_id"`
	ThinkingLevel   string            `json:"thinking_level"`
	Env             map[string]string `json:"env"`
	AgentSettings   json.RawMessage   `json:"agent_settings,omitempty"`
	Extension       []byte            `json:"extension"`
	ExtensionSHA256 string            `json:"extension_sha256"`
	AllowedTools    []string          `json:"allowed_tools"`
	// Hooks carries only allowlisted, nonsecret Run identifiers (cache key,
	// session affinity, toolset); the helper maps them to fixed env.
	Hooks map[string]string `json:"hooks,omitempty"`
	// SessionKey/SessionID select private remote Pi history in the stable helper
	// base. SessionMustExist fails closed instead of resuming an empty history.
	SessionKey       string `json:"session_key,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	SessionMustExist bool   `json:"session_must_exist,omitempty"`
}
type CleanupReceipt struct {
	RunHandle               string `json:"run_handle"`
	Epoch                   uint64 `json:"epoch"`
	RunNonce                string `json:"run_nonce"`
	SupervisorInstance      string `json:"supervisor_instance"`
	HostBootIdentity        string `json:"host_boot_identity"`
	ProcessCreationIdentity string `json:"process_creation_identity"`
	Cleanup                 string `json:"cleanup"` // confirmed or unknown; never infer from channel close
	Exit                    string `json:"exit,omitempty"`
	// Drain reports whether every Pi event reached the client. An incomplete
	// drain (lost transport) never confirms or denies remote process cleanup.
	Drain string    `json:"drain,omitempty"`
	At    time.Time `json:"at"`
}

// HelperOptions is for cmd/botsteam-remote, never for an arbitrary daemon.
type HelperOptions struct {
	NativePath string
	Nonce      string
	Stdin      io.Reader
	Stdout     io.Writer
}

// FileGrantRequest goes to the local callback as kind="remote-file". The
// parent authorizes this exact operation and returns FileGrantResponse. It
// derives authority/root/Run/epoch itself, never from remote identity claims.
type FileGrantRequest struct {
	CallID          string `json:"call_id"`
	Operation       string `json:"operation"` // read, apply, list
	Path            string `json:"path"`
	ExpectedVersion string `json:"expected_version"`
	ContentSHA256   string `json:"content_sha256"`
}
type FileGrant struct {
	ID           string `json:"id"`
	RunHandle    string `json:"run_handle"`
	RunNonce     string `json:"run_nonce"`
	Epoch        uint64 `json:"epoch"`
	AuthorityID  string `json:"authority_id"`
	RootIdentity string `json:"root_identity"`
	FileGrantRequest
	ExpiresAt time.Time `json:"expires_at"`
}
type FileGrantResponse struct {
	Grant FileGrant `json:"grant"`
}
type FileExecution struct {
	GrantID string `json:"grant_id"`
	FileGrantRequest
	Content string `json:"content,omitempty"`
}
