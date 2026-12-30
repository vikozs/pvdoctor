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
	"context"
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
	// Timeout limits each call. Zero means DefaultTimeout.
	Timeout time.Duration
}

const DefaultTimeout = 2 * time.Minute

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
	limit := k.Timeout
	if limit <= 0 {
		limit = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = time.Second // do not wait for an auth plugin that outlives the CLI
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s get %s: no answer within %s", filepath.Base(bin), resource, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("%s get %s: %v: %s", filepath.Base(bin), resource, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// ---------- offline dump ----------

type DirSource struct{ Dir string }

func (d DirSource) Describe() string { return "offline dump " + d.Dir }

func (d DirSource) Get(resource string) ([]byte, error) {
	return os.ReadFile(filepath.Join(d.Dir, resource+".json"))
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

func get[T any](s Source, resource string) ([]T, error) {
	b, err := s.Get(resource)
	if err != nil {
		return nil, fmt.Errorf("could not read %s: %w", resource, err)
	}
	items, err := decode[T](b)
	if err != nil {
		return nil, fmt.Errorf("could not parse %s: %w", resource, err)
	}
	return items, nil
}

// impact says what a user loses when a resource is unavailable.
var impact = map[string]string{
	"pvc":               "stale-claimref and pvc-protection-live-pod were not checked",
	"volumeattachments": "dangling-volumeattachment was not checked",
	"pods":              "pvc-protection-live-pod was not checked",
	"nodes":             "dangling-volumeattachment was not checked",
	"events":            "failed deletes and Multi-Attach errors may be missed",
}

// Collect builds a State snapshot. Without the PersistentVolumes there is
// nothing to diagnose, so failing to read them is an error. Any other failure
// degrades the analysis instead: it is recorded in State.Missing and reported
// through warn, because a user without cluster-wide pod list permission should
// still get PV diagnostics.
func Collect(s Source, warn func(string)) (model.State, error) {
	st := model.State{
		Now:             time.Now().UTC(),
		BackendFindings: map[string][]model.Finding{},
		Missing:         map[string]string{},
	}
	var err error
	if st.PVs, err = get[model.PersistentVolume](s, "pv"); err != nil {
		return st, err
	}
	st.PVCs = optional[model.PersistentVolumeClaim](s, "pvc", &st, warn)
	st.VolumeAttachments = optional[model.VolumeAttachment](s, "volumeattachments", &st, warn)
	st.Pods = optional[model.Pod](s, "pods", &st, warn)
	st.Nodes = optional[model.Node](s, "nodes", &st, warn)
	st.Events = optional[model.Event](s, "events", &st, warn)
	return st, nil
}

func optional[T any](s Source, resource string, st *model.State, warn func(string)) []T {
	items, err := get[T](s, resource)
	if err != nil {
		st.Missing[resource] = fmt.Sprintf("%v; %s", err, impact[resource])
		warn(st.Missing[resource])
	}
	return items
}
