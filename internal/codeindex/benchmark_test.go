package codeindex

import (
	"encoding/json"
	"os"
	"testing"
)

// Measure cold project queries, including discovery and authorized reads, on this checkout.
func BenchmarkProjectQueries(b *testing.B) {
	root, err := os.OpenRoot("../..")
	if err != nil {
		b.Fatal(err)
	}
	defer root.Close()
	ws := Workspace{FS: RootFS(root), Identity: "benchmark", PermissionScope: "read"}
	const file = "internal/codeindex/impact.go"
	names := []string{"TestImpact"}
	b.Run("Callers", func(b *testing.B) {
		var result SymbolResponse
		for b.Loop() {
			var idx Index
			result, err = idx.ReadSymbols(b.Context(), ws, SymbolRequest{File: file, Symbols: names, IncludeCallers: true})
			if err != nil || len(result.Symbols) != 1 || len(result.Symbols[0].Callers) == 0 {
				b.Fatalf("callers: %v", err)
			}
		}
		b.ReportMetric(float64(len(result.Symbols[0].Callers)), "callers/op")
	})
	b.Run("WarmImpact", func(b *testing.B) {
		var idx Index
		req := ImpactRequest{Files: []string{file}, Symbols: names, Scope: "direct"}
		if _, err := idx.TestImpact(b.Context(), ws, req); err != nil {
			b.Fatal(err)
		}
		for b.Loop() {
			result, err := idx.TestImpact(b.Context(), ws, req)
			if err != nil || len(result.SuggestedChecks) == 0 {
				b.Fatalf("warm impact: %v", err)
			}
		}
	})
	b.Run("Impact", func(b *testing.B) {
		var result ImpactResponse
		for b.Loop() {
			var idx Index
			result, err = idx.TestImpact(b.Context(), ws, ImpactRequest{Files: []string{file}, Symbols: names, Scope: "direct"})
			if err != nil || len(result.SuggestedChecks) == 0 {
				b.Fatalf("impact: %v", err)
			}
		}
		wire, err := json.Marshal(result)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(len(wire)), "response-B/op")
		b.ReportMetric(float64(len(result.AffectedModules)), "modules/op")
		b.Logf("modules=%v incomplete=%v tests listed=%d", result.AffectedModules, result.Incomplete, len(result.DirectTests))
	})
}
