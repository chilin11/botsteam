package modelcatalog

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestBundledExactPublisherAndRelay(t *testing.T) {
	m := Default()
	for _, target := range [][2]string{{"openai", "https://api.openai.com/v1"}, {"CPA", "http://127.0.0.1:8317/v1"}} {
		d := m.Lookup(target[0], target[1], "gpt-6.1-sol")
		if d.ContextWindow != 1050000 || d.MaxTokens != 128000 || d.Source != "models.dev" {
			t.Fatalf("published defaults: %+v", d)
		}
	}
	if d := m.Lookup("CPA", "", "not-a-model-latest"); d.Source != "" {
		t.Fatal(d)
	}
	if m.Status().SHA256 != "ef0b84868031f00cfa0e4f9ac93599b79d07c932cc7587026c5a784e75a88c69" {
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
	if d := m.Lookup("custom", "https://relay.example/v1", "exact"); d.ContextWindow != 64000 || d.MaxTokens != 4000 {
		t.Fatal(d)
	}
	if d := m.Lookup("relay", "", "exact"); d.ContextWindow != 64000 {
		t.Fatal(d)
	}
	if d := m.Lookup("custom", "http://local/v1", "exact"); d.ContextWindow != 1000000 {
		t.Fatal(d)
	}
	if d := m.Lookup("custom", "", "ambiguous"); d.ContextWindow != 0 || d.MaxTokens != 4000 {
		t.Fatal(d)
	}
	if d := m.Lookup("relay", "", "exact-latest"); d.Source != "" {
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
	if m.Lookup("openai", "", "exact").ContextWindow != 2000000 || frozen.Lookup("openai", "", "exact").ContextWindow != 1000000 {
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
