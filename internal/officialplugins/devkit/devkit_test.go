package devkit

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"botsteam/internal/pluginkit"
)

func invoke(t *testing.T, tool string, args any) any {
	t.Helper()
	raw, err := pluginkit.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	value, err := Tools()[tool](pluginkit.Context{Workspace: "/must/not/be/accessed"}, raw)
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	encoded, err := pluginkit.Marshal(value)
	if err != nil || len(encoded) > pluginkit.MaxResultBytes {
		t.Fatalf("unbounded/invalid result: %d bytes, %v", len(encoded), err)
	}
	return value
}
func reject(t *testing.T, tool string, args any, want string) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Tools()[tool](pluginkit.Context{}, raw)
	if err == nil || !strings.Contains(err.Error(), want) || len(err.Error()) > 900 {
		t.Fatalf("%s: wanted bounded error %q, got %v", tool, want, err)
	}
}

func TestCalc(t *testing.T) {
	for _, tt := range []struct {
		expr, want, fraction string
		exact                bool
	}{
		{"1+2*3", "7", "", true}, {"(1+2)*3", "9", "", true}, {"2^3^2", "512", "", true},
		{"-2^2", "-4", "", true}, {"2^-3", "0.125", "1/8", true}, {"10-3-2", "5", "", true},
		{".5+1.5+1e-3", "2.001", "2001/1000", true}, {"0x1_F+0b1_01+1_000", "1036", "", true},
		{"(2^64-1)/3 + 0.1*3", "6148914691236517205.3", "61489146912365172053/10", true},
		{"-7%3", "-1", "", true}, {"abs(-1/2)", "0.5", "1/2", true},
		{"min(3,2,-1)+max(1,2,4)", "3", "", true}, {"floor(-1.2)+ceil(1.2)", "0", "", true},
		{"round(-1.25,1)", "-1.3", "-13/10", true}, {"round(125,-1)", "130", "", true},
		{"sqrt(4/9)", "0.66666666666666666667", "2/3", false}, {"sqrt(9/16)", "0.75", "3/4", true},
		{"sqrt(2)", "1.4142135623730950488", "", false}, {"1/3", "0.33333333333333333333", "1/3", false},
		{"1/40", "0.025", "1/40", true}, {"0^0", "1", "", true},
	} {
		t.Run(tt.expr, func(t *testing.T) {
			r := invoke(t, "calc", map[string]any{"expression": tt.expr}).(calcResult)
			if r.Result != tt.want || r.Exact != tt.exact || r.Fraction != tt.fraction {
				t.Fatalf("got %+v", r)
			}
		})
	}
	for _, tt := range []struct {
		expr      string
		precision int
		want      string
	}{
		{"1/3", 0, "0"}, {"1/3", 2, "0.33"}, {"1/8", 0, "0.125"}, {"sqrt(2)", 2, "1.41"}, {"sqrt(3)", 0, "2"},
	} {
		r := invoke(t, "calc", map[string]any{"expression": tt.expr, "precision": tt.precision}).(calcResult)
		if r.Result != tt.want {
			t.Fatalf("%s precision %d: %+v", tt.expr, tt.precision, r)
		}
	}
	for _, tt := range []struct{ expr, err string }{
		{"1/0", "division by zero"}, {"0^-1", "division by zero"}, {"1.2%2", "integers"}, {"2^1.5", "exponent"}, {"2^10001", "exponent"},
		{"(2^10000)^21", "result too large"}, {"1e999999999999999999999", "result too large"}, {"sqrt(-1)", "nonnegative"},
		{"1__0", "invalid numeric"}, {"0b102", "invalid numeric"}, {"1 2", "position"}, {"(1+2", "expected ')'"}, {"1 + )", "position 5"},
		{"min()", "argument count"}, {"round(2,101)", "round places"}, {"sin(0)", "unknown function"},
		{strings.Repeat("(", 129) + "1" + strings.Repeat(")", 129), "nesting"}, {strings.Repeat("1", 2001), "2000"},
	} {
		t.Run("reject/"+tt.err, func(t *testing.T) { reject(t, "calc", map[string]any{"expression": tt.expr}, tt.err) })
	}
	reject(t, "calc", map[string]any{"expression": "1", "precision": 101}, "precision")
	reject(t, "calc", map[string]any{"expression": "1", "precision": -1}, "precision")
	// Both big integer and huge terminating denominator remain bounded and exact.
	bigResult := invoke(t, "calc", map[string]any{"expression": "2^10000"}).(calcResult)
	if len(bigResult.Result) != 3011 || !bigResult.Exact {
		t.Fatalf("large integer: %d", len(bigResult.Result))
	}
	largeDecimal := invoke(t, "calc", map[string]any{"expression": "1/5^10000"}).(calcResult)
	if len(largeDecimal.Result) != 10002 || !largeDecimal.Exact {
		t.Fatalf("large decimal: %d", len(largeDecimal.Result))
	}
	invoke(t, "calc", map[string]any{"expression": "1/3", "precision": 100})
}

