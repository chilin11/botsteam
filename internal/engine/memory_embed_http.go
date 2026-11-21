package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

const maxEmbeddingResponse = 2 << 20

// NewLoopbackMemorySemantic configures a trusted, user-started offline E5
// service with the OpenAI embeddings wire format (e.g. llama-server). Nothing
// is contacted at construction. No hostnames, proxy, redirects or credentials.
func NewLoopbackMemorySemantic(addr, model string, threshold float64) (*MemorySemantic, error) {
	if addr == "" && model == "" {
		return nil, nil
	}
	host, port, err := net.SplitHostPort(addr)
	ip, ipErr := netip.ParseAddr(host)
	p, portErr := strconv.Atoi(port)
	if err != nil || ipErr != nil || !ip.Unmap().IsLoopback() || ip.Zone() != "" || portErr != nil || p < 1 || p > 65535 {
		return nil, errors.New("memory embedding address must be a numeric loopback host:port")
	}
	if model == "" || len(model) > 128 || strings.IndexFunc(model, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", c))
	}) >= 0 {
		return nil, errors.New("memory embedding model requires a local model alias (letters, digits, dot, underscore or hyphen)")
	}
	if math.IsNaN(threshold) || threshold < 0.5 || threshold > 1 {
		return nil, errors.New("memory embedding similarity must be between 0.5 and 1")
	}
	endpoint := "http://" + net.JoinHostPort(ip.Unmap().String(), strconv.Itoa(p)) + "/v1/embeddings"
	client := &http.Client{
		Transport: &http.Transport{
			DialContext:            (&net.Dialer{Timeout: 250 * time.Millisecond}).DialContext,
			Proxy:                  nil,
			DisableCompression:     true,
			MaxConnsPerHost:        1,
			MaxIdleConnsPerHost:    1,
			IdleConnTimeout:        20 * time.Second,
			MaxResponseHeaderBytes: 8192,
		},
		Timeout: semanticTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return newMemorySemantic(func(ctx context.Context, input []string) ([][]float32, error) {
		if len(input) < 1 || len(input) > semanticBatch {
			return nil, errors.New("invalid local embedding batch")
		}
		body, err := json.Marshal(struct {
			Model          string   `json:"model"`
			Input          []string `json:"input"`
			EncodingFormat string   `json:"encoding_format"`
		}{model, input, "float"})
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, errors.New("local embedding service unavailable")
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, errors.New("local embedding service rejected the request")
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, maxEmbeddingResponse+1))
		if err != nil || len(raw) > maxEmbeddingResponse {
			return nil, errors.New("invalid local embedding response size")
		}
		var result struct {
			Model string `json:"model"`
			Data  []struct {
				Index     *int      `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &result) != nil || result.Model != model || len(result.Data) != len(input) {
			return nil, errors.New("unexpected local embedding response or model identity")
		}
		out := make([][]float32, len(input))
		for _, row := range result.Data {
			if row.Index == nil || *row.Index < 0 || *row.Index >= len(out) || out[*row.Index] != nil || len(row.Embedding) < 2 || len(row.Embedding) > 4096 {
				return nil, errors.New("invalid local embedding row")
			}
			out[*row.Index] = row.Embedding
		}
		return out, nil
	}, threshold), nil
}
