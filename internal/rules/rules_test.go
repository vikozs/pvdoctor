package rules_test

import (
	"strings"
	"testing"

	"github.com/vikozs/pvdoctor/internal/collect"
	"github.com/vikozs/pvdoctor/internal/model"
	"github.com/vikozs/pvdoctor/internal/rules"
)

func load(t *testing.T) model.State {
	t.Helper()
	st, err := collect.Collect(collect.DirSource{Dir: "../../testdata/basic"}, func(s string) { t.Log("warn: " + s) })
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	if len(st.PVs) == 0 {
		t.Fatal("fixture has no PVs; run hack/gen-fixtures.sh")
	}
	return st
}

func find(ds []model.Diagnosis, rule, pv string) *model.Diagnosis {
	for i := range ds {
		if ds[i].Rule == rule && ds[i].Object == "pv/"+pv {
			return &ds[i]
		}
	}
	return nil
}

func TestExpectedDiagnoses(t *testing.T) {
	ds := rules.Run(load(t), nil)

	cases := []struct{ rule, pv string }{
		{"vsphere-orphaned-snapshot", "pvc-1a2b3c4d-vsphere"},
		{"pvc-protection-live-pod", "pvc-1a2b3c4d-vsphere"},
		{"backup-finalizer", "pvc-3c4d5e6f-kasten"},
		{"dangling-volumeattachment", "pvc-4d5e6f70-node-gone"},
		{"stale-claimref", "pvc-2b3c4d5e-detached"},
		{"terminating-no-progress", "pvc-5e6f7081-mystery"},
	}
	for _, c := range cases {
		if find(ds, c.rule, c.pv) == nil {
			t.Errorf("expected rule %s to fire on %s", c.rule, c.pv)
		}
	}
}

func TestHealthyVolumeIsQuiet(t *testing.T) {
	for _, d := range rules.Run(load(t), nil) {
		if d.Object == "pv/pvc-6f708192-healthy" {
			t.Errorf("healthy PV produced a finding: %s", d.Rule)
		}
	}
}

// The generic CSI rule must yield to the specific vSphere snapshot rule so the
// user gets one actionable answer, not two overlapping ones.
func TestNoDuplicateCSIDiagnosis(t *testing.T) {
	ds := rules.Run(load(t), nil)
	if find(ds, "csi-deletevolume-failing", "pvc-1a2b3c4d-vsphere") != nil {
		t.Error("generic CSI rule should defer to vsphere-orphaned-snapshot")
	}
}

// terminating-no-progress is a fallback: it must stay silent when a specific
// rule already explains the volume.
func TestFallbackRuleDefers(t *testing.T) {
	ds := rules.Run(load(t), nil)
	if find(ds, "terminating-no-progress", "pvc-1a2b3c4d-vsphere") != nil {
		t.Error("fallback rule fired on a volume with a specific diagnosis")
	}
}

// Every rule that can lead a user toward finalizer removal must carry an
// explicit warning against it. This is the tool's core promise.
func TestDangerousRulesCarryAntiFix(t *testing.T) {
	needAntiFix := map[string]bool{
		"vsphere-orphaned-snapshot": true,
		"csi-deletevolume-failing":  true,
		"backup-finalizer":          true,
		"terminating-no-progress":   true,
	}
	for _, d := range rules.Run(load(t), nil) {
		if needAntiFix[d.Rule] && strings.TrimSpace(d.AntiFix) == "" {
			t.Errorf("rule %s has no AntiFix text", d.Rule)
		}
	}
}

// No rule may emit a command that removes finalizers.
func TestNoRuleSuggestsFinalizerRemoval(t *testing.T) {
	for _, d := range rules.Run(load(t), nil) {
		for _, s := range d.Remediation {
			low := strings.ToLower(s.Cmd)
			if strings.Contains(low, "finalizers") && (strings.Contains(low, "null") || strings.Contains(low, "remove")) {
				t.Errorf("rule %s suggests finalizer removal: %s", d.Rule, s.Cmd)
			}
		}
	}
}

func TestEveryRuleHasIDAndSummary(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range rules.All() {
		if r.ID() == "" || r.Summary() == "" {
			t.Errorf("rule %T missing ID or Summary", r)
		}
		if seen[r.ID()] {
			t.Errorf("duplicate rule ID %s", r.ID())
		}
		seen[r.ID()] = true
	}
}
