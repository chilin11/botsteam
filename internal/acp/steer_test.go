package acp

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"botsteam/internal/piruntime"
)

func TestBridgeSteersRunningTurn(t *testing.T) {
	t.Setenv("ACPTEST_STEER", "1")
	_, cfg, _, _ := fakeManager(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := piruntime.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err = client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = client.ConfirmStartup(ctx); err != nil {
		t.Fatal(err)
	}
	events := make(chan piruntime.EventRecord, 256)
	client.SubscribeEventsReliable(events)
	if _, err = client.Prompt(ctx, "ACP_TEST_STEER_WAIT"); err != nil {
		t.Fatal(err)
	}
	for !client.SteeringActive() {
		time.Sleep(10 * time.Millisecond)
	}
	const wire = "[BotsTeam steer steer_abc]\nuse the new plan"
	if err = client.Steer(ctx, wire); err != nil {
		t.Fatal(err)
	}
	text, err := client.FinalResult(ctx)
	if err != nil || text != "Steered: use the new plan" {
		t.Fatalf("final = %q %v", text, err)
	}
	if err = client.WaitSettled(ctx); err != nil {
		t.Fatal(err)
	}
	client.UnsubscribeEvents(events)
	close(events)
	var order []string
	for ev := range events {
		if ev.Type != "message_end" {
			continue
		}
		var m struct {
			Message struct {
				Role    string                        `json:"role"`
				Content []struct{ Type, Text string } `json:"content"`
			} `json:"message"`
		}
		_ = json.Unmarshal(ev.Raw, &m)
		if len(m.Message.Content) == 1 {
			order = append(order, m.Message.Role+":"+m.Message.Content[0].Text)
		}
	}
	want := []string{"assistant:Working on the original plan.", "user:" + wire, "assistant:Steered: use the new plan"}
	if len(order) != len(want) {
		t.Fatalf("message order = %q", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("message order = %q, want %q", order, want)
		}
	}
	// Steering is only for a running turn: nothing reaches agy afterwards.
	if err = client.Steer(ctx, "[BotsTeam steer steer_late]\nlate"); err == nil {
		t.Fatal("steer accepted after the turn settled")
	}
}

func TestBridgeConfirmsPrePromptQueuedSteersOnDirectRun(t *testing.T) {
	_, cfg, _, _ := fakeManager(t, true)
	const batch = "Original goal\n\nUser steering received during this task (JSON):\n[{\"id\":\"steer_pre1\",\"message\":\"keep it short\"}]"
	_, err, events := runTurn(t, cfg, batch)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Type != "message_end" {
			continue
		}
		var m struct {
			Message struct {
				Role    string                        `json:"role"`
				Content []struct{ Type, Text string } `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(ev.Raw, &m) == nil && m.Message.Role == "user" && len(m.Message.Content) == 1 && m.Message.Content[0].Text == "REWRITTEN "+batch {
			found = true
		}
	}
	if !found {
		t.Fatal("direct ACP run did not confirm pre-prompt queued steer batch")
	}
}
