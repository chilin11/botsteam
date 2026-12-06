package workbuddy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const userAgent = "BotsTeam/1.0"
const maxResponse = 2 << 20

var client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
var errResponse = errors.New("workbuddy: invalid upstream response")
var errWaiting = errors.New("workbuddy: browser login pending")

type httpStatus int

func (s httpStatus) Error() string { return fmt.Sprintf("workbuddy: upstream HTTP %d", int(s)) }
func (s *store) base() string {
	if s.region == "cn" {
		return "https://copilot.tencent.com"
	}
	return "https://www.workbuddy.ai"
}
func opaqueID() string { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func visible(s string, limit int) bool {
	if s == "" || len(s) > limit {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}
func label(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 512 && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Only fixed internal endpoint paths reach this method. Never return response
// bodies, request URLs (polling secrets), or raw transport errors to callers.
func (s *store) request(ctx context.Context, method, path string, q url.Values, h map[string]string, out any) error {
	endpoint := s.base() + path
	if len(q) > 0 {
		endpoint += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return errResponse
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range h {
		req.Header.Set(k, v)
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("workbuddy: upstream unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return httpStatus(res.StatusCode)
	}
	// Some deployments return the pending envelope with a non-2xx status.
	poll := path == "/v2/plugin/auth/token"
	ok := res.StatusCode >= 200 && res.StatusCode < 300
	if !ok && !poll {
		return httpStatus(res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil || len(b) > maxResponse {
		return errResponse
	}
	var env struct {
		Code *int
		Data json.RawMessage
	}
	parsed := json.Unmarshal(b, &env) == nil && env.Code != nil
	if poll && parsed && *env.Code == 11217 {
		return errWaiting
	}
	if !ok {
		return httpStatus(res.StatusCode)
	}
	if !parsed {
		return errResponse
	}
	if *env.Code != 0 {
		return fmt.Errorf("workbuddy: upstream rejected request (code %d)", *env.Code)
	}
	if len(env.Data) == 0 || env.Data[0] != '{' || json.Unmarshal(env.Data, out) != nil {
		return errResponse
	}
	return nil
}
