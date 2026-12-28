package acp

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"botsteam/internal/piruntime"
	_ "github.com/mattn/go-sqlite3"
)

// agy reports some upstream failures (quota, 403 ToS, account verification)
// as a normal end_turn; the real outcome is an error step in its own local
// session database. Read-only, local, this session's file only (T3 Code does
// the same). Step 17 = CORTEX_STEP_TYPE_ERROR_MESSAGE.
const errorStepType = 17

var safeSessionID = regexp.MustCompile(`^[\w-]{1,128}$`)

// Claude rejects a saved thinking block without a valid signature. The block
// stays in agy's native history, so every later prompt to that session fails
// the same way (seen by T3 Code); the next turn must open a fresh session.
var invalidThinkingSignature = regexp.MustCompile("\\bmessages\\.\\d+\\.content\\.\\d+(?:\\.thinking\\.signature: Field required|: Invalid `signature` in `thinking` block)")

func (m *Manager) sessionDB(sessionID string) string {
	if !safeSessionID.MatchString(sessionID) {
		return ""
	}
	path := filepath.Join(m.profileDir(), m.appDataDir(), "conversations", sessionID+".db")
	if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
		return path
	}
	return ""
}

func openSteps(path string) (*sql.DB, bool) {
	if path == "" {
		return nil, false
	}
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro&_busy_timeout=2000")
	if err != nil {
		return nil, false
	}
	var n int
	if db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='steps'`).Scan(&n) != nil || n == 0 {
		db.Close()
		return nil, false
	}
	return db, true
}

// lastStepIndex returns the newest step index before a prompt (-1 when none).
func (m *Manager) lastStepIndex(sessionID string) int64 {
	db, ok := openSteps(m.sessionDB(sessionID))
	if !ok {
		return -1
	}
	defer db.Close()
	var idx sql.NullInt64
	if db.QueryRow(`SELECT max(idx) FROM steps`).Scan(&idx) != nil || !idx.Valid {
		return -1
	}
	return idx.Int64
}

// turnError returns agy's error text when the turn's last new step is an error.
func (m *Manager) turnError(sessionID string, after int64) string {
	db, ok := openSteps(m.sessionDB(sessionID))
	if !ok {
		return ""
	}
	defer db.Close()
	var kind int
	var payload []byte
	if db.QueryRow(`SELECT step_type, substr(step_payload, 1, 16384) FROM steps WHERE idx > ? ORDER BY idx DESC LIMIT 1`, after).Scan(&kind, &payload) != nil || kind != errorStepType {
		return ""
	}
	text := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) || r == '\n' {
			return r
		}
		return ' '
	}, string(payload))
	if text = strings.TrimSpace(text); text == "" {
		text = "Antigravity stopped this turn because of an error"
	}
	return bound(text, 4096)
}

const suspensionMessage = "403 TOS_VIOLATION: Antigravity disabled this account for a Terms of Service violation"

var tosReason = regexp.MustCompile(`(?i)(^\s*|\b(?:reason|code|status|desc|message|error)["']?\s*[:=]\s*["']?|\b(?:403|PERMISSION_DENIED)\s*[:,-]?\s*)TOS_VIOLATION(?:$|[\s:;,"'}\])])`)

func tosText(s string) bool {
	return tosReason.MatchString(s) || strings.Contains(strings.ToLower(s), "service has been disabled in this account for violation of terms of service")
}

// Inspect official diagnostics, not arbitrary echoed RPC params or metadata.
func tosRPC(e *RPCError) bool {
	if tosText(e.Message) {
		return true
	}
	var data any
	return json.Unmarshal(e.Data, &data) == nil && tosData(data)
}

func tosData(v any) bool {
	switch x := v.(type) {
	case string:
		return tosText(x)
	case []any:
		for _, item := range x {
			if tosData(item) {
				return true
			}
		}
	case map[string]any:
		for _, k := range []string{"reason", "message", "error", "errors", "details", "data", "status", "code"} {
			if tosData(x[k]) {
				return true
			}
		}
	}
	return false
}

var creditBanner = regexp.MustCompile(`(?i)^(?:⚠\x{fe0f}?\s*)?` + piruntime.LowAICredits + `(?:[.!](?:\s+.*)?)?$`)

var inlineErrorLine = regexp.MustCompile(`^⚠\x{fe0f}?\s+(?:NOT_FOUND|RESOURCE_EXHAUSTED|QUOTA_EXHAUSTED|PERMISSION_DENIED|UNAUTHENTICATED|UNAVAILABLE|INTERNAL|DEADLINE_EXCEEDED|INVALID_ARGUMENT|FAILED_PRECONDITION|ABORTED)\s+\(code\s+[45]\d\d\):\s+\S[^\n]*$`)

// inlineTurnError recognizes agy's standalone upstream error banner when agy
// ends a turn with stopReason=end_turn and its SQLite step record is absent.
// Requiring the entire final assistant segment to be that single banner line
// avoids misclassifying ordinary prose that discusses an error.
func inlineTurnError(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || len(trimmed) > 2048 || strings.ContainsRune(trimmed, '\n') {
		return ""
	}
	if !creditBanner.MatchString(trimmed) && !inlineErrorLine.MatchString(trimmed) {
		return ""
	}
	return trimmed
}

var unavailableStatus = regexp.MustCompile(`(?:\bUNAVAILABLE\s*\(CODE\s*5\d\d\)|STATUS:\s*UNAVAILABLE\b|SERVICE\s+UNAVAILABLE)`)
var internalStatus = regexp.MustCompile(`(?:\bINTERNAL\s*\(CODE\s*5\d\d\)|STATUS:\s*INTERNAL\b)`)

// classify maps agy's failure text to a status-prefixed, fixed-phrase message
// that piruntime's diagnosis recognizes; it never retries anything.
func classify(text string, refusal bool) string {
	upper := strings.ToUpper(text)
	// Keep only the parsed delay, in a fixed phrase piruntime reads back.
	resets := ""
	if d := piruntime.ResetDelay(text); d > 0 {
		resets = " Resets in " + ((d + time.Second - 1) / time.Second * time.Second).String() + "."
	}
	switch {
	case refusal || strings.Contains(upper, "QUOTA_EXHAUSTED") || strings.Contains(strings.ToLower(text), piruntime.LowAICredits):
		return "429 QUOTA_EXHAUSTED: Antigravity quota for this period is used up." + resets
	case strings.Contains(upper, "VALIDATION_REQUIRED"):
		return "403 VALIDATION_REQUIRED: verify the Google account in Antigravity, then retry"
	case strings.Contains(upper, "RESOURCE_EXHAUSTED") || strings.Contains(upper, "(CODE 429)") || strings.Contains(upper, "ERROR 429") || strings.Contains(upper, "HTTP 429"):
		return "429 rate limit: Antigravity is rate limiting this account." + resets
	case strings.Contains(upper, "PERMISSION_DENIED") || strings.Contains(upper, "(CODE 403)") || strings.Contains(upper, "ERROR 403") || strings.Contains(upper, "HTTP 403"):
		return "403 permission denied by Antigravity"
	case strings.Contains(upper, "UNAUTHENTICATED") || strings.Contains(upper, "NOT LOGGED INTO ANTIGRAVITY") || strings.Contains(upper, "AUTHENTICATION REQUIRED") || strings.Contains(upper, "(CODE 401)") || strings.Contains(upper, "ERROR 401") || strings.Contains(upper, "HTTP 401"):
		return "401 Antigravity is not signed in"
	case strings.Contains(upper, "NOT_FOUND") || strings.Contains(upper, "(CODE 404)") || strings.Contains(upper, "ERROR 404") || strings.Contains(upper, "HTTP 404"):
		return "404 NOT_FOUND: Antigravity could not find the requested resource"
	case strings.Contains(upper, "DEADLINE_EXCEEDED") || strings.Contains(upper, "(CODE 504)") || strings.Contains(upper, "ERROR 504") || strings.Contains(upper, "HTTP 504") || strings.Contains(upper, "(CODE 408)") || strings.Contains(upper, "ERROR 408") || strings.Contains(upper, "HTTP 408"):
		return "504 DEADLINE_EXCEEDED: Antigravity request timed out"
	case strings.Contains(upper, "MODEL_CAPACITY_EXHAUSTED") || strings.Contains(upper, "OVERLOADED") || strings.Contains(upper, "(CODE 503)") || strings.Contains(upper, "ERROR 503") || strings.Contains(upper, "HTTP 503") || unavailableStatus.MatchString(upper):
		return "503 UNAVAILABLE: Antigravity is temporarily unavailable"
	case strings.Contains(upper, "(CODE 500)") || strings.Contains(upper, "ERROR 500") || strings.Contains(upper, "HTTP 500") || strings.Contains(upper, "(CODE 502)") || strings.Contains(upper, "ERROR 502") || strings.Contains(upper, "HTTP 502") || internalStatus.MatchString(upper):
		return "500 INTERNAL: Antigravity encountered an upstream error"
	case strings.Contains(upper, "INVALID_ARGUMENT") || strings.Contains(upper, "(CODE 400)") || strings.Contains(upper, "ERROR 400") || strings.Contains(upper, "HTTP 400"):
		return "400 INVALID_ARGUMENT: Antigravity rejected the request"
	}
	return "Antigravity stopped this turn because of an error"
}
