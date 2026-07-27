package rules

import (
	"fmt"
	"strings"
	"time"

	"github.com/vikozs/pvdoctor/internal/model"
)

func init() {
	register(orphanedCNSSnapshot{})
	register(csiDeleteVolumeFailing{})
	register(danglingVolumeAttachment{})
	register(pvcProtectionLivePod{})
	register(backupFinalizer{})
	register(staleClaimRef{})
	register(retainNotABug{})
	register(multiAttach{})
	register(terminatingTooLong{})
}

// The canonical warning, repeated wherever it applies. Removing a finalizer
// makes the Kubernetes object disappear; it does not delete the backing disk,
// and afterwards nothing in the cluster remembers that the disk exists.
const finalizerAntiFix = `Do NOT run "kubectl patch pv <name> -p '{\"metadata\":{\"finalizers\":null}}'".
That deletes the Kubernetes object while the backing disk still exists on the
storage system. The PV is then unrecoverable by CSI, the capacity stays
allocated, and nothing in the cluster records the orphan. Resolve the backend
condition first; the finalizer clears itself.`

func evidenceFromEvents(st model.State, name string, match ...string) []string {
	var ev []string
	for _, e := range st.EventsFor("PersistentVolume", name) {
		msg := strings.ToLower(e.Message)
		ok := len(match) == 0
		for _, m := range match {
			if strings.Contains(msg, strings.ToLower(m)) {
				ok = true
				break
			}
		}
		if ok {
			line := fmt.Sprintf("event %s: %s", e.Reason, strings.TrimSpace(e.Message))
			if e.Count > 1 {
				line += fmt.Sprintf(" (x%d)", e.Count)
			}
			ev = append(ev, line)
		}
	}
	return ev
}

func stuck(pv model.PersistentVolume) bool {
	return pv.Metadata.Deleting() || pv.Status.Phase == "Released" || pv.Status.Phase == "Failed"
}

// ---------- 1. orphaned vSphere CNS snapshot ----------

type orphanedCNSSnapshot struct{}

func (orphanedCNSSnapshot) ID() string { return "vsphere-orphaned-snapshot" }
func (orphanedCNSSnapshot) Summary() string {
	return "vSphere CNS snapshots on the FCD block CSI DeleteVolume"
}

func (r orphanedCNSSnapshot) Check(pv model.PersistentVolume, st model.State) *model.Diagnosis {
	if !strings.Contains(pv.Driver(), "vsphere") || !stuck(pv) {
		return nil
	}
	ev := evidenceFromEvents(st, pv.Metadata.Name, "snapshot", "still has", "DeleteVolume")
	for _, f := range st.BackendFindings[pv.Metadata.Name] {
		if f.Kind == "snapshot" {
			ev = append(ev, fmt.Sprintf("CNS probe: snapshot %s on FCD %s", f.ID, pv.VolumeHandle()))
		}
	}
	if len(ev) == 0 {
		return nil
	}
	handle := pv.VolumeHandle()
	return &model.Diagnosis{
		Title:    "Backing FCD still has CNS snapshots",
		Severity: model.SevCritical,
		Cause: "vSphere CSI refuses DeleteVolume while the First Class Disk still " +
			"carries CNS snapshots. Those snapshots are usually left behind by a " +
			"backup product whose cleanup failed, so they are invisible from " +
			"Kubernetes. The PV will stay in this state indefinitely; it is not " +
			"a timing issue and will not resolve on its own.",
		Evidence: ev,
		Remediation: []model.Step{
			{Cmd: fmt.Sprintf("govc volume.snapshot.ls %s", handle),
				Note: "List snapshots on the FCD. Requires govc and vCenter credentials.", Danger: model.Safe},
			{Cmd: fmt.Sprintf("govc volume.snapshot.rm %s <snapshot-id>", handle),
				Note: "Remove each snapshot. Confirm with the backup owner first that the snapshot is not an active restore point.", Danger: model.Caution},
			{Note: "No govc? In vCenter: Monitor > Cloud Native Storage > Container Volumes, find the volume by its ID, delete its snapshots. Or delegate to the vSphere team with the FCD ID above.", Danger: model.Safe},
			{Cmd: fmt.Sprintf("kubectl get pv %s -w", pv.Metadata.Name),
				Note: "Once the last snapshot is gone, CSI retries DeleteVolume and the finalizer clears by itself. Do nothing else.", Danger: model.Safe},
		},
		AntiFix: finalizerAntiFix + "\n\nFor vSphere specifically: the orphaned VMDK keeps consuming datastore " +
			"capacity and no longer appears in the CNS container-volume view, which makes it " +
			"very hard to find later.",
		DocsRef: "docs/failure-modes.md#vsphere-orphaned-snapshot",
	}
}

