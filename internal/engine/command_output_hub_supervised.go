package engine

import (
	"time"
	"unicode/utf8"

	"botsteam/internal/runlog"
	"botsteam/internal/store"
)

func (h *CommandOutputHub) beginSupervised(taskID, toolCallID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := commandHubKey(taskID, toolCallID)
	if s := h.streams[key]; s != nil && s.done {
		delete(h.streams, key)
	}
	s := h.streamLocked(taskID, toolCallID)
	if s.supervised {
		return false
	}
	s.buf, s.totalBytes, s.truncated = nil, 0, false
	s.supervised, s.updatedAt = true, time.Now()
	return true
}

func (h *CommandOutputHub) publishSupervised(taskID, toolCallID, output string, size int, omitted bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.streams[commandHubKey(taskID, toolCallID)]
	if s == nil || !s.supervised || s.done {
		return
	}
	s.updatedAt, s.totalBytes = time.Now(), size
	h.appendLocked(s, output)
	s.truncated = s.truncated || omitted
	if output != "" {
		h.broadcastLocked(s, CommandOutputUpdate{Delta: output})
	}
}

func (h *CommandOutputHub) finishSupervised(taskID, toolCallID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.streams[commandHubKey(taskID, toolCallID)]
	if s != nil && s.supervised && !s.done {
		finishCommandStream(s)
	}
}

func (h *CommandOutputHub) supervisedTail(taskID, callID string) store.CommandJobTail {
	snap, _ := h.Snapshot(taskID, callID)
	if len(snap.Output) > store.CommandJobTailLimit {
		cut := len(snap.Output) - store.CommandJobTailLimit
		for cut < len(snap.Output) && !utf8.RuneStart(snap.Output[cut]) {
			cut++
		}
		snap.Output, snap.Truncated = snap.Output[cut:], true
	}
	return store.CommandJobTail{Output: snap.Output, Truncated: snap.Truncated, Bytes: snap.TotalBytes}
}

type commandOutputWriter struct {
	*runlog.Capture
	hub            *CommandOutputHub
	taskID, callID string
}

func (w *commandOutputWriter) publish(text string, total int, omitted bool) {
	w.hub.publishSupervised(w.taskID, w.callID, text, total, omitted)
}
