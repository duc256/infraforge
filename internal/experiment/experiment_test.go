package experiment

import (
	"os"
	"strings"
	"testing"
)

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExamplesAreValid(t *testing.T) {
	for _, f := range []string{"baseline", "smoke", "three-replicas", "max-users"} {
		if _, err := Load("../../examples/" + f + ".json"); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestInvalidFixtures(t *testing.T) {
	for file, want := range map[string]string{
		"invalid-version":     "$.schema_version",
		"invalid-cache":       "$.architecture.cache.enabled",
		"invalid-pool-budget": "connection pool budget exceeded: 6 replicas x db_pool_size 50 = 300",
	} {
		_, err := Parse([]byte(read(t, "contracts/fixtures/"+file+".json")))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", file, err, want)
		}
	}
}

func TestParseRejectsUnsafeOrAmbiguousInput(t *testing.T) {
	base := read(t, "examples/smoke.json")
	for name, r := range map[string][2]string{
		"unknown top-level field": {`"name":`, `"image": "evil", "name":`},
		"custom image":            {`"type": "catalog-api-v1"`, `"type": "catalog-api-v1", "image": "evil"`},
		"custom command":          {`"type": "postgresql"`, `"type": "postgresql", "command": "sh"`},
		"wrong-case field":        {`"replicas"`, `"Replicas"`},
		"duplicate field":         {`"replicas": 1`, `"replicas": 1, "replicas": 1`},
		"other service type":      {`"catalog-api-v1"`, `"nginx"`},
		"fractional replicas":     {`"replicas": 1`, `"replicas": 1.5`},
		"string number":           {`"replicas": 1`, `"replicas": "1"`},
		"too many replicas":       {`"replicas": 1`, `"replicas": 7`},
		"zero duration":           {`"duration_seconds": 5`, `"duration_seconds": 0`},
		"seed overflow":           {`"seed": 42`, `"seed": 4294967296`},
		"negative criteria":       {`"max_p95_latency_ms": 250`, `"max_p95_latency_ms": -1`},
		"empty name":              {`"catalog-smoke"`, `""`},
		"missing field":           {`"access_pattern": "uniform",`, ``},
	} {
		in := strings.Replace(base, r[0], r[1], 1)
		if in == base {
			t.Fatalf("%s: replacement did not apply", name)
		}
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestPoolBudgetBoundary(t *testing.T) {
	e := Experiment{}
	e.Architecture.Application = Application{Replicas: 5, DBPoolSize: 19}
	e.Architecture.Database.MaxConnections = 100
	if err := e.Validate(); err != nil {
		t.Errorf("95 of 95 usable connections rejected: %v", err)
	}
	e.Architecture.Database.MaxConnections = 99
	if e.Validate() == nil {
		t.Error("95 of 94 usable connections accepted")
	}
}

// The file was exported by ArchLab and copied here unchanged.
func TestArchLabExportIsAccepted(t *testing.T) {
	e, err := Load("testdata/archlab-export.experiment.json")
	if err != nil {
		t.Fatal(err)
	}
	if e.Architecture.Application.Replicas != 3 {
		t.Errorf("replicas %d", e.Architecture.Application.Replicas)
	}
}