// ---------- 2. generic CSI DeleteVolume failure ----------

type csiDeleteVolumeFailing struct{}

func (csiDeleteVolumeFailing) ID() string { return "csi-deletevolume-failing" }
func (csiDeleteVolumeFailing) Summary() string {
	return "CSI driver is returning an error from DeleteVolume"
}

func (r csiDeleteVolumeFailing) Check(pv model.PersistentVolume, st model.State) *model.Diagnosis {
	if pv.Spec.CSI == nil || !stuck(pv) {
		return nil
	}
	// The more specific vSphere rule owns this case.
	if (orphanedCNSSnapshot{}).Check(pv, st) != nil {
		return nil
	}
	ev := evidenceFromEvents(st, pv.Metadata.Name, "failed to delete", "DeleteVolume", "VolumeFailedDelete", "rpc error")
	if len(ev) == 0 {
		return nil
	}
	return &model.Diagnosis{
		Title:    "CSI DeleteVolume is failing",
		Severity: model.SevCritical,
		Cause: fmt.Sprintf("The external-provisioner for %s cannot delete the backing volume. "+
			"Common causes: expired or rotated storage credentials, the volume was removed "+
			"out-of-band on the storage array, a snapshot or clone still depends on it, or "+
			"the backend is read-only.", pv.Driver()),
		Evidence: ev,
		Remediation: []model.Step{
			{Cmd: fmt.Sprintf("kubectl -n kube-system logs -l app=%s -c csi-provisioner --tail=100 | grep -i %s", strings.Split(pv.Driver(), ".")[0], pv.VolumeHandle()),
				Note: "Read the driver's own error. Namespace and label differ per driver; on OpenShift try -n openshift-cluster-csi-drivers.", Danger: model.Safe},
			{Note: "If the backing volume genuinely no longer exists on the array, the correct fix is to make the driver's delete succeed (or idempotently no-op), not to strip the finalizer.", Danger: model.Safe},
		},
		AntiFix: finalizerAntiFix,
		DocsRef: "docs/failure-modes.md#csi-deletevolume-failing",
	}
}

// ---------- 3. dangling VolumeAttachment ----------

type danglingVolumeAttachment struct{}

func (danglingVolumeAttachment) ID() string { return "dangling-volumeattachment" }
func (danglingVolumeAttachment) Summary() string {
	return "VolumeAttachment references a node that no longer exists"
}

func (r danglingVolumeAttachment) Check(pv model.PersistentVolume, st model.State) *model.Diagnosis {
	var ev []string
	var vaNames []string
	for _, va := range st.AttachmentsFor(pv.Metadata.Name) {
		if !st.NodeExists(va.Spec.NodeName) {
			ev = append(ev, fmt.Sprintf("volumeattachment/%s targets node %q which is not in the cluster (attached=%v)",
				va.Metadata.Name, va.Spec.NodeName, va.Status.Attached))
			vaNames = append(vaNames, va.Metadata.Name)
		}
	}
	if len(ev) == 0 {
		return nil
	}
	steps := []model.Step{
		{Cmd: fmt.Sprintf("kubectl get volumeattachment %s -o yaml", vaNames[0]), Note: "Confirm the node is genuinely gone and not merely NotReady.", Danger: model.Safe},
	}
	for _, n := range vaNames {
		steps = append(steps, model.Step{
			Cmd:    fmt.Sprintf("kubectl delete volumeattachment %s", n),
			Note:   "Safe once the node is confirmed deleted: the attachment describes a machine that no longer exists. This does not touch data.",
			Danger: model.Caution,
		})
	}
	return &model.Diagnosis{
		Title:    "Attachment left behind by a deleted node",
		Severity: model.SevWarning,
		Cause: "The node was removed while the volume was still attached, so the " +
			"attach/detach controller has no node to detach from. The volume stays " +
			"logically attached and cannot be mounted elsewhere or released.",
		Evidence:    ev,
		Remediation: steps,
		AntiFix: "Do not delete the PV or PVC to work around this. The stale " +
			"VolumeAttachment is the blocker and it is the safe object to remove; the PV is not.",
		DocsRef: "docs/failure-modes.md#dangling-volumeattachment",
	}
}

