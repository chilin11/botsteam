package remotessh

import (
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"botsteam/internal/runlog"
)

const shellOutputLimit = 128 << 10
const shellHalf = shellOutputLimit / 2

// Keep a prefix followed by a ring for the suffix. A large Write never
// allocates in proportion to the input; small writes never shift a full tail.
type shellOutput struct {
	safe       *runlog.Capture
	sudo       *runlog.SudoCapture
	mu         sync.Mutex
	head, tail []byte
	next       int // oldest byte once the ring is full
	total      int64
}

func (b *shellOutput) capture(sudo bool, command string) {
	if sudo {
		b.sudo = &runlog.SudoCapture{}
		return
	}
	b.safe = runlog.NewCommandCapture(command, func(text string, _ int, _ bool) {
		if text != "" {
			b.retain([]byte(text))
		}
	})
}
func (b *shellOutput) safeLog(secrets []string) runlog.Log {
	if b.sudo != nil {
		return b.sudo.Finish(secrets, true)
	}
	return b.safe.Finish()
}
func (b *shellOutput) Write(p []byte) (int, error) {
	if b.safe != nil {
		return b.safe.Write(p)
	}
	if b.sudo != nil {
		b.sudo.Write(p)
	}
	return b.retain(p)
}
func (b *shellOutput) retain(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	b.total += int64(n)
	h := min(len(p), shellHalf-len(b.head))
	b.head = append(b.head, p[:h]...)
	p = p[h:]
	if len(p) >= shellHalf {
		b.tail = append(b.tail[:0], p[len(p)-shellHalf:]...)
		b.next = 0
	} else {
		k := min(len(p), shellHalf-len(b.tail))
		b.tail = append(b.tail, p[:k]...)
		p = p[k:]
		if len(p) > 0 {
			k = copy(b.tail[b.next:], p)
			copy(b.tail, p[k:])
			b.next = (b.next + len(p)) % shellHalf
		}
	}
	return n, nil
}

// finish runs after both pipes drain and the sudo marker parser flushes. Count
// omitted source bytes, not UTF-8 replacements, redactions, or JSON escaping.
func (b *shellOutput) finish(secrets []string) (string, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	head, tail := string(b.head), string(b.tail[b.next:])+string(b.tail[:b.next])
	clear(b.head)
	clear(b.tail)
	b.head, b.tail = nil, nil // jobs outlive their command; keep only the final result
	if b.total <= shellOutputLimit {
		all := head + tail
		out := strings.ToValidUTF8(all, "�")
		for _, secret := range secrets {
			out = strings.ReplaceAll(out, secret, "[redacted]")
		}
		if len(out) <= shellOutputLimit {
			return out, 0
		}
		// Invalid UTF-8 or redactions alone can push rendered text over budget.
		head, tail = all[:len(all)/2], all[len(all)/2:]
	}
	// The notice (including a 19-digit count) is inside the original budget.
	const wing = shellHalf - 24
	head, h := outputWing(head, secrets, wing, false)
	tail, t := outputWing(tail, secrets, wing, true)
	omitted := b.total - int64(h+t)
	return fmt.Sprintf("%s\n[... %d bytes omitted ...]\n%s", head, omitted, tail), omitted
}

// Work from the outside towards the gap: never split a rune or expose part
// of a credential crossing the cut. The input itself may already end/start
// mid-credential at the ring boundary, so discard ambiguous inner fragments.
func outputWing(s string, secrets []string, limit int, tail bool) (string, int) {
	if tail {
		// At most three continuation bytes can belong to the missing rune.
		for i := 1; i < utf8.UTFMax && len(s) > 0 && !utf8.RuneStart(s[0]); i++ {
			s = s[1:]
		}
	}
	out := make([]byte, limit)
	used, consumed := 0, 0
render:
	for len(s) > 0 {
		var text string
		n := 0
		for _, secret := range secrets {
			if len(s) < len(secret) && ((!tail && strings.HasPrefix(secret, s)) || (tail && strings.HasSuffix(secret, s))) {
				break render
			}
			if len(secret) > n && ((!tail && strings.HasPrefix(s, secret)) || (tail && strings.HasSuffix(s, secret))) {
				text, n = "[redacted]", len(secret)
			}
		}
		if n == 0 {
			if tail {
				_, n = utf8.DecodeLastRuneInString(s)
				text = s[len(s)-n:]
			} else {
				if !utf8.FullRuneInString(s) {
					break
				}
				_, n = utf8.DecodeRuneInString(s)
				text = s[:n]
			}
			if n == 1 && text[0] >= utf8.RuneSelf {
				text = "�"
			}
		}
		if len(text) > limit-used {
			break
		}
		if tail {
			copy(out[limit-used-len(text):], text)
			s = s[:len(s)-n]
		} else {
			copy(out[used:], text)
			s = s[n:]
		}
		used += len(text)
		consumed += n
	}
	if tail {
		return string(out[limit-used:]), consumed
	}
	return string(out[:used]), consumed
}
