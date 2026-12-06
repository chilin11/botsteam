package piruntime

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"botsteam/internal/workbuddy"
)

// Only fixed region origins are eligible; neither Pi nor the OAuth reply may
// supply a chat URL. Never send OAuth or account headers along a redirect.
func newWorkBuddyRelay(id, model string, cred workbuddy.Credential) (string, string, func(), error) {
	expected := map[string]string{"workbuddy-ai": "https://www.workbuddy.ai/v2", "workbuddy-cn": "https://copilot.tencent.com/v2"}[id]
	if expected == "" || cred.BaseURL != expected || cred.AccessToken == "" {
		return "", "", nil, errors.New("invalid WorkBuddy regional credential")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", "", nil, errors.New("could not start WorkBuddy run relay")
	}
	key := rand.Text()
	host := ln.Addr().String()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: time.Minute, IdleTimeout: time.Minute, MaxHeaderBytes: 16384, BaseContext: func(net.Listener) context.Context { return ctx }, Handler: workBuddyChatHandler(host, key, model, cred, client)}
	go func() { _ = srv.Serve(ln) }()
	return "http://" + host + "/v1", key, func() { cancel(); _ = srv.Close(); _ = ln.Close() }, nil
}

func workBuddyChatHandler(host, key, model string, cred workbuddy.Credential, client *http.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.Method != http.MethodPost || r.URL.RequestURI() != "/v1/chat/completions" || r.Header.Get("Origin") != "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+key)) != 1 {
			http.Error(w, "not authorized", http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
		if err != nil {
			http.Error(w, "invalid chat request", 413)
			return
		}
		var meta struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if json.Unmarshal(body, &meta) != nil || meta.Model != model || !meta.Stream {
			http.Error(w, "invalid model or stream mode", 400)
			return
		}
		up, err := http.NewRequestWithContext(r.Context(), http.MethodPost, cred.BaseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			http.Error(w, "invalid WorkBuddy destination", 500)
			return
		}
		for k, v := range cred.Headers {
			up.Header.Set(k, v)
		}
		token, err := cred.Token(r.Context())
		if err != nil {
			http.Error(w, "WorkBuddy account could not refresh; check its sign-in", http.StatusUnauthorized)
			return
		}
		up.Header.Set("Authorization", "Bearer "+token)
		up.Header.Set("Content-Type", "application/json")
		up.Header.Set("Accept", "text/event-stream")
		for _, h := range []string{"X-Conversation-Request-ID", "X-Conversation-Message-ID"} {
			var id [16]byte
			rand.Read(id[:])
			up.Header.Set(h, hex.EncodeToString(id[:]))
		}
		resp, err := client.Do(up)
		if err != nil {
			http.Error(w, "WorkBuddy transport failed", 502)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			status := resp.StatusCode
			if status < 400 {
				status = 400
			}
			http.Error(w, "WorkBuddy request rejected: "+http.StatusText(status), status)
			return
		}
		if ct := strings.ToLower(resp.Header.Get("Content-Type")); !strings.HasPrefix(ct, "text/event-stream") {
			http.Error(w, "WorkBuddy did not return a chat stream", 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		buf := make([]byte, 16<<10)
		ctrl := http.NewResponseController(w)
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 {
				if _, e := w.Write(buf[:n]); e != nil {
					return
				}
				if ctrl.Flush() != nil {
					return
				}
			}
			if err != nil {
				if err != io.EOF {
					panic(http.ErrAbortHandler)
				}
				return
			}
		}
	}
}
