package acp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

// startResumeOnly opens a manual-compaction client for cfg's chat.
func startResumeOnly(t *testing.T, cfg piruntime.Config) (*piruntime.Client, error) {
	t.Helper()
	cfg.ACPResumeOnly = true
	client, err := piruntime.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	// The client's process lives as long as Start's context: keep it for the whole test.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	if err = client.Start(ctx); err != nil {
		return client, err
	}
	if _, err = client.ConfirmStartup(ctx); err != nil {
		return client, err
	}
	return client, nil
}

func TestCompactWithoutNativeSessionCreatesNothing(t *testing.T) {
	_, cfg, _, log := fakeManager(t, true)
	_, err := startResumeOnly(t, cfg)
	if err == nil || !strings.Contains(err.Error(), ErrNoSessionToCompact.Error()) {
		t.Fatalf("want %v, got %v", ErrNoSessionToCompact, err)
	}
	for _, method := range []string{"session_new", "session_resume", "compact_prompt"} {
		if _, statErr := os.Stat(log + "." + method); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("resume-only compaction must not call %s", method)
		}
	}
	if files, _ := filepath.Glob(filepath.Join(cfg.SessionDir, "*")); len(files) != 0 {
		t.Fatalf("resume-only compaction created session files: %v", files)
	}
}

func TestCompactResumesChatAndSendsBareNativeCommand(t *testing.T) {
	_, cfg, _, log := fakeManager(t, true)
	if _, err, _ := runTurn(t, cfg, "hello"); err != nil {
		t.Fatal(err)
	}
	sidecars, _ := filepath.Glob(filepath.Join(cfg.SessionDir, "*.acp.json"))
	if len(sidecars) != 1 {
		t.Fatalf("expected one resume pointer, got %v", sidecars)
	}
	pointer, _ := os.ReadFile(sidecars[0])
	_ = os.Remove(log + ".session_new")
	_ = os.Remove(log + ".session_resume")

	client, err := startResumeOnly(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	state, err := client.GetState(ctx)
	if err != nil || !state.ACPResumed {
		t.Fatalf("compaction must reopen the chat's native session: %+v %v", state, err)
	}
	events := make(chan piruntime.EventRecord, 64)
	client.SubscribeEventsReliable(events)
	// Defense in depth (the engine refuses notes first): notes would become a new agy message.
	if _, err = client.Compact(ctx, "keep the API notes"); err == nil {
		t.Fatal("retention notes must be refused, not appended to /compact")
	}
	if _, statErr := os.Stat(log + ".compact_prompt"); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("refused compaction still prompted agy")
	}
	res, err := client.Compact(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Summary, "Compacted 12 steps") {
		t.Fatalf("summary = %q", res.Summary)
	}
	raw, err := os.ReadFile(log + ".compact_prompt")
	if err != nil {
		t.Fatal(err)
	}
	var sent struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if json.Unmarshal(raw, &sent) != nil || sent.SessionID != "sess-1" || len(sent.Prompt) != 1 || sent.Prompt[0].Text != "/compact" {
		t.Fatalf("agy must receive exactly /compact (no rewrite or browser prefix): %s", raw)
	}
	if _, statErr := os.Stat(log + ".session_new"); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("compaction opened a new native session")
	}
	if _, statErr := os.Stat(log + ".session_resume"); statErr != nil {
		t.Fatal("compaction did not resume the chat's session")
	}
	if after, _ := os.ReadFile(sidecars[0]); string(after) != string(pointer) {
		t.Fatalf("resume pointer changed: %s -> %s", pointer, after)
	}
	client.UnsubscribeEvents(events)
	close(events)
	for e := range events {
		if e.Type == "message_update" || e.Type == "message_start" || e.Type == "agent_start" {
			t.Fatalf("compaction report leaked into chat events: %s %s", e.Type, e.Data)
		}
	}
}

func TestCompactNothingToCompactIsReported(t *testing.T) {
	t.Setenv("ACPTEST_NOTHING_TO_COMPACT", "1")
	_, cfg, _, _ := fakeManager(t, true)
	if _, err, _ := runTurn(t, cfg, "hello"); err != nil {
		t.Fatal(err)
	}
	client, err := startResumeOnly(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err = client.Compact(ctx); err == nil || !strings.Contains(err.Error(), ErrNoSessionToCompact.Error()) {
		t.Fatalf("want nothing-to-compact error, got %v", err)
	}
}

func TestResumeOnlyRequiresACPTransport(t *testing.T) {
	if _, err := piruntime.NewClient(piruntime.Config{PiPath: "pi", ProviderID: "openai", ACPResumeOnly: true}); err == nil {
		t.Fatal("resume-only must never reach a real Pi process")
	}
}