func TestTime(t *testing.T) {
	for _, tt := range []struct{ input, zone, want, offset string }{
		{"2026-11-10 12:34", "Asia/Shanghai", "2026-11-10T12:34:00+08:00", "+08:00"},
		{"2026-11-10T12:34:56", "UTC", "2026-11-10T12:34:56Z", "+00:00"},
		{"2026-11-10", "UTC", "2026-11-10T00:00:00Z", "+00:00"},
		{"0", "UTC", "1970-01-01T00:00:00Z", "+00:00"}, {"-1", "UTC", "1969-12-31T23:59:59Z", "+00:00"},
		{"1700000000", "UTC", "2023-11-14T22:13:20Z", "+00:00"}, {"1700000000123", "UTC", "2023-11-14T22:13:20.123Z", "+00:00"},
		{"2026-03-08T06:30:00Z", "America/New_York", "2026-03-08T01:30:00-05:00", "-05:00"},
		{"2026-03-08T07:30:00Z", "America/New_York", "2026-03-08T03:30:00-04:00", "-04:00"},
		{"2026-11-01T01:30:00-04:00", "America/New_York", "2026-11-01T01:30:00-04:00", "-04:00"},
		{"2026-11-01T01:30:00-05:00", "America/New_York", "2026-11-01T01:30:00-05:00", "-05:00"},
	} {
		t.Run(tt.input+tt.zone, func(t *testing.T) {
			r := invoke(t, "time", map[string]any{"op": "convert", "time": tt.input, "zone": tt.zone}).(map[string]any)
			if r["rfc3339"] != tt.want || r["utc_offset"] != tt.offset || r["zone"] != tt.zone {
				t.Fatalf("%v", r)
			}
		})
	}
	r := invoke(t, "time", map[string]any{"op": "add", "time": "2026-03-08 01:30", "zone": "America/New_York", "duration": "1h"}).(map[string]any)
	if r["rfc3339"] != "2026-03-08T03:30:00-04:00" {
		t.Fatal(r)
	}
	for _, tt := range []struct {
		duration string
		seconds  int64
	}{{"-1w2d3h30m", -790200}, {"+1s", 1}, {"0s", 0}, {"1m1h", 3660}} {
		n, err := parseDuration(tt.duration)
		if err != nil || n != tt.seconds {
			t.Fatalf("duration %s: %d %v", tt.duration, n, err)
		}
	}
	for _, tt := range []struct {
		from, to string
		seconds  int64
		human    string
	}{
		{"2026-01-01", "2026-01-04 04:05:06", 273906, "3d 4h 5m 6s"},
		{"2026-01-04 04:05:06", "2026-01-01", -273906, "-3d 4h 5m 6s"},
		{"2026-01-01T00:00:00.9Z", "2026-01-01T00:00:02.1Z", 1, "1s"},
		{"2026-01-01T00:00:02.1Z", "2026-01-01T00:00:00.9Z", -1, "-1s"},
		{"0001-01-01", "9999-12-31", 315537811200, "3652058d"},
	} {
		r := invoke(t, "time", map[string]any{"op": "diff", "time": tt.from, "to": tt.to}).(map[string]any)
		if r["seconds"] != tt.seconds || r["human"] != tt.human {
			t.Fatalf("diff: %v", r)
		}
	}
	r = invoke(t, "time", map[string]any{"op": "now"}).(map[string]any)
	for _, key := range []string{"rfc3339", "unix", "unix_ms", "zone", "utc_offset", "weekday", "iso_week", "day_of_year"} {
		if _, ok := r[key]; !ok {
			t.Fatalf("missing now field %s", key)
		}
	}
	for _, args := range []map[string]any{
		{"op": "convert", "time": "nonsense"}, {"op": "convert", "time": "123456789012"}, {"op": "convert", "time": "2026-02-30"},
		{"op": "convert", "time": "2026-03-08 02:30", "zone": "America/New_York"}, {"op": "convert"}, {"op": "diff", "time": "0"},
	} {
		reject(t, "time", args, "use RFC3339")
	}
	reject(t, "time", map[string]any{"op": "now", "zone": "Mars/Olympus"}, "IANA")
	reject(t, "time", map[string]any{"op": "now", "zone": "../../etc/passwd"}, "IANA")
	for _, d := range []string{"", "-", "1.5h", "1h-2m", "99999999999999999w", "3155760001s", "1x"} {
		reject(t, "time", map[string]any{"op": "add", "time": "0", "duration": d}, "duration")
	}
	reject(t, "time", map[string]any{"op": "add", "time": "9999-12-31", "duration": "2d"}, "result time")
	reject(t, "time", map[string]any{"op": "bad"}, "op")
}