// ---------- 4. pvc-protection with a live pod ----------

type pvcProtectionLivePod struct{}

func (pvcProtectionLivePod) ID() string { return "pvc-protection-live-pod" }
func (pvcProtectionLivePod) Summary() string {
	return "PVC deletion is blocked by a pod that still mounts it (working as intended)"
}

func (r pvcProtectionLivePod) Check(pv model.PersistentVolume, st model.State) *model.Diagnosis {
	if pv.Spec.ClaimRef == nil {
		return nil
	}
	pvc, ok := st.PVC(pv.Spec.ClaimRef.Namespace, pv.Spec.ClaimRef.Name)
	if !ok || !pvc.Metadata.Deleting() || !pvc.Metadata.HasFinalizer("pvc-protection") {
		return nil
	}
	pods := st.PodsUsingPVC(pvc.Metadata.Namespace, pvc.Metadata.Name)
	if len(pods) == 0 {
		return nil
	}
	var ev []string
	for _, p := range pods {
		ev = append(ev, fmt.Sprintf("pod/%s (%s, node %s) still mounts pvc/%s",
			p.Metadata.Name, p.Status.Phase, p.Spec.NodeName, pvc.Metadata.Name))
	}
	return &model.Diagnosis{
		Title:    "PVC deletion correctly blocked by running consumers",
		Severity: model.SevInfo,
		Cause: "kubernetes.io/pvc-protection is doing its job: the claim is marked for " +
			"deletion but pods still mount it. This is not a bug and needs no repair - " +
			"it needs the workload scaled down.",
		Evidence: ev,
		Remediation: []model.Step{
			{Cmd: fmt.Sprintf("kubectl -n %s get pods -o wide", pvc.Metadata.Namespace), Note: "Identify the owning Deployment/StatefulSet.", Danger: model.Safe},
			{Note: "Scale the owning controller to 0. Deleting the pod alone is not enough: the controller recreates it and the finalizer stays.", Danger: model.Caution},
		},
		AntiFix: "Removing the pvc-protection finalizer while a pod has the volume mounted " +
			"can corrupt the filesystem: the volume may be detached underneath a running process.",
		DocsRef: "docs/failure-modes.md#pvc-protection-live-pod",
	}
}

// ---------- 5. backup product finalizer ----------

type backupFinalizer struct{}

func (backupFinalizer) ID() string { return "backup-finalizer" }
func (backupFinalizer) Summary() string {
	return "A backup product's finalizer is holding the volume"
}

var backupFinalizers = map[string]string{
	"kasten":   "Kasten K10",
	"k10":      "Kasten K10",
	"velero":   "Velero",
	"trilio":   "TrilioVault",
	"stash":    "Stash",
	"portworx": "Portworx",
}

func (r backupFinalizer) Check(pv model.PersistentVolume, st model.State) *model.Diagnosis {
	if !pv.Metadata.Deleting() {
		return nil
	}
	var ev []string
	var product string
	for _, f := range pv.Metadata.Finalizers {
		lf := strings.ToLower(f)
		for k, name := range backupFinalizers {
			if strings.Contains(lf, k) {
				product = name
				ev = append(ev, "finalizer: "+f)
			}
		}
	}
	if product == "" {
		return nil
	}
	return &model.Diagnosis{
		Title:    product + " finalizer is blocking deletion",
		Severity: model.SevWarning,
		Cause: product + " registered a finalizer so it can clean up snapshots or " +
			"export data before the volume disappears. The volume is waiting on that " +
			"product, not on CSI. Usually the backup component is unhealthy, its " +
			"credentials expired, or its target storage is unreachable.",
		Evidence: ev,
		Remediation: []model.Step{
			{Note: "Check that " + product + " is healthy and can reach its backup target.", Danger: model.Safe},
			{Note: "Cancel or complete any in-flight policy run referencing this volume, through the product's own UI/API. It will then release the finalizer itself.", Danger: model.Caution},
		},
		AntiFix: "Stripping a backup product's finalizer can leave orphaned snapshots on " +
			"the storage backend - which is exactly what later blocks CSI DeleteVolume. " +
			"You would be trading a visible problem for an invisible one.",
		DocsRef: "docs/failure-modes.md#backup-finalizer",
	}
}

