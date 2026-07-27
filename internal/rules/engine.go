package rules

import (
	"sort"

	"github.com/vikozs/pvdoctor/internal/model"
)

// Rule inspects a single PersistentVolume in the context of full cluster state
// and returns zero or one Diagnosis.
//
// Rules must be pure: no I/O, no mutation. That makes them trivially testable
// against JSON fixtures, which is how every rule in this repo is verified.
type Rule interface {
	ID() string
	Summary() string
	Check(pv model.PersistentVolume, st model.State) *model.Diagnosis
}

var registry []Rule

func register(r Rule) { registry = append(registry, r) }

// All returns every registered rule, sorted by ID for stable output.
func All() []Rule {
	out := append([]Rule(nil), registry...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out
}

// Run evaluates every rule against every PV.
func Run(st model.State, only map[string]bool) []model.Diagnosis {
	var out []model.Diagnosis
	for _, pv := range st.PVs {
		for _, r := range All() {
			if len(only) > 0 && !only[r.ID()] {
				continue
			}
			if d := r.Check(pv, st); d != nil {
				d.Rule = r.ID()
				d.Object = "pv/" + pv.Metadata.Name
				d.SeverityStr = d.Severity.String()
				out = append(out, *d)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return out[i].Severity > out[j].Severity
		}
		return out[i].Object < out[j].Object
	})
	return out
}