func TestHash(t *testing.T) {
	for _, tt := range []struct{ algorithm, digest string }{
		{"md5", "900150983cd24fb0d6963f7d28e17f72"}, {"sha1", "a9993e364706816aba3e25717850c26c9cd0d89d"},
		{"sha256", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{"sha512", "ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f"},
		{"crc32", "352441c2"},
	} {
		for _, enc := range []string{"utf8", "hex", "base64"} {
			text := map[string]string{"utf8": "abc", "hex": "616263", "base64": "YWJj"}[enc]
			r := invoke(t, "hash", map[string]any{"text": text, "algorithm": tt.algorithm, "input_encoding": enc}).(map[string]any)
			digest, _ := hex.DecodeString(tt.digest)
			if r["hex"] != tt.digest || r["base64"] != base64.StdEncoding.EncodeToString(digest) || r["bytes"] != 3 {
				t.Fatalf("%s/%s: %v", tt.algorithm, enc, r)
			}
		}
	}
	invoke(t, "hash", map[string]any{"text": strings.Repeat("x", maxTextBytes)})
	invoke(t, "hash", map[string]any{"text": ""})
	reject(t, "hash", map[string]any{}, "required")
	reject(t, "hash", map[string]any{"text": strings.Repeat("x", maxTextBytes+1)}, "64 KiB")
	reject(t, "hash", map[string]any{"text": "x", "algorithm": "SHA256"}, "algorithm")
	reject(t, "hash", map[string]any{"text": "x", "input_encoding": "hex"}, "invalid")
	reject(t, "hash", map[string]any{"text": "@", "input_encoding": "base64"}, "invalid")
	reject(t, "hash", map[string]any{"text": "x", "input_encoding": "bad"}, "input_encoding")
}

func TestEncode(t *testing.T) {
	for _, tt := range []struct{ enc, dec string }{
		{"base64-encode", "base64-decode"}, {"base64url-encode", "base64url-decode"}, {"hex-encode", "hex-decode"},
		{"url-encode", "url-decode"}, {"html-escape", "html-unescape"},
	} {
		for _, text := range []string{"", "Hello 世界 +/%&\"'<>\x00"} {
			r := invoke(t, "encode", map[string]any{"op": tt.enc, "text": text}).(map[string]any)
			back := invoke(t, "encode", map[string]any{"op": tt.dec, "text": r["text"]}).(map[string]any)
			if back["text"] != text {
				t.Fatalf("%s: %v", tt.enc, back)
			}
		}
	}
	for _, tt := range []struct{ op, text, want string }{
		{"base64-decode", "YQ", "a"}, {"base64-decode", "YQ==", "a"}, {"base64url-decode", "YQ==", "a"},
		{"url-encode", "a b+c/d~", "a+b%2Bc%2Fd~"}, {"html-unescape", "&lt;&amp;", "<&"},
	} {
		r := invoke(t, "encode", map[string]any{"op": tt.op, "text": tt.text}).(map[string]any)
		if r["text"] != tt.want {
			t.Fatal(r)
		}
	}
	for _, tt := range []struct{ op, text string }{{"hex-decode", "ff00"}, {"base64-decode", "/wA="}, {"url-decode", "%FF%00"}} {
		r := invoke(t, "encode", map[string]any{"op": tt.op, "text": tt.text}).(map[string]any)
		if r["utf8"] != false || r["hex"] != "ff00" || r["bytes"] != 2 {
			t.Fatal(r)
		}
	}
	for _, tt := range []struct{ op, text string }{{"base64-decode", "?"}, {"base64-decode", "Y"}, {"base64-decode", "YR=="}, {"base64-decode", "YQ\n=="}, {"hex-decode", "f"}, {"url-decode", "%0"}, {"url-decode", "%GG"}} {
		reject(t, "encode", map[string]any{"op": tt.op, "text": tt.text}, "invalid")
	}
	reject(t, "encode", map[string]any{"op": "bad", "text": "x"}, "unknown op")
	reject(t, "encode", map[string]any{"op": "hex-encode", "text": strings.Repeat("x", maxTextBytes+1)}, "64 KiB")
	invoke(t, "encode", map[string]any{"op": "html-escape", "text": strings.Repeat("&", maxTextBytes)})
}

func jwt(payload string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".c2ln"
}
func TestJWT(t *testing.T) {
	for _, tt := range []struct {
		payload, expires string
		expired          bool
	}{
		{`{"sub":"a","exp":0}`, "1970-01-01T00:00:00Z", true},
		{`{"exp":4102444800}`, "2100-01-01T00:00:00Z", false},
		{`{"exp":0.5}`, "1970-01-01T00:00:00.5Z", true},
	} {
		r := invoke(t, "encode", map[string]any{"op": "jwt-decode", "text": jwt(tt.payload)}).(map[string]any)
		if r["signature_verified"] != false || r["note"] != "signature is NOT verified" || r["expires_at"] != tt.expires || r["expired"] != tt.expired {
			t.Fatal(r)
		}
		if _, ok := r["signature"]; ok {
			t.Fatal("signature leaked")
		}
	}
	r := invoke(t, "encode", map[string]any{"op": "jwt-decode", "text": jwt(`{"sub":"a"}`)}).(map[string]any)
	if _, ok := r["expired"]; ok {
		t.Fatal(r)
	}
	for _, payload := range []string{`[]`, `null`, `{} {}`, `{"exp":"bad"}`, `{"exp":1e999999999}`, `{"exp":1e-999999999}`, `{"exp":1e30}`, `{"x":` + strings.Repeat("[", 33) + "0" + strings.Repeat("]", 33) + "}"} {
		reject(t, "encode", map[string]any{"op": "jwt-decode", "text": jwt(payload)}, "JWT")
	}
	for _, text := range []string{"not.jwt", "@@.e30.", "e30.e30.%%"} {
		reject(t, "encode", map[string]any{"op": "jwt-decode", "text": text}, "JWT")
	}
}

func TestUUID(t *testing.T) {
	seen := map[string]bool{}
	for _, v := range []int{4, 7} {
		before := time.Now().UnixMilli()
		r := invoke(t, "uuid", map[string]any{"version": v, "count": 50}).(map[string]any)
		after := time.Now().UnixMilli()
		ids := r["uuids"].([]string)
		if len(ids) != 50 {
			t.Fatal(len(ids))
		}
		re := regexp.MustCompile(fmt.Sprintf(`^[0-9a-f]{8}-[0-9a-f]{4}-%d[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`, v))
		for _, id := range ids {
			if !re.MatchString(id) || seen[id] {
				t.Fatalf("bad/duplicate UUID: %s", id)
			}
			seen[id] = true
			if v == 7 {
				n, err := strconv.ParseInt(strings.ReplaceAll(id, "-", "")[:12], 16, 64)
				if err != nil || n < before || n > after {
					t.Fatalf("v7 timestamp: %d, %v", n, err)
				}
			}
		}
	}
	invoke(t, "uuid", map[string]any{})
	for _, args := range []map[string]any{{"version": 5}, {"version": 8}, {"count": 0}, {"count": 51}} {
		reject(t, "uuid", args, "must be")
	}
}

func TestRegex(t *testing.T) {
	r := invoke(t, "regex", map[string]any{"pattern": `(?P<word>[a-z]+)([0-9]+)?`, "text": "你 Ab12 CD", "flags": "i", "replace": "${word}:$2"}).(regexResult)
	if !r.Matched || r.Count != 2 || r.Matches[0].Start != 4 || r.Matches[0].End != 8 || r.Matches[0].Named["word"] != "Ab" || r.Matches[0].Groups[1] != "12" || r.Matches[1].Groups[1] != "" || *r.Replaced != "你 Ab:12 CD:" || *r.ReplacedTruncated {
		t.Fatalf("%+v", r)
	}
	for _, tt := range []struct {
		pattern, flags, text string
		count                int
	}{{"^x", "m", "a\nx", 1}, {"a.b", "s", "a\nb", 1}, {"z", "", "abc", 0}, {"a*", "", "b", 2}} {
		r := invoke(t, "regex", map[string]any{"pattern": tt.pattern, "flags": tt.flags, "text": tt.text}).(regexResult)
		if r.Count != tt.count {
			t.Fatalf("%+v", r)
		}
	}
	r = invoke(t, "regex", map[string]any{"pattern": "x", "text": strings.Repeat("x", 101), "max_matches": 100}).(regexResult)
	if r.Count != 101 || len(r.Matches) != 100 || !r.Truncated {
		t.Fatal(r)
	}
	r = invoke(t, "regex", map[string]any{"pattern": ".+", "text": strings.Repeat("你", 501)}).(regexResult)
	if utf8.RuneCountInString(r.Matches[0].Text) != 500 || !r.Truncated {
		t.Fatal(r)
	}
	r = invoke(t, "regex", map[string]any{"pattern": "x", "text": strings.Repeat("x", 1000), "replace": strings.Repeat("你", 1000)}).(regexResult)
	if !*r.ReplacedTruncated || len(*r.Replaced) > maxTextBytes || !utf8.ValidString(*r.Replaced) {
		t.Fatal("replacement not bounded UTF-8")
	}
	for _, args := range []map[string]any{
		{"pattern": "(?=x)", "text": "x"}, {"pattern": `(x)\1`, "text": "xx"}, {"pattern": "[", "text": "x"},
	} {
		reject(t, "regex", args, "lookaround or backreferences")
	}
	for _, args := range []map[string]any{
		{"pattern": "", "text": "x"}, {"pattern": strings.Repeat("x", 1001), "text": "x"},
		{"pattern": "x", "text": strings.Repeat("x", maxTextBytes+1)}, {"pattern": "x", "text": "x", "flags": "ii"}, {"pattern": "x", "text": "x", "flags": "g"},
		{"pattern": "x", "text": "x", "max_matches": 0}, {"pattern": "x", "text": "x", "max_matches": 101},
		{"pattern": strings.Repeat("(x)", 33), "text": "x"}, {"pattern": "x", "text": strings.Repeat("x", 1000), "replace": strings.Repeat("$1", 3000)},
	} {
		reject(t, "regex", args, "")
	}
	// Compare replacement semantics against RE2 for representative edge cases.
	re := regexp.MustCompile(`(?P<n>a)(b)?`)
	text := "ab a"
	for _, template := range []string{"$1", "${n}:$2", "$$1", "$1x", "${1}x", "$01", "$0", "${missing}", "${", "$-", "$$$1", "$99999999999999999999999", "$1$2"} {
		got, cut := replaceBounded(re, text, re.FindAllStringSubmatchIndex(text, -1), template)
		if want := re.ReplaceAllString(text, template); got != want || cut {
			t.Fatalf("template %q: got %q, want %q", template, got, want)
		}
	}
	// Empty matches and maximum escaped text remain inside the protocol cap.
	invoke(t, "regex", map[string]any{"pattern": "a*", "text": strings.Repeat("x", maxTextBytes)})
	invoke(t, "regex", map[string]any{"pattern": "(.)", "text": strings.Repeat("\x00", maxTextBytes/4), "max_matches": 100, "replace": "\x00"})
}

func TestStrictArgsAndServe(t *testing.T) {
	for name, handler := range Tools() {
		for _, raw := range []string{"null", "[]", `{"unknown":1}`, `{"text":null}`, `{} {}`, `{"count":"secret"}`, `{"` + strings.Repeat("x", 2000) + `":1}`} {
			_, err := handler(pluginkit.Context{}, json.RawMessage(raw))
			if err == nil || len(err.Error()) > 900 || strings.Contains(err.Error(), "secret") {
				t.Fatalf("%s accepted/leaked malformed args: %v", name, err)
			}
		}
	}
	request := `{"protocol":1,"call_id":"test-serve","tool":"calc","args":{"expression":"1/8"},"context":{"project_id":"p","task_id":"t","workspace":"/must/not/read"}}`
	var output bytes.Buffer
	if err := pluginkit.Serve(strings.NewReader(request), &output, Tools()); err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Protocol int        `json:"protocol"`
		CallID   string     `json:"call_id"`
		Result   calcResult `json:"result"`
		Error    string     `json:"error"`
	}
	dec := json.NewDecoder(&output)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&reply); err != nil || reply.Protocol != 1 || reply.CallID != "test-serve" || reply.Error != "" || reply.Result.Result != "0.125" {
		t.Fatalf("reply: %+v, %v", reply, err)
	}
}

