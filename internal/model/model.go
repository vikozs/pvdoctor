// Package model contains the minimal Kubernetes types pvdoctor needs and the
// diagnosis types the rule engine produces.
//
// We deliberately do NOT depend on k8s.io/client-go. pvdoctor only ever reads a
// handful of fields, and vendoring client-go would drag in ~40 MB of
// dependencies plus a version-skew problem against every cluster it runs on.
// See docs/DESIGN.md for the full rationale.
package model

import (
	"encoding/json"
	"strings"
	"time"
)

// ---------- Kubernetes subset ----------

type ObjectMeta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace,omitempty"`
	UID               string            `json:"uid,omitempty"`
	Labels            map[string]string `json:"labels,omitempty"`
	Annotations       map[string]string `json:"annotations,omitempty"`
	Finalizers        []string          `json:"finalizers,omitempty"`
	DeletionTimestamp *time.Time        `json:"deletionTimestamp,omitempty"`
	CreationTimestamp *time.Time        `json:"creationTimestamp,omitempty"`
}

// Deleting reports whether the object has been marked for deletion.
func (m ObjectMeta) Deleting() bool { return m.DeletionTimestamp != nil }

// DeletingFor reports how long the object has been stuck in deletion.
func (m ObjectMeta) DeletingFor(now time.Time) time.Duration {
	if m.DeletionTimestamp == nil {
		return 0
	}
	return now.Sub(*m.DeletionTimestamp)
}

// HasFinalizer reports whether any finalizer contains the given substring.
func (m ObjectMeta) HasFinalizer(substr string) bool {
	for _, f := range m.Finalizers {
		if strings.Contains(f, substr) {
			return true
		}
	}
	return false
}

type ObjectRef struct {
	Kind      string `json:"kind,omitempty"`
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	UID       string `json:"uid,omitempty"`
}

type CSIPersistentVolumeSource struct {
	Driver       string            `json:"driver"`
	VolumeHandle string            `json:"volumeHandle"`
	FSType       string            `json:"fsType,omitempty"`
	VolumeAttrs  map[string]string `json:"volumeAttributes,omitempty"`
}

type PVSpec struct {
	Capacity                      map[string]string          `json:"capacity,omitempty"`
	CSI                           *CSIPersistentVolumeSource `json:"csi,omitempty"`
	NFS                           map[string]any             `json:"nfs,omitempty"`
	ClaimRef                      *ObjectRef                 `json:"claimRef,omitempty"`
	PersistentVolumeReclaimPolicy string                     `json:"persistentVolumeReclaimPolicy,omitempty"`
	StorageClassName              string                     `json:"storageClassName,omitempty"`
	AccessModes                   []string                   `json:"accessModes,omitempty"`
}