// ---------- 6. stale claimRef ----------

type staleClaimRef struct{}

func (staleClaimRef) ID() string { return "stale-claimref" }
func (staleClaimRef) Summary() string {
	return "PV is bound to a PVC that no longer exists"
}

func (r staleClaimRef) Check(pv model.PersistentVolume, st model.State) *model.Diagnosis {
	if pv.Spec.ClaimRef == nil || pv.Metadata.Deleting() {
		return nil
	}
	if pv.Status.Phase != "Bound" && pv.Status.Phase != "Released" {
		return nil
	}
	ref := pv.Spec.ClaimRef
	if _, ok := st.PVC(ref.Namespace, ref.Name); ok {
		return nil
	}
	sev := model.SevWarning
	if pv.Status.Phase == "Bound" {
		sev = model.SevCritical
	}
	return &model.Diagnosis{
		Title:    "claimRef points at a deleted PVC",
		Severity: sev,
		Cause: fmt.Sprintf("The PV still references %s/%s, which does not exist. While the "+
			"claimRef is set, no new PVC can bind to this volume - it is reserved for a "+
			"claim that will never come back. With reclaimPolicy=%s the data is intact.",
			ref.Namespace, ref.Name, pv.Spec.PersistentVolumeReclaimPolicy),
		Evidence: []string{fmt.Sprintf("phase=%s claimRef=%s/%s uid=%s", pv.Status.Phase, ref.Namespace, ref.Name, ref.UID)},
		Remediation: []model.Step{
			{Note: "To keep the data and let a new PVC bind, clear only the claimRef. The volume returns to Available.", Danger: model.Safe},
			{Cmd: fmt.Sprintf(`kubectl patch pv %s --type=json -p='[{"op":"remove","path":"/spec/claimRef"}]'`, pv.Metadata.Name),
				Note: "Reversible and non-destructive: it does not touch the backing disk.", Danger: model.Caution},
			{Note: "To bind it to a specific new PVC instead, set claimRef.name/namespace and clear claimRef.uid.", Danger: model.Caution},
		},
		DocsRef: "docs/failure-modes.md#stale-claimref",
	}
}

// ---------- 7. Released + Retain is not a bug ----------

type retainNotABug struct{}

func (retainNotABug) ID() string { return "retain-released-expected" }
func (retainNotABug) Summary() string {
	return "Released PV with reclaimPolicy=Retain is expected behaviour"
}

func (r retainNotABug) Check(pv model.PersistentVolume, st model.State) *model.Diagnosis {
	if pv.Status.Phase != "Released" || pv.Spec.PersistentVolumeReclaimPolicy != "Retain" || pv.Metadata.Deleting() {
		return nil
	}
	// If a more serious rule already explains this PV, stay quiet.
	if (staleClaimRef{}).Check(pv, st) != nil {
		return nil
	}
	return &model.Diagnosis{
		Title:    "Released by design, not stuck",
		Severity: model.SevInfo,
		Cause: "reclaimPolicy=Retain means Kubernetes deliberately keeps the volume and " +
			"its data after the claim goes away, and deliberately does not recycle it. " +
			"Nothing is broken. It stays Released until an administrator acts.",
		Evidence: []string{fmt.Sprintf("phase=Released reclaimPolicy=Retain capacity=%s", pv.Size())},
		Remediation: []model.Step{
			{Note: "Keep the data and reuse the volume: clear spec.claimRef to return it to Available.", Danger: model.Caution},
			{Note: "Discard the data: delete the PV. With Retain this leaves the backing disk on the storage system, which you must then remove there yourself.", Danger: model.Destructive},
		},
		DocsRef: "docs/failure-modes.md#retain-released-expected",
	}
}

