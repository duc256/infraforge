package planner

import (
	"reflect"
	"strings"
	"testing"

	"github.com/duc256/infraforge/internal/experiment"
)

func load(t *testing.T, name string) *experiment.Experiment {
	t.Helper()
	e, err := experiment.Load("../../examples/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestTotals(t *testing.T) {
	for name, want := range map[string]Totals{
		"baseline":       {Services: 3, CPUMillicores: 3250, MemoryMiB: 2688, DBPoolSlots: 10},
		"three-replicas": {Services: 5, CPUMillicores: 5250, MemoryMiB: 3712, DBPoolSlots: 30},
	} {
		p, err := Build(load(t, name))
		if err != nil {
			t.Fatal(err)
		}
		if p.Totals != want {
			t.Errorf("%s: got %+v, want %+v", name, p.Totals, want)
		}
		again, _ := Build(load(t, name))
		if !reflect.DeepEqual(p, again) {
			t.Errorf("%s: plan is not deterministic", name)
		}
	}
}

func TestOnlyBalancerIsPublished(t *testing.T) {
	p, err := Build(load(t, "three-replicas"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range p.Services {
		if s.PublishedLocally != (s.Role == RoleBalancer) {
			t.Errorf("%s: published=%v", s.Name, s.PublishedLocally)
		}
	}
	if got := p.Services[4].Upstreams; !reflect.DeepEqual(got, []string{"api-1", "api-2", "api-3"}) {
		t.Errorf("upstreams %v", got)
	}
}

func TestHostPolicy(t *testing.T) {
	for want, change := range map[string]func(*experiment.Experiment){
		"virtual_users 501": func(e *experiment.Experiment) { e.Workload.VirtualUsers = 501 },
		"total CPU 6250m":   func(e *experiment.Experiment) { e.Architecture.Application.CPUMillicores = 4000 },
		"total memory 8704": func(e *experiment.Experiment) {
			e.Architecture.Application.Replicas = 2
			e.Architecture.Application.MemoryMiB = 3264
		},
	} {
		e := load(t, "baseline")
		change(e)
		if _, err := Build(e); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	e := load(t, "baseline")
	e.Workload.VirtualUsers = 500
	e.Architecture.Application.CPUMillicores = 3750 // exactly 6000m in total
	if _, err := Build(e); err != nil {
		t.Errorf("limits must be inclusive: %v", err)
	}
}
