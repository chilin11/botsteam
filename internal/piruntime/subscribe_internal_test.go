package piruntime

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

// A slow run pump must still receive every event; probes keep lossy delivery.
func TestReliableSubscriberNeverDropsEvents(t *testing.T) {
	const total = 2000
	var lines strings.Builder
	for i := 0; i < total; i++ {
		fmt.Fprintf(&lines, "{\"type\":\"tool_execution_end\",\"toolCallId\":\"c%d\"}\n", i)
	}
	c := &Client{stdout: io.NopCloser(strings.NewReader(lines.String())), pending: map[string]chan *EventRecord{}, subscribers: map[chan EventRecord]bool{}, readDone: make(chan struct{})}
	reliable, lossy := make(chan EventRecord, 4), make(chan EventRecord, 4)
	c.SubscribeEventsReliable(reliable)
	c.SubscribeEvents(lossy)
	go c.readLoop()
	received := 0
	for received < total {
		select {
		case rec := <-reliable:
			if want := fmt.Sprintf("c%d", received); !strings.Contains(string(rec.Raw), `"`+want+`"`) {
				t.Fatalf("event %d out of order: %s", received, rec.Raw)
			}
			received++
			if received%250 == 0 {
				time.Sleep(time.Millisecond) // a pump busy persisting events
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("reliable subscriber stalled after %d events", received)
		}
	}
	c.UnsubscribeEvents(reliable)
	select {
	case <-c.readDone:
	case <-time.After(5 * time.Second):
		t.Fatal("reader did not finish")
	}
	if len(lossy) > cap(lossy) {
		t.Fatal("lossy channel overflowed")
	}
}
