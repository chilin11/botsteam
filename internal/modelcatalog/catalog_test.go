package modelcatalog

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPriceOnlyForMatchedEndpoint(t *testing.T) {
	s, err := parse([]byte(`{"openai":{"models":{"m":{"limit":{"context":2000},"cost":{"input":0,"output":3.25}},"broken":{"limit":{"context":2000},"cost":{"input":"n/a","output":1}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	v := View{current: s}
	h, ok := v.Hints("custom", "https://api.openai.com/v1/", "m")
	if !ok || h.Price == nil || h.Price.Input != 0 || h.Price.Output != 3.25 {
		t.Fatal(h)
	}
	for _, tc := range [][2]string{{"https://relay.example/v1", "m"}, {"https://api.openai.com/v1", "broken"}, {"", "m"}} {
		if h, ok := v.Hints("openai", tc[0], tc[1]); !ok || h.Price != nil {
			t.Fatal(tc, h)
		}
	}
}

func TestBundledExactPublisherAndRelay(t *testing.T) {
	m := Default()
	for _, target := range [][2]string{{"openai", "https://api.openai.com/v1"}, {"CPA", "http://127.0.0.1:8317/v1"}} {
		d := m.View().Lookup(target[0], target[1], "gpt-6.1-sol")
		if d.ContextWindow != 1050000 || d.MaxTokens != 128000 || d.Source != "models.dev" {
			t.Fatalf("published defaults: %+v", d)
		}
	}
	if d := m.View().Lookup("CPA", "", "not-a-model-latest"); d.Source != "" {
		t.Fatal(d)
	}
	if m.Status().SHA256 != "a3b38d7ed21543c2bde42af835e8f38435fef5f45818241d6c79c193881997b9" {
		t.Fatal(m.Status())
	}
}

const fixture = `{"openai":{"models":{"exact":{"limit":{"context":1000000,"output":128000}}}},"relay":{"api":"https://relay.example/v1","models":{"exact":{"limit":{"context":64000,"output":4000}},"ambiguous":{"limit":{"context":64000,"output":4000}}}},"other":{"models":{"ambiguous":{"limit":{"context":32000,"output":4000}}}}}`

func TestEndpointScopeAndAmbiguity(t *testing.T) {
	s, err := parse([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	m := &Manager{current: s}
	if d := m.View().Lookup("custom", "https://relay.example/v1", "exact"); d.ContextWindow != 64000 || d.MaxTokens != 4000 {
		t.Fatal(d)
	}
	if d := m.View().Lookup("relay", "", "exact"); d.ContextWindow != 64000 {
		t.Fatal(d)
	}
	if d := m.View().Lookup("custom", "http://local/v1", "exact"); d.ContextWindow != 1000000 {
		t.Fatal(d)
	}
	if d := m.View().Lookup("custom", "", "ambiguous"); d.ContextWindow != 0 || d.MaxTokens != 4000 {
		t.Fatal(d)
	}
	if d := m.View().Lookup("relay", "", "exact-latest"); d.Source != "" {
		t.Fatal("variant guessed", d)
	}
	if apiMatch("https://relay.example.evil/v1", "https://relay.example/v1") != 0 || apiMatch("https://relay.example/v10", "https://relay.example/v1") != 0 {
		t.Fatal("unsafe endpoint match")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestRefreshReplacesOnlyValidGeneration(t *testing.T) {
	s, _ := parse([]byte(fixture))
	m := &Manager{current: s}
	frozen := m.View()
	raw := strings.ReplaceAll(fixture, "1000000", "2000000")
	code := 200
	m.client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != SourceURL || r.Header.Get("Authorization") != "" || r.Header.Get("x-api-key") != "" {
			t.Fatal("catalog credentials or destination", r.URL)
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(raw)), Header: http.Header{}}, nil
	})}
	if _, err := m.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.View().Lookup("openai", "", "exact").ContextWindow != 2000000 || frozen.Lookup("openai", "", "exact").ContextWindow != 1000000 {
		t.Fatal("generation not frozen")
	}
	previous := m.Status()
	for _, invalid := range []string{`{}`, `bad json`, strings.Repeat(" ", maxBytes+1)} {
		raw = invalid
		if _, err := m.Refresh(context.Background()); err == nil {
			t.Fatal("invalid catalog accepted")
		}
		if m.Status() != previous {
			t.Fatal("last valid catalog lost")
		}
	}
	raw = fixture
	code = 302
	if _, err := m.Refresh(context.Background()); err == nil || m.Status() != previous {
		t.Fatal("redirect/error replaced catalog")
	}
}

func TestImageInputUsesExactPublisherAndAgreement(t *testing.T) {
	for _, id := range []string{"gpt-6.1-sol", "gpt-6.1-terra", "gpt-6-astra", "claude-opus-5-5", "claude-haiku-5-5"} {
		d := Default().View().Lookup("CPA", "http://127.0.0.1:8317/v1", id)
		if strings.Join(d.Input, ",") != "text,image" {
			t.Fatalf("%s: published image input missing: %+v", id, d)
		}
	}
	s, err := parse([]byte(`{"openai":{"models":{"exact":{"limit":{"context":1000,"output":100},"modalities":{"input":["text","image","pdf"]}}}},"relay":{"api":"https://relay.example/v1","models":{"exact":{"limit":{"context":1000,"output":100},"modalities":{"input":["text"]}},"conflict":{"limit":{"context":1000,"output":100},"modalities":{"input":["image"]}}}},"other":{"models":{"conflict":{"limit":{"context":1000,"output":100}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	v := View{current: s}
	for _, check := range []struct {
		provider, base, id string
		image              bool
	}{
		{"CPA", "http://local/v1", "exact", true},
		{"custom", "https://relay.example/v1", "exact", false},
		{"relay", "", "exact", false},
		{"CPA", "", "conflict", false},
		{"CPA", "", "exact-latest", false},
	} {
		d := v.Lookup(check.provider, check.base, check.id)
		if (len(d.Input) > 0) != check.image || len(d.Input) > 0 && strings.Join(d.Input, ",") != "text,image" {
			t.Fatalf("%+v: unsupported modalities or guessed image support: %+v", check, d)
		}
	}
}

func TestHintsDescribeModelsForPreselectionOnly(t *testing.T) {
	m := Default()
	h, ok := m.View().Hints("openai", "https://api.openai.com/v1", "gpt-6.3-astra")
	if !ok || !h.ToolCall || !h.Reasoning || !h.TextOutput || h.Family != "gpt-astra" || h.Released != "2026-12-11" || h.Deprecated {
		t.Fatalf("gpt-6.3-astra hints: %+v %v", h, ok)
	}
	if _, ok := m.View().Hints("openai", "https://api.openai.com/v1", "no-such-model-xyz"); ok {
		t.Fatal("unknown models have no hints")
	}
	v := m.View()
	if !v.NoReasoning("openai", "https://api.openai.com/v1", "gpt-4.1-mini") {
		t.Fatal("gpt-4.1-mini is published as non-reasoning")
	}
	if v.NoReasoning("openai", "https://api.openai.com/v1", "gpt-6.3-astra") || v.NoReasoning("openai", "https://api.openai.com/v1", "no-such-model-xyz") {
		t.Fatal("reasoning and unknown models must not be turned off")
	}
	if d := m.View().Lookup("openai", "https://api.openai.com/v1", "gpt-6.3-astra"); d.ContextWindow != 1050000 || d.MaxTokens != 128000 {
		t.Fatalf("capacity lookup unchanged by hints refactor: %+v", d)
	}
}
