package engine

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const persistLimit = 12

// Only settled checkpoints consume the budget. A coordinator yielding to its
// members resumes the same checkpoint, even though it gets a new Run.
type persistState struct {
	settled int
	repair  bool
	wake    chan struct{}
}

func (p *persistState) prompt(input string) string {
	if p.repair {
		input += "\nReassess the last reply against the goal: its checkpoint was missing or invalid. Do not repeat completed actions."
	}
	return input + fmt.Sprintf(`

[BotsTeam Persistent mode · checkpoint %d/%d · this task only]
Work toward the original outcome and all acceptance criteria. Incorporate user steering, answer side questions and then resume unfinished work unless the user changes or stops the goal. Check actual results, improve material gaps within scope, and do not repeat side effects or invent extra goals. Tool permissions are already approved and nobody answers questions: do not ask for confirmation, choose the sensible option within the goal and state the assumption.
Before ending this checkpoint, give the user concrete evidence and remaining gaps in their language. End on a separate line with exactly one control comment:
<!-- PERSIST: COMPLETE --> only when the requested outcome is supported by evidence.
<!-- PERSIST: CONTINUE --> when actionable work remains; say what to do next.
<!-- PERSIST: BLOCKED --> when no safe progress is possible; explain the blocker.
<!-- PERSIST: REST 60 --> only for user-requested monitoring, between checks, with an integer wait of 10–300 seconds. Never busy-poll. At the last checkpoint report any remaining work instead of promising another check.`, p.settled+1, persistLimit)
}

func (p *persistState) checkpoint(reply string) (text, failure string, rest time.Duration, done bool) {
	p.settled++
	text = strings.TrimSpace(reply)
	status := ""
	if i := strings.LastIndexByte(text, '\n'); i > 0 {
		line := strings.TrimSpace(text[i+1:])
		body, prefix := strings.CutPrefix(line, "<!-- PERSIST: ")
		if value, suffix := strings.CutSuffix(body, " -->"); prefix && suffix {
			status = value
			text = strings.TrimSpace(text[:i])
		}
	}
	switch status {
	case "COMPLETE":
		return text, "", 0, true
	case "BLOCKED":
		return text, "Persist blocked: user input or an external prerequisite is required", 0, true
	case "CONTINUE":
	default:
		seconds, err := strconv.Atoi(strings.TrimPrefix(status, "REST "))
		if strings.HasPrefix(status, "REST ") && err == nil && seconds >= 10 && seconds <= 300 {
			rest = time.Duration(seconds) * time.Second
		} else {
			if p.repair || p.settled >= persistLimit {
				return text, "Persist stopped: no valid completion checkpoint", 0, true
			}
			p.repair = true
			return text, "", 0, false
		}
	}
	p.repair = false
	if p.settled >= persistLimit {
		return text, "Persist round limit reached; goal not confirmed", 0, true
	}
	return text, "", rest, false
}

func (e *Engine) restPersist(j *job, delay time.Duration) error {
	// Publish before checking the durable queue: a Steer just after settlement
	// must not miss the wakeup or wait for the next timer.
	e.setPhase(j, "resting")
	defer func() {
		e.setPhase(j, "running")
		select {
		case <-j.persist.wake:
		default:
		}
	}()
	if queued, err := e.store.HasQueuedSteer(j.ctx, j.taskID, j.runID); err != nil || queued {
		return err
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-j.ctx.Done():
		return j.ctx.Err()
	case <-timer.C:
	case <-j.persist.wake:
	}
	return j.ctx.Err()
}
