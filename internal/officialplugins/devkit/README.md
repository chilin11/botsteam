# devkit native plugin

Six pure-local developer tools. Runtime handlers do not open files, access the
network, invoke processes, inspect environment variables, or use the workspace.
The only external inputs are the system clock (`time now`, UUID v7 and JWT
expiry checks) and `crypto/rand` (UUIDs). No capabilities are requested.

The executable serves one protocol-v1 request with `pluginkit.Main(Tools())`.
Build/package installation is intentionally handled outside this package.
`resources/plugins/devkit/plugin.json` is the authoritative tool schema.

## Tools and bounds

- `calc(expression, precision=20)` uses `big.Rat` throughout. Grammar, from
  lowest to highest precedence: binary `+ -`, binary `* / %`, unary `+ -`,
  right-associative `^`. Parentheses override precedence; `-2^2 = -4`,
  `2^3^2 = 512`, `2^-3 = 0.125`. `%` requires integers and uses Go's signed
  remainder. Integer powers are in [-10000, 10000]; `0^0 = 1`.
  Literals: decimal (`1.`, `.5`, `1.5`), scientific (`1e-3`), hexadecimal
  (`0x1F`) and binary (`0b101`), with `_` only between digits.
  Functions: `abs(x)`, `min(a,...)`, `max(a,...)`, `floor(x)`, `ceil(x)`,
  `round(x[,n])` (n in [-100,100], ties away from zero), `sqrt(x)`.
  Square roots of rational perfect squares are exact. Other square roots are
  rounded to `precision` decimal places before subsequent operations; error
  propagation is not interval arithmetic, but `exact` stays false thereafter.
  Complete terminating decimal results ignore precision. Recurring results
  are rounded to precision (0..100). `fraction` preserves the exact rational
  value even if its displayed decimal is rounded; it is omitted after any
  approximate square root. Limits: 2000 characters, 128 parser nesting levels,
  128 function arguments, 200000 bits per reduced numerator/denominator,
  cumulative 20000000 result bits, decimal scientific scale +/-60000. Invalid
  inputs produce short errors with 1-based character positions.
- `time(op, time?, to?, zone="UTC", duration?)` supports now/convert/add/diff.
  Input forms and calendar output are listed in the manifest. Diff truncates
  subsecond differences toward zero and is safe across years 0001..9999.
  Durations use a single leading sign and integer w/d/h/m/s components,
  maximum 3155760000 seconds (100 Julian years); days/weeks are fixed elapsed
  24h/168h, not calendar increments. Nonexistent DST wall times are rejected;
  explicit RFC3339 offsets disambiguate repeated times. Date/time/zone strings
  are at most 100 bytes; durations at most 200 bytes.
- `hash(text, algorithm="sha256", input_encoding="utf8")` supports md5, sha1,
  sha256, sha512, IEEE crc32. Input encodings: utf8/hex/base64. MD5/SHA1 are
  legacy checksum utilities, not recommendations for cryptographic security.
- `encode(text, op)` supports base64/base64url/hex, URL query components and
  HTML entities, plus JWT decoding. URL spaces are `+`; `+` decodes as space.
  Base64 decoders accept canonical padded and unpadded forms, reject whitespace
  and nonzero pad bits. Invalid decoded UTF-8 returns hex/byte count instead.
  JWT requires three parts and object header/payload; signature is never
  returned or verified. Expiry is advisory, not authentication. JSON nesting
  <=32; exp number <=64 characters, exponent +/-1000, years 0001..9999.
- `uuid(version=4, count=1)` supports v4/v7 and count 1..50. V7 follows RFC 9562
  with random remaining bits, not a monotonic sequence in the same millisecond.
- `regex(pattern, text, flags="", max_matches=20, replace?)` uses Go RE2,
  1000-character patterns and <=32 capture groups. Flags i/m/s may occur once
  each. Total count includes all nonoverlapping matches; 1..100 matches are
  displayed with UTF-8 byte offsets. Match/capture text is clipped to 500
  characters and a shared 16 KiB display-byte budget; `truncated` flags either
  match omission or display clipping. Replacement supports Go `$1`, `${name}`,
  `$$` semantics, applies to all matches, and streams to a 64 KiB UTF-8-safe
  buffer with `replaced_truncated`. Work cap: template bytes * total matches
  <=4000000. At worst, RE2 retains about 35 MiB of match-index data.

All text/replacement inputs are <=64 KiB **bytes**, regardless of schema string
character limits. JSON argument objects are additionally <=128 KiB (current
pluginkit limit); escaped/control-heavy strings can reach that limit before
64 KiB of decoded text. Protocol request <=256 KiB, result <=768 KiB. Unknown
arguments, null fields, case-variant argument names, bad types and unsupported
values are rejected. There are no background workers or input-dependent
unbounded loops. Output uses compact snake_case JSON.

## Embedded zones

`zoneinfo.zip` (408467 bytes) is the public-domain IANA time zone database
shipped in the local Go 1.27.3 distribution (`lib/time/zoneinfo.zip`). IANA TZ
code/data is public domain; see <https://www.iana.org/time-zones> for provenance.
It is embedded as data, not opened at runtime. Keep it updated with future
IANA rule changes. `_ "time/tzdata"` is also imported for cross-platform support,
but handlers deliberately use `time.LoadLocationFromTZData`, not `LoadLocation`:
the latter probes system files and environment first, even with tzdata linked.
RFC3339 parsing explicitly uses UTC rather than lazy `time.Local`.

## Verification

Run only these packages (the repository may have unrelated in-flight changes):

```sh
gofmt -l internal/officialplugins/devkit cmd/plugin-devkit
go vet ./internal/officialplugins/devkit/... ./cmd/plugin-devkit/
go test -count=1 -race ./internal/officialplugins/devkit/...
SCRATCH=${PI_SCRATCH_DIR:-$(mktemp -d)}
go build -o "$SCRATCH/plugin-devkit" ./cmd/plugin-devkit
GOOS=windows GOARCH=amd64 go build -o "$SCRATCH/plugin-devkit.exe" ./cmd/plugin-devkit
```

Tests cover every tool, boundary/rejection cases, output bounds, full Serve
protocol handling, exact manifest/tool-table parity, schema restrictions and
forbidden runtime imports. Fuzz seed cases run in the normal test suite.