// ---------- 8. multi-attach ----------

type multiAttach struct{}

func (multiAttach) ID() string { return "multi-attach-rwo" }
func (multiAttach) Summary() string {
	return "RWO volume is being claimed by a pod on a second node"
}

func (r multiAttach) Check(pv model.PersistentVolume, st model.State) *model.Diagnosis {
	rwo := false
	for _, m := range pv.Spec.AccessModes {
		if m == "ReadWriteOnce" {
			rwo = true
		}
	}
	if !rwo {
		return nil
	}
	ev := evidenceFromEvents(st, pv.Metadata.Name, "Multi-Attach", "volume is already exclusively attached")
	if pv.Spec.ClaimRef != nil {
		for _, e := range st.EventsFor("Pod", "") {
			if strings.Contains(e.Message, "Multi-Attach") && strings.Contains(e.Message, pv.Metadata.Name) {
				ev = append(ev, "pod event: "+strings.TrimSpace(e.Message))
			}
		}
	}
	if len(ev) == 0 {
		return nil
	}
	return &model.Diagnosis{
		Title:    "Multi-Attach error on a ReadWriteOnce volume",
		Severity: model.SevWarning,
		Cause: "An RWO volume can only be attached to one node at a time. A pod is being " +
			"scheduled onto a different node than the one currently holding the volume - " +
			"typically after a node failure, or from a Deployment with RollingUpdate " +
			"strategy where old and new pods overlap.",
		Evidence: ev,
		Remediation: []model.Step{
			{Note: "For a rolling update: switch the workload to strategy Recreate, or use a StatefulSet. RWO plus RollingUpdate deadlocks by construction.", Danger: model.Safe},
			{Note: "After a node failure: confirm the old node is truly gone before forcing detach, otherwise two kernels may write to one filesystem.", Danger: model.Caution},
			{Note: "If genuinely shared access is required, move to an RWX class (CephFS/NFS) rather than fighting the attachment.", Danger: model.Safe},
		},
		DocsRef: "docs/failure-modes.md#multi-attach-rwo",
	}
}

// ---------- 9. terminating too long, no other explanation ----------

type terminatingTooLong struct{}

func (terminatingTooLong) ID() string { return "terminating-no-progress" }
func (terminatingTooLong) Summary() string {
	return "PV has been terminating for a long time with no identified cause"
}

const stuckThreshold = 15 * time.Minute

func (r terminatingTooLong) Check(pv model.PersistentVolume, st model.State) *model.Diagnosis {
	if !pv.Metadata.Deleting() || pv.Metadata.DeletingFor(st.Now) < stuckThreshold {
		return nil
	}
	// Only fire when nothing more specific matched.
	for _, other := range All() {
		if other.ID() == r.ID() {
			continue
		}
		if other.Check(pv, st) != nil {
			return nil
		}
	}
	return &model.Diagnosis{
		Title:    "Terminating with no identified cause",
		Severity: model.SevWarning,
		Cause: fmt.Sprintf("Marked for deletion %s ago and still present, but no rule in this "+
			"tool recognises why. The finalizers below name the controller that has not "+
			"finished its work.", pv.Metadata.DeletingFor(st.Now).Round(time.Minute)),
		Evidence: []string{
			fmt.Sprintf("finalizers=%v phase=%s driver=%s", pv.Metadata.Finalizers, pv.Status.Phase, pv.Driver()),
		},
		Remediation: []model.Step{
			{Cmd: fmt.Sprintf("kubectl describe pv %s", pv.Metadata.Name), Note: "Read the events at the bottom.", Danger: model.Safe},
			{Note: "Identify which controller owns each finalizer above and check that it is running and healthy. A finalizer whose controller is uninstalled will never clear - that is the one legitimate reason to remove one by hand, and only after confirming the backing storage is already gone.", Danger: model.Safe},
			{Note: "If this turns out to be a recognisable pattern, please open an issue with the (redacted) output of 'pvdoctor dump' - new rules come from real cases.", Danger: model.Safe},
		},
		AntiFix: finalizerAntiFix,
		DocsRef: "docs/failure-modes.md#terminating-no-progress",
	}
}
