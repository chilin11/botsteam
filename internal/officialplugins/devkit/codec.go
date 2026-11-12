package devkit

import (
	"bytes"
	"crypto/md5" // Developer checksum, not a security recommendation.
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"html"
	"io"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"botsteam/internal/pluginkit"
)

func decodeBase64(text string, url bool) ([]byte, error) {
	// Accept the two canonical padding forms, but not whitespace or bad pad bits.
	if strings.ContainsAny(text, " \t\r\n") {
		return nil, errors.New("invalid base64; whitespace is not accepted")
	}
	enc, raw := base64.StdEncoding.Strict(), base64.RawStdEncoding.Strict()
	if url {
		enc, raw = base64.URLEncoding.Strict(), base64.RawURLEncoding.Strict()
	}
	if strings.Contains(text, "=") {
		return enc.DecodeString(text)
	}
	return raw.DecodeString(text)
}

func hashTool(_ pluginkit.Context, raw json.RawMessage) (any, error) {
	a := struct {
		Text      *string `json:"text"`
		Algorithm string  `json:"algorithm"`
		Encoding  string  `json:"input_encoding"`
	}{Algorithm: "sha256", Encoding: "utf8"}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	text, err := textArg("text", a.Text)
	if err != nil {
		return nil, err
	}
	if err := enumArg("algorithm", a.Algorithm, "md5", "sha1", "sha256", "sha512", "crc32"); err != nil {
		return nil, err
	}
	if err := enumArg("input_encoding", a.Encoding, "utf8", "hex", "base64"); err != nil {
		return nil, err
	}
	data := []byte(text)
	switch a.Encoding {
	case "hex":
		data, err = hex.DecodeString(text)
	case "base64":
		data, err = decodeBase64(text, false)
	}
	if err != nil {
		return nil, errors.New("invalid input_encoding data; check hex/base64 syntax")
	}
	var digest []byte
	switch a.Algorithm {
	case "md5":
		s := md5.Sum(data)
		digest = s[:]
	case "sha1":
		s := sha1.Sum(data)
		digest = s[:]
	case "sha256":
		s := sha256.Sum256(data)
		digest = s[:]
	case "sha512":
		s := sha512.Sum512(data)
		digest = s[:]
	case "crc32":
		digest = make([]byte, 4)
		binary.BigEndian.PutUint32(digest, crc32.ChecksumIEEE(data))
	}
	return map[string]any{"algorithm": a.Algorithm, "hex": hex.EncodeToString(digest), "base64": base64.StdEncoding.EncodeToString(digest), "bytes": len(data)}, nil
}

