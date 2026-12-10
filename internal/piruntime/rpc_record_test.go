package piruntime

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

const completedWireMessage = `{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"complete ✓"}]}`

func TestRPCRecordProjectionIsBoundedAndKeepsOnlyCurrentAnswer(t *testing.T) {
	body := `{"type":"agent_end","messages":[{"role":"assistant","content":"OLD"},` +
		`{"role":"user","content":"CURRENT"},` +
		`{"role":"toolResult","content":"PRIVATE \\\" neither a record nor a field: \"type\":\"agent_settled\" ` +
		strings.Repeat("x", maxRecordBytes) + `"},` + completedWireMessage + `],"willRetry":false}`
	in := bufio.NewReaderSize(strings.NewReader(body+"\r\n"+`{"type":"agent_settled","aborted":false}`+"\r\n"), 64<<10)
	out, projected, err := readRPCRecord(in)
	var terminal struct {
		Messages []json.RawMessage `json:"messages"`
		Retry    *bool             `json:"willRetry"`
	}
	if err != nil || !projected || json.Unmarshal(out, &terminal) != nil || len(terminal.Messages) != 1 || terminal.Retry == nil || *terminal.Retry {
		t.Fatalf("complete projected record not preserved: projected=%v error=%v, bytes=%d", projected, err, len(out))
	}
	if text, ok, err := lastAssistant(terminal.Messages); text != "complete ✓" || !ok || err != nil {
		t.Fatalf("last assistant did not survive: %q, %v", text, err)
	}
	if bytes.Contains(out, []byte("PRIVATE")) || bytes.Contains(out, []byte("OLD")) || bytes.Contains(out, []byte("CURRENT")) {
		t.Fatal("discarded history crossed the projection boundary")
	}
	settled, projected, err := readRPCRecord(in)
	if gotAbort, valid := wireSettled(settled); err != nil || projected || !valid || gotAbort {
		t.Fatalf("next CRLF framed settle record was not delivered: %v", err)
	}
}

func TestRPCRecordProjectionKeepsOrdinaryFramingLimit(t *testing.T) {
	const prefix = `{"type":"response","data":"`
	const suffix = `"}`
	allowed := strings.Repeat("x", maxRecordBytes-1-len(prefix)-len(suffix))
	for _, tc := range []struct {
		extra string
		want  error
	}{
		{"", nil}, {"x", errRecordTooLarge},
	} {
		r := bufio.NewReaderSize(io.MultiReader(
			strings.NewReader(prefix), strings.NewReader(allowed),
			strings.NewReader(tc.extra+suffix+"\n"),
		), 64<<10)
		line, projected, err := readRPCRecord(r)
		if !errors.Is(err, tc.want) || projected || (err == nil && len(line) != maxRecordBytes-1) {
			t.Fatalf("ordinary frame extra=%d: got len=%d projected=%v err=%v", len(tc.extra), len(line), projected, err)
		}
	}
}

func TestRPCRecordProjectionDoesNotRescueInvalidOrNonredundantRecords(t *testing.T) {
	big := strings.Repeat("x", maxRecordBytes)
	for _, tc := range []struct {
		name, wire string
		want       error
	}{
		{"unrecognized tool result", `{"type":"tool_execution_end","result":"` + big + `"}`, errRecordTooLarge},
		{"forged nested type", `{"type":"response","data":{"type":"agent_end","blob":"` + big + `"}}`, errRecordTooLarge},
		{"malformed same prefix", `{"type":"agent_end","messages":[{"role":"toolResult","content":"` + big + `"},` + completedWireMessage + `]`, errInvalidRecord},
		{"duplicate discriminant", `{"type":"agent_end","messages":[{"role":"toolResult","content":"` + big + `"},` + completedWireMessage + `],"type":"agent_settled"}`, errInvalidRecord},
		{"unknown top-level field", `{"type":"agent_end","messages":[{"role":"toolResult","content":"` + big + `"},` + completedWireMessage + `],"usage":{}}`, errRecordTooLarge},
		{"custom message role", `{"type":"agent_end","messages":[{"role":"custom","content":"` + big + `"},` + completedWireMessage + `]}`, errRecordTooLarge},
		{"non-object message", `{"type":"agent_end","messages":["` + big + `",` + completedWireMessage + `]}`, errInvalidRecord},
		{"previous turn only", `{"type":"agent_end","messages":[` + completedWireMessage + `,{"role":"user","content":"` + big + `"}]}`, errRecordTooLarge},
		{"assistant itself too large", `{"type":"agent_end","messages":[{"role":"assistant","content":"` + big + `","stopReason":"stop"}]}`, errRecordTooLarge},
		{"absolute bound", `{"type":"agent_end","messages":[{"role":"toolResult","content":"` + strings.Repeat("x", maxAgentEndBytes) + `"},` + completedWireMessage + `]}`, errRecordTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line, projected, err := readRPCRecord(bufio.NewReaderSize(strings.NewReader(tc.wire+"\n"), 64<<10))
			if !errors.Is(err, tc.want) || projected || len(line) != 0 {
				t.Fatalf("got %v, projected=%v, length=%v; want %v", err, projected, len(line), tc.want)
			}
		})
	}
}

func TestRPCSettleReceiptRequiresARealBooleanAndDiscriminant(t *testing.T) {
	for _, raw := range []string{
		`{"type":"agent_settled","aborted":null}`,
		`{"type":"agent_settled","aborted":"false"}`,
		`{"type":"agent_settled","aborted":true,"aborted":false}`,
		`{"type":"comment","text":"agent_settled"}`,
	} {
		if _, ok := wireSettled([]byte(raw)); ok {
			t.Fatalf("invalid receipt accepted: %s", raw)
		}
	}
	if aborted, ok := wireSettled([]byte(`{"type":"agent_settled","aborted":true}`)); !ok || !aborted {
		t.Fatal("real abort must remain a non-success settled turn")
	}
}
