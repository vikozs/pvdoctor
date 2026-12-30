package rules

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/vikozs/pvdoctor/internal/model"
)

func obj[T any](t *testing.T, js string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(js), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func volume(t *testing.T, extra string) model.PersistentVolume {
	pv := obj[model.PersistentVolume](t, `{"metadata":{"name":"pvc-1","uid":"u1"},
		"spec":{"accessModes":["ReadWriteOnce"],"persistentVolumeReclaimPolicy":"Delete","csi":{"driver":"csi.vsphere.vmware.com","volumeHandle":"h"}},
		"status":{"phase":"Released"}}`)
	if err := json.Unmarshal([]byte(extra), &pv); err != nil {
		t.Fatal(err)
	}
	return pv
}

func event(t *testing.T, kind, ns, name, reason, msg string) model.Event {
	e := model.Event{Reason: reason, Message: msg}
	e.Metadata.Namespace = ns
	e.InvolvedObject = model.ObjectRef{Kind: kind, Name: name}
	return e
}

func fired(pv model.PersistentVolume, st model.State) map[string]model.Diagnosis {
	st.PVs, st.Now = []model.PersistentVolume{pv}, time.Now()
	out := map[string]model.Diagnosis{}
	for _, d := range Run(st, nil) {
		out[d.Rule] = d
	}
	return out
}

func TestVSphereSnapshotNeedsASnapshot(t *testing.T) {
	pv := volume(t, `{}`)
	st := model.State{Events: []model.Event{event(t, "PersistentVolume", "default", "pvc-1", "VolumeFailedDelete", "DeleteVolume failed: authentication error, still has 1 lock")}}
	got := fired(pv, st)
	if _, ok := got["vsphere-orphaned-snapshot"]; ok {
		t.Error("a credentials error was reported as leftover snapshots")
	}
	if _, ok := got["csi-deletevolume-failing"]; !ok {
		t.Error("the generic rule should explain it")
	}
	// The reason alone is evidence enough for the generic rule.
	st.Events[0].Message = "disk busy"
	if _, ok := fired(pv, st)["csi-deletevolume-failing"]; !ok {
		t.Error("VolumeFailedDelete in the reason was ignored")
	}
}

func TestFailedPhaseWithoutEvents(t *testing.T) {
	got := fired(volume(t, `{"status":{"phase":"Failed"}}`), model.State{})
	if d, ok := got["reclaim-failed"]; !ok || d.Severity != model.SevCritical {
		t.Errorf("%+v", got)
	}
	got = fired(volume(t, `{"status":{"phase":"Failed","message":"rpc error: the volume has 2 snapshots"}}`), model.State{})
	if _, ok := got["vsphere-orphaned-snapshot"]; !ok || len(got) != 1 {
		t.Errorf("status message ignored: %+v", got)
	}
}

func TestEventsOfOtherObjectsAreIgnored(t *testing.T) {
	pv := volume(t, `{}`)
	forged := event(t, "PersistentVolume", "tenant-a", "pvc-1", "VolumeFailedDelete", "snapshot")
	old := event(t, "PersistentVolume", "default", "pvc-1", "VolumeFailedDelete", "snapshot")
	old.InvolvedObject.UID = "another"
	if got := fired(pv, model.State{Events: []model.Event{forged, old}}); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

func TestMultiAttachOnPod(t *testing.T) {
	pv := volume(t, `{"status":{"phase":"Bound"}}`)
	st := model.State{Events: []model.Event{event(t, "Pod", "a", "web-1", "FailedAttachVolume", `Multi-Attach error for volume "pvc-10" Volume is already used`)}}
	if got := fired(pv, st); len(got) != 0 {
		t.Errorf("event about pvc-10 matched pvc-1: %+v", got)
	}
	st.Events[0].Message = `Multi-Attach error for volume "pvc-1" Volume is already used`
	if _, ok := fired(pv, st)["multi-attach-rwo"]; !ok {
		t.Error("pod event not found")
	}
}

func TestStaleClaimRef(t *testing.T) {
	const ref = `"claimRef":{"namespace":"a","name":"c","uid":"old"}`
	st := model.State{PVCs: []model.PersistentVolumeClaim{obj[model.PersistentVolumeClaim](t, `{"metadata":{"namespace":"a","name":"c","uid":"new"}}`)}}
	d, ok := fired(volume(t, `{"spec":{`+ref+`,"persistentVolumeReclaimPolicy":"Delete"}}`), st)["stale-claimref"]
	if !ok {
		t.Fatal("a recreated PVC hides the stale claimRef")
	}
	if strings.Contains(d.Cause, "has not deleted the data") || !strings.Contains(d.Remediation[0].Cmd, `"Retain"`) {
		t.Errorf("reclaimPolicy=Delete must not promise intact data: %+v", d)
	}
	d = fired(volume(t, `{"spec":{`+ref+`,"persistentVolumeReclaimPolicy":"Retain"}}`), st)["stale-claimref"]
	if !strings.Contains(d.Cause, "has not deleted the data") {
		t.Errorf("%+v", d)
	}
	st.PVCs[0].Metadata.UID = "old"
	if _, ok := fired(volume(t, `{"spec":{`+ref+`}}`), st)["stale-claimref"]; ok {
		t.Error("matching UID flagged")
	}
}

func TestCommandsQuoteClusterValues(t *testing.T) {
	nasty := `x'; touch pwned; echo '$(id)`
	s := step(model.Safe, "", "printf %%s %s", nasty)
	out, err := exec.Command("sh", "-c", s.Cmd).Output()
	if err != nil || string(out) != nasty {
		t.Errorf("%q ran as %q (%v)", s.Cmd, out, err)
	}
	if s := step(model.Safe, "", "x %s", "pvc-1a2b"); s.Cmd != "x pvc-1a2b" {
		t.Errorf("plain names should stay plain: %q", s.Cmd)
	}
	for _, bad := range []string{"", "--all", "a\nrm x", "a\x1b[2J", "a\u009b"} {
		if s := step(model.Safe, "", "x %s", bad); s.Cmd != "" || s.Note == "" {
			t.Errorf("%q: %+v", bad, s)
		}
	}
	b, err := json.Marshal(model.Step{Cmd: "a\x07\u2028b"})
	if err != nil || !json.Valid(b) {
		t.Errorf("%s %v", b, err)
	}
}

func TestDangerLabels(t *testing.T) {
	pv := volume(t, `{"status":{"phase":"Failed","message":"snapshot"}}`)
	for _, s := range fired(pv, model.State{})["vsphere-orphaned-snapshot"].Remediation {
		if strings.Contains(s.Cmd, "snapshot.rm") && s.Danger != model.Destructive {
			t.Error("deleting a snapshot is destructive")
		}
	}
}