type PVStatus struct {
	Phase   string `json:"phase,omitempty"`
	Message string `json:"message,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

type PersistentVolume struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     PVSpec     `json:"spec"`
	Status   PVStatus   `json:"status"`
}

// Driver returns the CSI driver name, or "" for non-CSI volumes.
func (p PersistentVolume) Driver() string {
	if p.Spec.CSI == nil {
		return ""
	}
	return p.Spec.CSI.Driver
}

// VolumeHandle returns the backend volume identifier (e.g. the vSphere FCD ID).
func (p PersistentVolume) VolumeHandle() string {
	if p.Spec.CSI == nil {
		return ""
	}
	return p.Spec.CSI.VolumeHandle
}

func (p PersistentVolume) Size() string {
	if s, ok := p.Spec.Capacity["storage"]; ok {
		return s
	}
	return "-"
}

type PVCSpec struct {
	VolumeName       string         `json:"volumeName,omitempty"`
	StorageClassName *string        `json:"storageClassName,omitempty"`
	AccessModes      []string       `json:"accessModes,omitempty"`
	Resources        map[string]any `json:"resources,omitempty"`
}

type PVCStatus struct {
	Phase string `json:"phase,omitempty"`
}

type PersistentVolumeClaim struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     PVCSpec    `json:"spec"`
	Status   PVCStatus  `json:"status"`
}

type VolumeAttachment struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     struct {
		Attacher string `json:"attacher"`
		NodeName string `json:"nodeName"`
		Source   struct {
			PersistentVolumeName string `json:"persistentVolumeName,omitempty"`
		} `json:"source"`
	} `json:"spec"`
	Status struct {
		Attached    bool                      `json:"attached"`
		AttachError *struct{ Message string } `json:"attachError,omitempty"`
		DetachError *struct{ Message string } `json:"detachError,omitempty"`
	} `json:"status"`
}

type Pod struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     struct {
		NodeName string `json:"nodeName,omitempty"`
		Volumes  []struct {
			Name                  string `json:"name"`
			PersistentVolumeClaim *struct {
				ClaimName string `json:"claimName"`
			} `json:"persistentVolumeClaim,omitempty"`
		} `json:"volumes,omitempty"`
	} `json:"spec"`
	Status struct {
		Phase string `json:"phase,omitempty"`
	} `json:"status"`
}

// UsesPVC reports whether the pod mounts the named PVC.
func (p Pod) UsesPVC(name string) bool {
	for _, v := range p.Spec.Volumes {
		if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == name {
			return true
		}
	}
	return false
}

type Node struct {
	Metadata ObjectMeta `json:"metadata"`
}

type Event struct {
	Metadata       ObjectMeta `json:"metadata"`
	Reason         string     `json:"reason,omitempty"`
	Message        string     `json:"message,omitempty"`
	Type           string     `json:"type,omitempty"`
	Count          int        `json:"count,omitempty"`
	LastTimestamp  *time.Time `json:"lastTimestamp,omitempty"`
	InvolvedObject ObjectRef  `json:"involvedObject"`
}

// State is the full read-only snapshot the rule engine evaluates.
type State struct {
	Now               time.Time
	PVs               []PersistentVolume
	PVCs              []PersistentVolumeClaim
	VolumeAttachments []VolumeAttachment
	Pods              []Pod
	Nodes             []Node
	Events            []Event
	// BackendFindings is populated by optional backend probes (vSphere CNS, etc.)
	// keyed by PV name.
	BackendFindings map[string][]Finding
	// Missing maps a resource ("pvc", "nodes", ...) that could not be read to
	// the reason. A rule that concludes something from the absence of an object
	// must stay silent when that resource is in here.
	Missing map[string]string
}

// Unread reports whether the resource could not be read, so that its empty
// list means "unknown" and not "none".
func (s State) Unread(resource string) bool {
	_, ok := s.Missing[resource]
	return ok
}

func (s State) PV(name string) (PersistentVolume, bool) {
	for _, pv := range s.PVs {
		if pv.Metadata.Name == name {
			return pv, true
		}
	}
	return PersistentVolume{}, false
}

// Finding is a raw observation from a storage backend probe.
type Finding struct {
	Probe   string
	Kind    string // e.g. "snapshot", "orphaned-fcd"
	ID      string
	Message string
}

func (s State) NodeExists(name string) bool {
	for _, n := range s.Nodes {
		if n.Metadata.Name == name {
			return true
		}
	}
	return false
}

func (s State) PVC(ns, name string) (PersistentVolumeClaim, bool) {
	for _, c := range s.PVCs {
		if c.Metadata.Namespace == ns && c.Metadata.Name == name {
			return c, true
		}
	}
	return PersistentVolumeClaim{}, false
}

// PodsUsingPVC returns pods in ns that mount the named claim.
func (s State) PodsUsingPVC(ns, name string) []Pod {
	var out []Pod
	for _, p := range s.Pods {
		if p.Metadata.Namespace == ns && p.UsesPVC(name) {
			out = append(out, p)
		}
	}
	return out
}

// EventsForPV returns events about this very volume. A PV is cluster-scoped, so
// its events carry no object namespace and live in "default" (or kube-system);
// anything else claiming to be about it was written by someone with rights in
// just one namespace. A differing UID means an earlier volume of the same name.
func (s State) EventsForPV(pv PersistentVolume) []Event {
	var out []Event
	for _, e := range s.Events {
		o := e.InvolvedObject
		if o.Kind != "PersistentVolume" || o.Name != pv.Metadata.Name || o.Namespace != "" {
			continue
		}
		if ns := e.Metadata.Namespace; ns != "" && ns != "default" && ns != "kube-system" {
			continue
		}
		if o.UID != "" && pv.Metadata.UID != "" && o.UID != pv.Metadata.UID {
			continue
		}
		out = append(out, e)
	}
	return out
}

// AttachmentsFor returns VolumeAttachments referencing the given PV.
func (s State) AttachmentsFor(pv string) []VolumeAttachment {
	var out []VolumeAttachment
	for _, va := range s.VolumeAttachments {
		if va.Spec.Source.PersistentVolumeName == pv {
			out = append(out, va)
		}
	}
	return out
}

// ---------- Diagnosis ----------

type Severity int

const (
	SevInfo Severity = iota
	SevWarning
	SevCritical
)

func (s Severity) String() string {
	switch s {
	case SevCritical:
		return "CRITICAL"
	case SevWarning:
		return "WARNING"
	default:
		return "INFO"
	}
}

// Danger classifies a remediation step by what it can destroy.
type Danger int

const (
	// Safe steps only read state.
	Safe Danger = iota
	// Caution steps mutate Kubernetes objects but cannot lose data.
	Caution
	// Destructive steps can destroy data or orphan backend storage.
	Destructive
)

func (d Danger) String() string {
	switch d {
	case Destructive:
		return "DESTRUCTIVE"
	case Caution:
		return "CAUTION"
	default:
		return "SAFE"
	}
}

// Step is a single remediation action.
type Step struct {
	Cmd    string `json:"cmd,omitempty"`
	Note   string `json:"note,omitempty"`
	Danger Danger `json:"danger"`
}

func (s Step) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Cmd    string `json:"cmd"`
		Note   string `json:"note"`
		Danger string `json:"danger"`
	}{s.Cmd, s.Note, s.Danger.String()})
}

// Diagnosis is what a rule emits when it matches.
type Diagnosis struct {
	Rule        string   `json:"rule"`
	Object      string   `json:"object"`
	Title       string   `json:"title"`
	Severity    Severity `json:"-"`
	SeverityStr string   `json:"severity"`
	Cause       string   `json:"cause"`
	Evidence    []string `json:"evidence,omitempty"`
	Remediation []Step   `json:"remediation,omitempty"`
	// AntiFix is the dangerous "solution" people find on the internet, and why
	// it is wrong. This field is the whole point of the tool.
	AntiFix string `json:"anti_fix,omitempty"`
	DocsRef string `json:"docs,omitempty"`
}
