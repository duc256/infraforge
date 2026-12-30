package compose

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/duc256/infraforge/internal/experiment"
	"github.com/duc256/infraforge/internal/planner"
)

func compile(t *testing.T, example string) ([]byte, file) {
	t.Helper()
	e, err := experiment.Load("../../examples/" + example + ".json")
	if err != nil {
		t.Fatal(err)
	}
	e.Name = "$(evil) ${HOME} ../../x"
	p, err := planner.Build(e)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Compile(p, "infraforge-test", Images{API: "sha256:a", Balancer: "sha256:b", Database: "pg@sha256:c"})
	if err != nil {
		t.Fatal(err)
	}
	var f file
	if err := json.Unmarshal(out, &f); err != nil {
		t.Fatal(err)
	}
	return out, f
}

func TestCompileIsDeterministicAndIgnoresName(t *testing.T) {
	a, _ := compile(t, "three-replicas")
	b, _ := compile(t, "three-replicas")
	if !bytes.Equal(a, b) {
		t.Error("output differs between identical compilations")
	}
	if bytes.Contains(a, []byte("evil")) {
		t.Error("experiment name leaked into the Compose file")
	}
}

func TestCompileIsolation(t *testing.T) {
	raw, f := compile(t, "three-replicas")
	if len(f.Services) != 5 {
		t.Fatalf("got %d services, want 5", len(f.Services))
	}
	for name, s := range f.Services {
		if (len(s.Ports) > 0) != (name == "balancer") {
			t.Errorf("%s: unexpected ports %v", name, s.Ports)
		}
		for _, p := range s.Ports {
			if p.HostIP != "127.0.0.1" {
				t.Errorf("%s published on %q", name, p.HostIP)
			}
		}
		for _, v := range s.Volumes {
			if v.Type != "volume" {
				t.Errorf("%s has a %s mount", name, v.Type)
			}
		}
		if s.MemLimit == "" || s.MemLimit != s.MemswapLimit || s.CPUs <= 0 {
			t.Errorf("%s has incomplete limits", name)
		}
		if s.Labels[RunLabel] != "infraforge-test" {
			t.Errorf("%s lacks the run label", name)
		}
	}
	if !f.Networks["data"].Internal {
		t.Error("the database network must be internal")
	}
	if strings.Contains(string(raw), "privileged\": true") {
		t.Error("privileged service")
	}
	api := f.Services["api-1"].Environment
	if api["PGUSER"] != ApplicationRole || !strings.HasPrefix(api["PGPASSWORD"], "${"+AppPasswordVariable) {
		t.Errorf("the API must use its restricted role, got %q", api["PGUSER"])
	}
	if sql := f.Configs[seedConfig].Content; !strings.Contains(sql, "GRANT SELECT ON products TO "+ApplicationRole) || strings.Contains(sql, "%!") {
		t.Errorf("seed SQL:\n%s", sql)
	}
	if got := f.Services["db"].Environment["POSTGRES_PASSWORD"]; !strings.HasPrefix(got, "${"+PasswordVariable) {
		t.Errorf("password must be an environment reference, got %q", got)
	}
}
