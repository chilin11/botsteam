package devkit

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"botsteam/internal/pluginkit"
)

// zoneinfo.zip is the public-domain IANA database distributed with Go 1.27.3.
// LoadLocation would probe OS files/environment first, even with time/tzdata.
// LoadLocationFromTZData + this embedded archive avoids those reads entirely.
//
//go:embed zoneinfo.zip
var zoneArchive []byte

var unixInput = regexp.MustCompile(`^[+-]?[0-9]+$`)
var durationPart = regexp.MustCompile(`([0-9]+)([wdhms])`)

const timeFormats = "use RFC3339, YYYY-MM-DD[ HH:MM[:SS]], YYYY-MM-DDTHH:MM[:SS], Unix seconds (1–11 digits) or milliseconds (13 digits)"

func location(name string) (*time.Location, error) {
	if name == "UTC" {
		return time.UTC, nil
	}
	if name == "" || len(name) > 100 || strings.ContainsAny(name, "\\\x00") || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
		return nil, errors.New("unknown zone; use an IANA name such as UTC or Asia/Shanghai")
	}
	archive, err := zip.NewReader(bytes.NewReader(zoneArchive), int64(len(zoneArchive)))
	if err == nil {
		for _, f := range archive.File {
			if f.Name != name {
				continue
			}
			r, err := f.Open()
			if err != nil {
				break
			}
			data, err := io.ReadAll(io.LimitReader(r, 1<<20))
			r.Close()
			if err == nil {
				if zone, err := time.LoadLocationFromTZData(name, data); err == nil {
					return zone, nil
				}
			}
			break
		}
	}
	return nil, errors.New("unknown zone; use an IANA name such as UTC or Asia/Shanghai")
}

func parseInstant(s string, zone *time.Location) (time.Time, error) {
	bad := func() (time.Time, error) { return time.Time{}, errors.New("unparseable time; " + timeFormats) }
	if len(s) == 0 || len(s) > 100 {
		return bad()
	}
	if unixInput.MatchString(s) {
		digits := len(strings.TrimLeft(s, "+-"))
		if digits > 11 && digits != 13 {
			return bad()
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return bad()
		}
		var t time.Time
		if digits == 13 {
			t = time.UnixMilli(n)
		} else {
			t = time.Unix(n, 0)
		}
		t = t.In(zone)
		if t.Year() < 1 || t.Year() > 9999 {
			return bad()
		}
		return t, nil
	}
	if t, err := time.ParseInLocation(time.RFC3339Nano, s, time.UTC); err == nil {
		t = t.In(zone)
		if t.Year() < 1 || t.Year() > 9999 {
			return bad()
		}
		return t, nil
	}
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, zone); err == nil {
			// Reject nonexistent DST wall times instead of silently normalizing them.
			if t.Format(layout) != s {
				return bad()
			}
			return t, nil
		}
	}
	return bad()
}

// Durations are elapsed seconds, including d=24h and w=7d, not calendar days.
func parseDuration(s string) (int64, error) {
	bad := func() (int64, error) {
		return 0, errors.New("duration must be signed integer units w d h m s, e.g. -1w2d3h30m; maximum 100 years")
	}
	if s == "" || len(s) > 200 {
		return bad()
	}
	sign := int64(1)
	if s[0] == '-' || s[0] == '+' {
		if s[0] == '-' {
			sign = -1
		}
		s = s[1:]
	}
	parts := durationPart.FindAllStringSubmatchIndex(s, -1)
	end, total := 0, int64(0)
	for _, part := range parts {
		if part[0] != end {
			return bad()
		}
		n, err := strconv.ParseInt(s[part[2]:part[3]], 10, 64)
		if err != nil {
			return bad()
		}
		unit := map[byte]int64{'w': 604800, 'd': 86400, 'h': 3600, 'm': 60, 's': 1}[s[part[4]]]
		if n > 3155760000/unit || total > 3155760000-n*unit {
			return bad()
		}
		total += n * unit
		end = part[1]
	}
	if end != len(s) || len(parts) == 0 {
		return bad()
	}
	return total * sign, nil
}

func timeTool(_ pluginkit.Context, raw json.RawMessage) (any, error) {
	a := struct {
		Op       string `json:"op"`
		Time     string `json:"time"`
		To       string `json:"to"`
		Zone     string `json:"zone"`
		Duration string `json:"duration"`
	}{Zone: "UTC"}
	if err := decodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := enumArg("op", a.Op, "now", "convert", "add", "diff"); err != nil {
		return nil, err
	}
	if len(a.Time) > 100 || len(a.To) > 100 || len(a.Duration) > 200 {
		return nil, errors.New("time/to maximum 100 characters; duration maximum 200")
	}
	zone, err := location(a.Zone)
	if err != nil {
		return nil, err
	}
	var t time.Time
	if a.Op == "now" {
		t = time.Now().In(zone)
	} else {
		t, err = parseInstant(a.Time, zone)
		if err != nil {
			return nil, err
		}
	}
	switch a.Op {
	case "add":
		seconds, err := parseDuration(a.Duration)
		if err != nil {
			return nil, err
		}
		t = t.Add(time.Duration(seconds) * time.Second)
		if t.Year() < 1 || t.Year() > 9999 {
			return nil, errors.New("result time must be within years 0001–9999")
		}
	case "diff":
		to, err := parseInstant(a.To, zone)
		if err != nil {
			return nil, err
		}
		// Sub saturates at ~292 years. Unix subtraction is safe across years 1–9999.
		seconds := to.Unix() - t.Unix()
		if seconds > 0 && to.Nanosecond() < t.Nanosecond() {
			seconds--
		}
		if seconds < 0 && to.Nanosecond() > t.Nanosecond() {
			seconds++
		}
		return map[string]any{"seconds": seconds, "human": humanSeconds(seconds), "from": formatInstant(t), "to": formatInstant(to)}, nil
	}
	_, offset := t.Zone()
	sign := "+"
	if offset < 0 {
		sign = "-"
		offset = -offset
	}
	year, week := t.ISOWeek()
	return map[string]any{"rfc3339": formatInstant(t), "unix": t.Unix(), "unix_ms": t.UnixMilli(), "zone": a.Zone, "utc_offset": fmt.Sprintf("%s%02d:%02d", sign, offset/3600, (offset%3600)/60), "weekday": t.Weekday().String(), "iso_week": fmt.Sprintf("%04d-W%02d", year, week), "day_of_year": t.YearDay()}, nil
}

func humanSeconds(n int64) string {
	sign := ""
	if n < 0 {
		sign = "-"
		n = -n
	}
	var parts []string
	for _, unit := range []struct {
		size int64
		name string
	}{{86400, "d"}, {3600, "h"}, {60, "m"}, {1, "s"}} {
		if n >= unit.size {
			parts = append(parts, strconv.FormatInt(n/unit.size, 10)+unit.name)
			n %= unit.size
		}
	}
	if len(parts) == 0 {
		return "0s"
	}
	return sign + strings.Join(parts, " ")
}