func encodeTool(_ pluginkit.Context, raw json.RawMessage) (any, error) {
	var a struct {
		Text *string `json:"text"`
		Op   string  `json:"op"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	text, err := textArg("text", a.Text)
	if err != nil {
		return nil, err
	}
	var output []byte
	switch a.Op {
	case "base64-encode":
		output = []byte(base64.StdEncoding.EncodeToString([]byte(text)))
	case "base64url-encode":
		output = []byte(base64.RawURLEncoding.EncodeToString([]byte(text)))
	case "base64-decode":
		output, err = decodeBase64(text, false)
	case "base64url-decode":
		output, err = decodeBase64(text, true)
	case "hex-encode":
		output = []byte(hex.EncodeToString([]byte(text)))
	case "hex-decode":
		output, err = hex.DecodeString(text)
	case "url-encode":
		output = []byte(queryEscape(text))
	case "url-decode":
		output, err = queryUnescape(text)
	case "html-escape":
		output = []byte(html.EscapeString(text))
	case "html-unescape":
		output = []byte(html.UnescapeString(text))
	case "jwt-decode":
		return decodeJWT(text)
	default:
		return nil, errors.New("unknown op; use a documented encode/decode operation")
	}
	if err != nil {
		return nil, errors.New("invalid encoded text; check the selected encoding and padding")
	}
	if !utf8.Valid(output) {
		return map[string]any{"utf8": false, "hex": hex.EncodeToString(output), "bytes": len(output)}, nil
	}
	return map[string]any{"text": string(output)}, nil
}

// Query-component percent encoding, without importing net/url. Spaces are '+'.
func queryEscape(s string) string {
	const digits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-_.~", rune(c)):
			b.WriteByte(c)
		case c == ' ':
			b.WriteByte('+')
		default:
			b.WriteByte('%')
			b.WriteByte(digits[c>>4])
			b.WriteByte(digits[c&15])
		}
	}
	return b.String()
}
func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}
func queryUnescape(s string) ([]byte, error) {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '+':
			out = append(out, ' ')
		case '%':
			if i+2 >= len(s) || unhex(s[i+1]) < 0 || unhex(s[i+2]) < 0 {
				return nil, errors.New("invalid percent escape")
			}
			out = append(out, byte(unhex(s[i+1])*16+unhex(s[i+2])))
			i += 2
		default:
			out = append(out, s[i])
		}
	}
	return out, nil
}

func jwtObject(part string) (map[string]any, error) {
	b, err := decodeBase64(part, true)
	if err != nil || !utf8.Valid(b) {
		return nil, errors.New("JWT header/payload must be base64url JSON objects")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var obj map[string]any
	if dec.Decode(&obj) != nil || obj == nil || dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("JWT header/payload must be JSON objects")
	}
	// Avoid reflecting arbitrarily deep JSON trees in results.
	depth := 0
	inString, escape := false, false
	for _, c := range b {
		if inString {
			if escape {
				escape = false
			} else if c == '\\' {
				escape = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{', '[':
			depth++
			if depth > 32 {
				return nil, errors.New("JWT JSON nesting exceeds 32")
			}
		case '}', ']':
			depth--
		}
	}
	return obj, nil
}
func decodeJWT(text string) (any, error) {
	parts := strings.Split(text, ".")
	if len(parts) != 3 {
		return nil, errors.New("JWT must have three dot-separated parts")
	}
	header, err := jwtObject(parts[0])
	if err != nil {
		return nil, err
	}
	payload, err := jwtObject(parts[1])
	if err != nil {
		return nil, err
	}
	// Validate syntax only. The signature is neither verified nor returned.
	if _, err := decodeBase64(parts[2], true); err != nil {
		return nil, errors.New("invalid JWT signature encoding")
	}
	result := map[string]any{"header": header, "payload": payload, "signature_verified": false, "note": "signature is NOT verified"}
	if value, ok := payload["exp"]; ok {
		n, ok := value.(json.Number)
		if !ok {
			return nil, errors.New("JWT exp must be a numeric Unix timestamp")
		}
		if len(n) > 64 {
			return nil, errors.New("JWT exp is too large")
		}
		if i := strings.IndexAny(string(n), "eE"); i >= 0 {
			e, err := strconv.Atoi(string(n)[i+1:])
			if err != nil || e < -1000 || e > 1000 {
				return nil, errors.New("JWT exp exponent is too large")
			}
		}
		r, ok := new(big.Rat).SetString(string(n))
		if !ok || r.Cmp(big.NewRat(-62135596800, 1)) < 0 || r.Cmp(big.NewRat(253402300799, 1)) > 0 {
			return nil, errors.New("JWT exp must be within years 0001–9999")
		}
		scaled := new(big.Int).Quo(new(big.Int).Mul(r.Num(), big.NewInt(1e9)), r.Denom())
		sec, ns := new(big.Int), new(big.Int)
		sec.QuoRem(scaled, big.NewInt(1e9), ns)
		t := time.Unix(sec.Int64(), ns.Int64()).UTC()
		result["expires_at"] = formatInstant(t)
		result["expired"] = !time.Now().UTC().Before(t)
	}
	return result, nil
}