func TestManifestAndNoIOImports(t *testing.T) {
	raw, err := os.ReadFile("../../../resources/plugins/devkit/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 64<<10 {
		t.Fatal("manifest too large")
	}
	var manifest struct {
		Protocol     int      `json:"protocol"`
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		Version      string   `json:"version"`
		Description  string   `json:"description"`
		Command      string   `json:"command"`
		Args         []string `json:"args"`
		Capabilities []string `json:"capabilities"`
		Tools        []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Schema      json.RawMessage `json:"input_schema"`
		} `json:"tools"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Protocol != 1 || manifest.ID != "devkit" || manifest.Command != "plugin-devkit" || manifest.Version != "1.0.0" || len(manifest.Capabilities) != 0 || len(manifest.Args) != 0 || utf8.RuneCountInString(manifest.Description) > 2048 {
		t.Fatal("manifest metadata")
	}
	names := map[string]bool{}
	for _, tool := range manifest.Tools {
		if Tools()[tool.Name] == nil || names[tool.Name] || !regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`).MatchString(tool.Name) || utf8.RuneCountInString(tool.Description) > 1024 {
			t.Fatalf("manifest tool %s", tool.Name)
		}
		names[tool.Name] = true
		if len(tool.Schema) > 8<<10 {
			t.Fatal("schema too large")
		}
		var schema map[string]any
		if err := json.Unmarshal(tool.Schema, &schema); err != nil {
			t.Fatal(err)
		}
		checkSchema(t, schema, 1)
		if schema["type"] != "object" || schema["required"] == nil {
			t.Fatal("root schema")
		}
	}
	if len(names) != len(Tools()) {
		t.Fatal("manifest/table mismatch")
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		ast, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range ast.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if path == "os" || path == "io/fs" || strings.HasPrefix(path, "net/") || path == "net" || path == "os/exec" {
				t.Fatalf("forbidden runtime import %s in %s", path, file)
			}
		}
	}
}
func checkSchema(t *testing.T, schema map[string]any, depth int) {
	t.Helper()
	if depth > 4 {
		t.Fatal("schema too deep")
	}
	allowed := strings.Fields("type description properties required additionalProperties enum minimum maximum minLength maxLength items minItems maxItems default")
	for key := range schema {
		found := false
		for _, a := range allowed {
			if a == key {
				found = true
			}
		}
		if !found {
			t.Fatalf("unknown schema keyword %s", key)
		}
	}
	if schema["type"] == "object" {
		if schema["additionalProperties"] != false {
			t.Fatal("object is not closed")
		}
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatal("object properties missing")
		}
		for _, child := range properties {
			checkSchema(t, child.(map[string]any), depth+1)
		}
	}
	if child, ok := schema["items"].(map[string]any); ok {
		checkSchema(t, child, depth+1)
	}
}

func FuzzTools(f *testing.F) {
	for _, seed := range []string{`{}`, `null`, `{"expression":"2^3^2"}`, `{"op":"jwt-decode","text":"e30.e30."}`, `{"pattern":"a*","text":"你"}`, `{"version":7}`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			return
		}
		for _, handler := range Tools() {
			value, err := handler(pluginkit.Context{}, json.RawMessage(input))
			if err == nil {
				b, err := pluginkit.Marshal(value)
				if err != nil || len(b) > pluginkit.MaxResultBytes {
					t.Fatal("invalid result")
				}
			}
		}
	})
}
