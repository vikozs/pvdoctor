# Failure modes

One section per rule. Each includes the error strings you likely searched for,
what is actually happening, the safe fix, and what the popular dangerous fix
destroys.

---

## vsphere-orphaned-snapshot

**You probably searched for one of these:**

```
failed to delete volume ...: the volume still has snapshots
rpc error: code = FailedPrecondition desc = ... snapshot
CnsFault error: CNS: Failed to delete volume
PV stuck Terminating vsphere csi
```

**What is happening.** vSphere CSI stores each PV as a First Class Disk (FCD).
CNS refuses to delete an FCD that still carries snapshots. Snapshots are usually
created by a backup product; if its cleanup failed, or the protection policy was
deleted before the volume, the snapshots survive with no Kubernetes object
referencing them. Nothing in `kubectl` shows them. The external-provisioner
retries forever and the `pv-protection` finalizer never clears.

**Safe fix.**

```sh
govc volume.snapshot.ls  <volume-handle>
govc volume.snapshot.rm  <volume-handle> <snapshot-id>
```

`govc` needs `GOVC_URL`, `GOVC_USERNAME`, `GOVC_PASSWORD`, and usually
`GOVC_INSECURE=1` for an internal CA. On Windows, `.\govc.exe`.

No `govc` or no vCenter rights? The same view exists in the UI:
**vCenter > Monitor > Cloud Native Storage > Container Volumes**, find the volume
by ID, delete its snapshots. If storage is a different team's responsibility,
hand them the FCD ID — that is the only piece of information they need.

Once the last snapshot is gone, CSI's next retry succeeds and the PV disappears
on its own. Do nothing else.

**The dangerous fix and what it costs.** Removing the finalizer deletes the PV
object while the FCD still exists. The disk keeps consuming datastore capacity,
it no longer appears in the Container Volumes view (that view is populated from
Kubernetes metadata), and nothing anywhere records that it belonged to a cluster.
Finding it later means diffing datastore contents against live volumes by hand.

---

## csi-deletevolume-failing

**Searched for:** `VolumeFailedDelete`, `failed to provision volume`,
`rpc error: code = Internal desc = DeleteVolume`.

**What is happening.** The driver's `DeleteVolume` call is returning an error.
Frequent causes: storage credentials rotated or expired, the backing volume was
deleted out-of-band on the array (the driver is not idempotent about this), a
clone or snapshot still depends on it, or the backend is read-only or full.

**Safe fix.** Read the driver's own logs — the CSI error message is nearly always
specific enough to act on:

```sh
kubectl get pods -A | grep -i csi     # find the controller pod of your driver
kubectl -n <namespace> logs <controller-pod> -c csi-provisioner --tail=200
```

On OpenShift the namespace is usually `openshift-cluster-csi-drivers`.
Grep for the volume handle. Fix the underlying condition; the finalizer clears
itself. If the volume genuinely no longer exists on the array, the right fix is
still to make the delete path succeed — most drivers treat "not found" as success
in current versions, so this often means upgrading the driver.

---

## dangling-volumeattachment

**Searched for:** `Multi-Attach error for volume`, `volume is already exclusively
attached to one node`, PV stuck after node deletion.

**What is happening.** A node was removed while a volume was still attached. The
attach/detach controller has no node to detach from, so the `VolumeAttachment`
persists and the volume stays logically attached.

**Safe fix.** Confirm the node is genuinely gone (not merely `NotReady` — a
partitioned node may still be writing), then delete the attachment object:

```sh
kubectl get volumeattachment <name> -o yaml
kubectl get node <nodeName>            # expect NotFound
kubectl delete volumeattachment <name>
```

This describes a machine that no longer exists; removing it touches no data.

**Do not** delete the PV or PVC to work around this. The stale attachment is the
blocker and it is the object that is safe to remove.

---

## pvc-protection-live-pod

**Searched for:** `PVC stuck terminating`, `kubernetes.io/pvc-protection`.

**What is happening.** Nothing is broken. The finalizer exists precisely to stop
a volume being pulled out from under a running pod.

**Safe fix.** Scale the owning controller to zero. Deleting the pod alone does
not work — the Deployment or StatefulSet recreates it and the finalizer stays.

