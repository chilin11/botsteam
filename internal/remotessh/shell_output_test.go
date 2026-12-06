package remotessh

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestShellOutputBudgetAndWire(t *testing.T) {
	for _, raw := range []string{"", "abc\xff\xfe\x00\r\n", strings.Repeat("a", shellOutputLimit), strings.Repeat("b", shellOutputLimit+1), "开始" + strings.Repeat("甲😀乙", 180000) + "结束"} {
		for _, chunk := range []int{13, 32768, len(raw) + 1} {
			var b shellOutput
			for pos := 0; pos < len(raw); pos += chunk {
				p := []byte(raw[pos:min(pos+chunk, len(raw))])
				n, err := b.Write(p)
				if err != nil || n != len(p) || len(b.head)+len(b.tail) > shellOutputLimit {
					t.Fatal("unbounded or incomplete write")
				}
			}
			out, omitted := b.finish(nil)
			if b.head != nil || b.tail != nil || len(out) > shellOutputLimit || !utf8.ValidString(out) {
				t.Fatal("invalid final snapshot")
			}
			if len(raw) <= shellOutputLimit {
				if out != strings.ToValidUTF8(raw, "�") || omitted != 0 {
					t.Fatal("changed complete output")
				}
				continue
			}
			h, tail, ok := strings.Cut(out, fmt.Sprintf("\n[... %d bytes omitted ...]\n", omitted))
			if !ok || len(h) < shellHalf-64 || len(tail) < shellHalf-64 || int64(len(raw)-len(h)-len(tail)) != omitted || !strings.HasPrefix(raw, h) || !strings.HasSuffix(raw, tail) {
				t.Fatalf("lost ends/count: raw=%d head=%d tail=%d omitted=%d", len(raw), len(h), len(tail), omitted)
			}
		}
	}
	// Old helpers have no count or tail. Never invent either or require new
	// capability negotiation to decode their shell_poll results.
	var old ShellResult
	if err := json.Unmarshal([]byte(`{"done":true,"output":"prefix","truncated":true,"exit_code":9,"cleanup":"confirmed"}`), &old); err != nil || !old.Truncated || old.Output != "prefix" || old.ExitCode != 9 || old.OmittedBytes != 0 {
		t.Fatal("legacy shell result changed", err)
	}
	wire, _ := json.Marshal(old)
	if strings.Contains(string(wire), "omitted_bytes") {
		t.Fatal("claimed to know legacy omitted count")
	}
}

func TestShellOutputSanitizationStaysBounded(t *testing.T) {
	for _, tc := range []struct {
		raw               string
		secrets           []string
		encoded, original string
	}{
		{strings.Repeat("x\xff", shellHalf), nil, "�", "\xff"},
		{strings.Repeat("@", shellHalf), []string{"@"}, "[redacted]", "@"},
	} {
		var b shellOutput
		b.Write([]byte(tc.raw))
		out, n := b.finish(tc.secrets)
		h, tail, ok := strings.Cut(out, fmt.Sprintf("\n[... %d bytes omitted ...]\n", n))
		if !ok || n <= 0 || len(out) > shellOutputLimit || !utf8.ValidString(out) {
			t.Fatal("expanding output unbounded")
		}
		h = strings.ReplaceAll(h, tc.encoded, tc.original)
		tail = strings.ReplaceAll(tail, tc.encoded, tc.original)
		if strings.Contains(out, "@") || !strings.HasPrefix(tc.raw, h) || !strings.HasSuffix(tc.raw, tail) || int64(len(tc.raw)-len(h)-len(tail)) != n {
			t.Fatal("unsafe rendering or wrong source byte count")
		}
	}
}

func TestShellOutputCredentialsAtGap(t *testing.T) {
	secret := strings.Repeat("private", 16) + "CREDENTIAL"
	prefix, suffix := secret[:70], secret[70:]
	// Both underlying raw windows end inside a secret, not merely a write or
	// UTF-8 boundary. Include full matches in each retained window too.
	h := secret + strings.Repeat("h", shellHalf-len(secret)-len(prefix)) + prefix
	tail := suffix + strings.Repeat("t", shellHalf-len(secret)-len(suffix)) + secret
	var b shellOutput
	b.Write([]byte(h + suffix + "middle" + prefix + tail))
	out, n := b.finish([]string{secret})
	if n <= 0 || strings.Contains(out, "private") || strings.Contains(out, "CREDENTIAL") || strings.Count(out, "[redacted]") != 2 {
		t.Fatal("partial credential crossed output gap")
	}
}
