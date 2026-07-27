// Package collect gathers a read-only snapshot of cluster state.
//
// Two sources are supported:
//
//	KubectlSource - shells out to kubectl or oc using the caller's existing
//	                kubeconfig. No in-process credential handling, no client-go
//	                version skew, works identically on Linux/macOS/Windows.
//	DirSource     - reads JSON dumps from a directory. Used by the test suite,
//	                and lets an operator send a support bundle to someone else
//	                for diagnosis without cluster access.
package collect

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/vikozs/pvdoctor/internal/model"
)

// Source returns the raw JSON for `get <resource> -o json`.
type Source interface {
	Get(resource string) ([]byte, error)
	Describe() string
}

// ---------- kubectl / oc ----------

type KubectlSource struct {
	// Bin is the CLI to invoke. Empty means auto-detect (kubectl, then oc).
	Bin     string
	Context string
	Timeout time.Duration
}

func (k *KubectlSource) bin() (string, error) {
	if k.Bin != "" {
		return k.Bin, nil
	}
	for _, c := range []string{"kubectl", "oc"} {
		if p, err := exec.LookPath(c); err == nil {
			k.Bin = p
			return p, nil
		}
	}
	return "", fmt.Errorf("neither kubectl nor oc found on PATH; pass --kubectl or use --from <dir>")
}

func (k *KubectlSource) Describe() string {
	b := k.Bin
	if b == "" {
		b = "kubectl|oc"
	}
	return "live cluster via " + b
}

func (k *KubectlSource) Get(resource string) ([]byte, error) {
	bin, err := k.bin()
	if err != nil {
		return nil, err
	}
	args := []string{"get", resource, "-o", "json"}
	// Events and pods are namespaced; we want them cluster-wide.
	if resource == "pods" || resource == "events" || resource == "pvc" {
		args = append(args, "--all-namespaces")
	}
	if k.Context != "" {
		args = append(args, "--context", k.Context)
	}
	cmd := exec.Command(bin, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s get %s: %v: %s", filepath.Base(bin), resource, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// ---------- offline dump ----------

type DirSource struct{ Dir string }

func (d DirSource) Describe() string { return "offline dump " + d.Dir }

func (d DirSource) Get(resource string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(d.Dir, resource+".json"))
	if os.IsNotExist(err) {
		// Missing files are tolerated: rules degrade gracefully.
		return []byte(`{"items":[]}`), nil
	}
	return b, err
}

// ---------- assembly ----------

type list[T any] struct {
	Items []T `json:"items"`
}

func decode[T any](b []byte) ([]T, error) {
	var l list[T]
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	return l.Items, nil
}

func get[T any](s Source, resource string, warn func(string)) []T {
	b, err := s.Get(resource)
	if err != nil {
		warn(fmt.Sprintf("could not read %s: %v", resource, err))
		return nil
	}
	items, err := decode[T](b)
	if err != nil {
		warn(fmt.Sprintf("could not parse %s: %v", resource, err))
		return nil
	}
	return items
}

// Collect builds a State snapshot. Individual resource failures are reported
// through warn and degrade the analysis rather than aborting it: a user without
// cluster-wide pod list permission should still get PV diagnostics.
func Collect(s Source, warn func(string)) (model.State, error) {
	st := model.State{
		Now:             time.Now().UTC(),
		BackendFindings: map[string][]model.Finding{},
	}
	st.PVs = get[model.PersistentVolume](s, "pv", warn)
	if len(st.PVs) == 0 {
		// A cluster with zero PVs is legal, but so is a permissions failure.
		// The warn callback above will have said which.
		_ = st
	}
	st.PVCs = get[model.PersistentVolumeClaim](s, "pvc", warn)
	st.VolumeAttachments = get[model.VolumeAttachment](s, "volumeattachments", warn)
	st.Pods = get[model.Pod](s, "pods", warn)
	st.Nodes = get[model.Node](s, "nodes", warn)
	st.Namespaces = get[model.Namespace](s, "namespaces", warn)
	st.Events = get[model.Event](s, "events", warn)
	return st, nil
}