**Do not** remove the finalizer while a pod has the filesystem mounted. The
volume can be detached under a running process, which risks filesystem
corruption on a volume you were probably trying to preserve.

---

## backup-finalizer

**Searched for:** `kasten.io/k10-protection`, `velero.io/pv-protection`, PV stuck
terminating after backup.

**What is happening.** The backup product registered a finalizer so it can clean
up its own snapshots or exports before the volume disappears. The volume is
waiting on that product, not on CSI. Usually the product is unhealthy, its
credentials expired, or its backup target is unreachable.

**Safe fix.** Restore the product to health, or cancel/complete the in-flight
policy run through its own UI or API. It releases the finalizer itself.

**The dangerous fix and what it costs.** Stripping a backup product's finalizer
skips its snapshot cleanup — which produces exactly the orphaned snapshots that
later block CSI `DeleteVolume`. You trade a visible problem for an invisible one.

---

## stale-claimref

**Searched for:** `PV Released not Available`, `PV won't bind`, `claimRef`.

**What is happening.** `spec.claimRef` still names a PVC that no longer exists.
While it is set, the volume is reserved for a claim that will never return, so no
new PVC can bind — even one with a matching name, because the UID differs.

**Safe fix.** It depends on the reclaim policy.

With `Delete`, Kubernetes is entitled to remove the backing disk and may already
be doing so. If you need the data, stop that first, then confirm on the storage
system that the disk still exists:

```sh
kubectl patch pv <name> -p '{"spec":{"persistentVolumeReclaimPolicy":"Retain"}}'
```

With `Retain`, Kubernetes has not deleted the data. Clear only the claimRef to
return the volume to `Available`:

```sh
kubectl patch pv <name> --type=json -p='[{"op":"remove","path":"/spec/claimRef"}]'
```

This does not touch the backing disk, but any matching PVC can then bind to the
volume and write to it. To bind it to a specific new PVC instead, set
`claimRef.name`/`.namespace` and clear `claimRef.uid`.

---

## retain-released-expected

**Searched for:** `PV stuck in Released`.

**What is happening.** `reclaimPolicy=Retain` means Kubernetes deliberately keeps
the volume and its data after the claim goes away, and deliberately does not
recycle it. `Released` is the correct resting state, indefinitely, until an
administrator decides.

**Options.** Clear the claimRef to reuse it (above), or delete the PV to discard
it — remembering that with `Retain`, deleting the PV leaves the disk on the
storage system for you to remove there.

---

## multi-attach-rwo

**Searched for:** `Multi-Attach error for volume`, `Unable to attach or mount
volumes`, pod stuck `ContainerCreating` after rollout.

**What is happening.** An RWO volume attaches to one node at a time. A pod is
being scheduled onto a different node than the one holding it.

**Safe fix.** For rolling updates this is structural, not transient: a Deployment
with `RollingUpdate` and an RWO volume deadlocks, because the new pod waits for a
volume the old pod still holds. Switch to `strategy: Recreate`, or use a
StatefulSet. After a genuine node failure, wait for the detach timeout (~6 min)
or confirm the node is gone before forcing anything — two kernels writing one
filesystem is worse than downtime. If access really must be shared, move to an
RWX class (CephFS, NFS) rather than fighting the attachment.

---

## reclaim-failed

**Searched for:** `PV Failed`, `VolumeFailedDelete`, `no deletable volume plugin
matched`.

**What is happening.** The claim was deleted and Kubernetes tried to reclaim the
volume, but that failed. Events expire after an hour by default, so often only
`status.message` still says why.

**Safe fix.** Read the message, then fix the storage side: credentials, a snapshot
or clone that depends on the disk, or a provisioner that is not running. If you
need the data, set `persistentVolumeReclaimPolicy` to `Retain` first, so that a
retry cannot delete the disk.

**Do not** remove the finalizer. The disk most likely still exists.

---

## terminating-no-progress

The fallback. `pvdoctor` sees a volume stuck past 15 minutes but recognises no
specific cause. The finalizer list names the controller that has not finished.

Identify which controller owns each finalizer and check that it is running. A
finalizer whose controller has been *uninstalled* will never clear — that is the
one legitimate reason to remove one by hand, and only after confirming the
backing storage is already gone.

If you find a reproducible pattern here, please open an issue with a redacted
dump. New rules come from real cases.
