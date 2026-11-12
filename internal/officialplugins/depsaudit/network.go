package depsaudit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"botsteam/internal/pluginkit"
)

// Not configurable from model input. Tests replace this with a local server.
var baseURL = "https://api.osv.dev"
var apiClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirect refused") }}
var validVulnID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,149}$`)

type osvQuery struct {
	Package struct {
		Name      string `json:"name"`
		Ecosystem string `json:"ecosystem"`
	} `json:"package"`
	Version   string `json:"version"`
	PageToken string `json:"page_token,omitempty"`
}

func makeQuery(p pkg) osvQuery {
	var q osvQuery
	q.Package.Name = p.Name
	q.Package.Ecosystem = p.Ecosystem
	q.Version = p.Version
	return q
}

type vulnerability struct {
	ID       string   `json:"id"`
	Aliases  []string `json:"aliases"`
	Summary  string   `json:"summary"`
	Severity string   `json:"severity"`
	CVSS     string   `json:"cvss,omitempty"`
	Fixed    []string `json:"fixed"`
	URL      string   `json:"url"`
}
type osvDetail struct {
	ID               string   `json:"id"`
	Aliases          []string `json:"aliases"`
	Summary          string   `json:"summary"`
	Details          string   `json:"details"`
	Withdrawn        string   `json:"withdrawn"`
	DatabaseSpecific struct {
		Severity string `json:"severity"`
	} `json:"database_specific"`
	Severity []struct {
		Score string `json:"score"`
	} `json:"severity"`
	Affected []struct {
		Package struct {
			Name      string `json:"name"`
			Ecosystem string `json:"ecosystem"`
		} `json:"package"`
		Ranges []struct {
			Events []struct {
				Fixed string `json:"fixed"`
			} `json:"events"`
		} `json:"ranges"`
	} `json:"affected"`
}

func clip(text string, n int) string {
	r := []rune(text)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return text
}
func severityRank(s string) int {
	switch strings.ToUpper(s) {
	case "CRITICAL":
		return 4
	case "HIGH":
		return 3
	case "MODERATE", "MEDIUM":
		return 2
	case "LOW":
		return 1
	}
	return 0
}
func describe(id string, p pkg, d *osvDetail) vulnerability {
	v := vulnerability{ID: id, Aliases: []string{}, Fixed: []string{}, Severity: "UNKNOWN", URL: "https://osv.dev/vulnerability/" + url.PathEscape(id)}
	if d == nil {
		return v
	}
	for _, alias := range d.Aliases {
		if len(v.Aliases) < 8 {
			v.Aliases = append(v.Aliases, clip(alias, 100))
		}
	}
	v.Summary = clip(d.Summary, 300)
	if v.Summary == "" {
		line, _, _ := strings.Cut(d.Details, "\n")
		v.Summary = clip(line, 300)
	}
	if rank := severityRank(d.DatabaseSpecific.Severity); rank > 0 {
		v.Severity = []string{"UNKNOWN", "LOW", "MODERATE", "HIGH", "CRITICAL"}[rank]
	}
	if len(d.Severity) > 0 {
		v.CVSS = clip(d.Severity[0].Score, 200)
	}
	fixed := map[string]bool{}
	for _, a := range d.Affected {
		name := a.Package.Name
		if a.Package.Ecosystem == ecoPyPI {
			name = normalizePyPI(name)
		}
		if name != p.Name || a.Package.Ecosystem != p.Ecosystem {
			continue
		}
		for _, r := range a.Ranges {
			for _, event := range r.Events {
				if event.Fixed != "" && len(fixed) < 5 {
					fixed[clip(event.Fixed, 100)] = true
				}
			}
		}
	}
	v.Fixed = sortedKeys(fixed)
	return v
}

func request(ctx context.Context, method, path string, input, output any, limit int64) error {
	var raw []byte
	var err error
	if input != nil {
		raw, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		req, e := http.NewRequestWithContext(ctx, method, baseURL+path, bytes.NewReader(raw))
		if e != nil {
			return errors.New("invalid OSV request")
		}
		req.Header.Set("User-Agent", "BotsTeam-deps-audit/1.0")
		req.Header.Set("Content-Type", "application/json")
		res, e := apiClient.Do(req)
		if e != nil {
			return errors.New("OSV API unreachable (api.osv.dev): connection failed or timed out")
		}
		body, readErr := io.ReadAll(io.LimitReader(res.Body, limit+1))
		res.Body.Close()
		if res.StatusCode == 429 || res.StatusCode >= 500 {
			if attempt == 0 {
				select {
				case <-ctx.Done():
					return errors.New("OSV API deadline exceeded")
				case <-time.After(150 * time.Millisecond):
					continue
				}
			}
		}
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("OSV API returned HTTP %d (api.osv.dev)", res.StatusCode)
		}
		if readErr != nil || int64(len(body)) > limit {
			return errors.New("OSV API response exceeds size limit")
		}
		if json.Unmarshal(body, output) != nil {
			return errors.New("OSV API returned invalid JSON")
		}
		return nil
	}
	return errors.New("OSV API request failed")
}

func lookup(ctx context.Context, deps []dependency) ([][]string, error) {
	ids := make([][]string, len(deps))
	for start := 0; start < len(deps); start += 500 {
		end := min(start+500, len(deps))
		queries := make([]osvQuery, end-start)
		indices := make([]int, end-start)
		for i := range queries {
			queries[i] = makeQuery(deps[start+i].pkg)
			indices[i] = start + i
		}
		for page := 0; len(queries) > 0; page++ {
			if page >= 32 {
				return nil, errors.New("OSV pagination limit reached; narrow the scan")
			}
			var response struct {
				Results []struct {
					Vulns []struct {
						ID string `json:"id"`
					} `json:"vulns"`
					Next string `json:"next_page_token"`
				} `json:"results"`
			}
			if err := request(ctx, "POST", "/v1/querybatch", map[string]any{"queries": queries}, &response, 16<<20); err != nil {
				return nil, err
			}
			if len(response.Results) != len(queries) {
				return nil, errors.New("OSV API returned incomplete batch results")
			}
			var nextQ []osvQuery
			var nextIndices []int
			for i, result := range response.Results {
				index := indices[i]
				for _, v := range result.Vulns {
					if !validVulnID.MatchString(v.ID) {
						return nil, errors.New("OSV API returned invalid vulnerability id")
					}
					if len(ids[index]) >= 2000 {
						return nil, errors.New("too many advisory matches; narrow the scan")
					}
					ids[index] = append(ids[index], v.ID)
				}
				if result.Next != "" {
					q := queries[i]
					q.PageToken = result.Next
					nextQ = append(nextQ, q)
					nextIndices = append(nextIndices, index)
				}
			}
			queries, indices = nextQ, nextIndices
		}
	}
	for i := range ids {
		unique := map[string]bool{}
		for _, id := range ids[i] {
			unique[id] = true
		}
		ids[i] = sortedKeys(unique)
	}
	return ids, nil
}
func details(ctx context.Context, ids []string, maxDetails int) map[string]*osvDetail {
	ids = ids[:min(len(ids), maxDetails)]
	out := map[string]*osvDetail{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	jobs := make(chan string)
	for range min(8, len(ids)) {
		wg.Go(func() {
			for id := range jobs {
				var d osvDetail
				if request(ctx, "GET", "/v1/vulns/"+url.PathEscape(id), nil, &d, 2<<20) == nil && d.ID == id {
					mu.Lock()
					out[id] = &d
					mu.Unlock()
				}
			}
		})
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		jobs <- id
	}
	close(jobs)
	wg.Wait()
	return out
}

type finding struct {
	Ecosystem string          `json:"ecosystem"`
	Name      string          `json:"name"`
	Version   string          `json:"version"`
	Files     []string        `json:"files"`
	Dev       *bool           `json:"dev"`
	Vulns     []vulnerability `json:"vulns"`
}
type scanResult struct {
	inventory
	VulnerablePackages int       `json:"vulnerable_packages"`
	Vulnerabilities    int       `json:"vulnerabilities"`
	Findings           []finding `json:"findings"`
	DetailsMissing     int       `json:"details_missing"`
	Source             string    `json:"source"`
}

func scan(ctx pluginkit.Context, raw json.RawMessage) (any, error) {
	var args struct {
		Path        string `json:"path"`
		IncludeDev  *bool  `json:"include_dev"`
		MinSeverity string `json:"min_severity"`
		MaxVulns    *int   `json:"max_vulns"`
	}
	if err := pluginkit.DecodeArgs(raw, &args); err != nil {
		return nil, err
	}
	count := 50
	if args.MaxVulns != nil {
		count = *args.MaxVulns
	}
	if count < 1 || count > 200 {
		return nil, errors.New("max_vulns must be 1–200")
	}
	if args.MinSeverity != "" && severityRank(args.MinSeverity) == 0 {
		return nil, errors.New("min_severity must be low, moderate, high or critical")
	}
	inv, err := collect(ctx, args.Path, args.IncludeDev == nil || *args.IncludeDev)
	if err != nil {
		return nil, err
	}
	budget, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	ids, err := lookup(budget, inv.dependencies)
	if err != nil {
		return nil, err
	}
	unique := map[string]bool{}
	matched := 0
	for _, list := range ids {
		if len(list) > 0 {
			matched++
		}
		for _, id := range list {
			unique[id] = true
		}
	}
	all := sortedKeys(unique)
	detail := details(budget, all, count)
	out := scanResult{inventory: inv, VulnerablePackages: matched, Vulnerabilities: len(all), Findings: []finding{}, DetailsMissing: len(all) - len(detail), Source: "api.osv.dev"}
	returned := 0
	for i, dep := range inv.dependencies {
		if len(ids[i]) == 0 {
			continue
		}
		f := finding{Ecosystem: dep.Ecosystem, Name: dep.Name, Version: dep.Version, Files: dep.Files, Dev: dep.Dev, Vulns: []vulnerability{}}
		for _, id := range ids[i] {
			d := detail[id]
			if d != nil && d.Withdrawn != "" {
				continue
			}
			v := describe(id, dep.pkg, d)
			rank := severityRank(v.Severity)
			if rank > 0 && rank < severityRank(args.MinSeverity) {
				continue
			}
			if returned >= 500 {
				out.Truncated = true
				continue
			}
			f.Vulns = append(f.Vulns, v)
			returned++
		}
		sort.Slice(f.Vulns, func(i, j int) bool {
			a, b := f.Vulns[i], f.Vulns[j]
			if severityRank(a.Severity) != severityRank(b.Severity) {
				return severityRank(a.Severity) > severityRank(b.Severity)
			}
			return a.ID < b.ID
		})
		if len(f.Vulns) > 0 {
			out.Findings = append(out.Findings, f)
		}
	}
	sort.Slice(out.Findings, func(i, j int) bool {
		a, b := out.Findings[i], out.Findings[j]
		ar, br := severityRank(a.Vulns[0].Severity), severityRank(b.Vulns[0].Severity)
		if ar != br {
			return ar > br
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Version < b.Version
	})
	if out.DetailsMissing > 0 {
		out.Truncated = true
		out.Notes = append(out.Notes, fmt.Sprintf("Details unavailable or capped for %d advisories; their severity remains UNKNOWN", out.DetailsMissing))
	}
	if returned >= 500 {
		out.Notes = append(out.Notes, "Output capped at 500 package/advisory pairs; narrow path for all findings")
	}
	out.Notes = append(out.Notes, "OSV advisory matches are not proof of exploitability. Counts are before severity filtering; UNKNOWN severity is retained. Fixed versions are advisory events, not an upgrade recommendation.")
	return out, nil
}
func query(_ pluginkit.Context, raw json.RawMessage) (any, error) {
	var args struct {
		Ecosystem string `json:"ecosystem"`
		Name      string `json:"name"`
		Version   string `json:"version"`
	}
	if err := pluginkit.DecodeArgs(raw, &args); err != nil {
		return nil, err
	}
	switch args.Ecosystem {
	case ecoNpm, ecoPyPI, ecoGo, ecoCrates, ecoMaven, ecoRubyGems, ecoPackagist, ecoPub, ecoNuGet:
	default:
		return nil, errors.New("unsupported ecosystem")
	}
	if args.Ecosystem == ecoPyPI {
		args.Name = normalizePyPI(args.Name)
	}
	if !cleanToken(args.Name, maxNameLen) || !cleanToken(args.Version, maxVersionLen) {
		return nil, errors.New("name and version must be non-empty package tokens (200/100 bytes maximum)")
	}
	p := pkg{Ecosystem: args.Ecosystem, Name: args.Name, Version: args.Version}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	ids, err := lookup(ctx, []dependency{{pkg: p}})
	if err != nil {
		return nil, err
	}
	detail := details(ctx, ids[0], 50)
	vulns := []vulnerability{}
	for _, id := range ids[0] {
		d := detail[id]
		if d != nil && d.Withdrawn != "" {
			continue
		}
		vulns = append(vulns, describe(id, p, d))
	}
	sort.Slice(vulns, func(i, j int) bool {
		a, b := vulns[i], vulns[j]
		if severityRank(a.Severity) != severityRank(b.Severity) {
			return severityRank(a.Severity) > severityRank(b.Severity)
		}
		return a.ID < b.ID
	})
	if len(vulns) > 500 {
		vulns = vulns[:500]
	}
	return map[string]any{"ecosystem": p.Ecosystem, "name": p.Name, "version": p.Version, "vulnerable": len(ids[0]) > 0, "vulns": vulns, "details_missing": len(ids[0]) - len(detail), "truncated": len(ids[0]) > len(detail), "source": "api.osv.dev", "note": "UNKNOWN means severity/details unavailable, not safe. Advisory matches are not proof of exploitability."}, nil
}
