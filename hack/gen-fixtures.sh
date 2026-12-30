#!/usr/bin/env bash
# Generates the offline cluster dump used by tests, `make demo`, and the README.
# Timestamps are relative to now so that duration-based rules stay realistic.
set -euo pipefail

DIR="${1:-testdata/basic}"
mkdir -p "$DIR"

# GNU date takes -d @seconds, BSD date (macOS) takes -r seconds.
NOW=$(date +%s)
ago() {
  local t=$((NOW - $1 * 60))
  date -u -d "@$t" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$t" +%Y-%m-%dT%H:%M:%SZ
}

# Minutes ago.
T_SNAP=$(ago 180)
T_BACKUP=$(ago 40)
T_UNKNOWN=$(ago 90)
T_OLD=$(ago 28800)

cat > "$DIR/pv.json" <<EOF
{"items":[
 {"metadata":{"name":"pvc-1a2b3c4d-vsphere","uid":"1a2b3c4d",
   "deletionTimestamp":"$T_SNAP","creationTimestamp":"$T_OLD",
   "finalizers":["kubernetes.io/pv-protection","external-attacher/csi-vsphere-vmware-com"]},
  "spec":{"capacity":{"storage":"50Gi"},"accessModes":["ReadWriteOnce"],
   "storageClassName":"thin-csi","persistentVolumeReclaimPolicy":"Delete",
   "claimRef":{"kind":"PersistentVolumeClaim","namespace":"payments","name":"data-payments-0","uid":"aaa-111"},
   "csi":{"driver":"csi.vsphere.vmware.com","volumeHandle":"e4f5a6b7-c8d9-4e0f-a1b2-c3d4e5f60718","fsType":"ext4"}},
  "status":{"phase":"Bound"}},

 {"metadata":{"name":"pvc-2b3c4d5e-detached","uid":"2b3c4d5e","creationTimestamp":"$T_OLD",
   "finalizers":["kubernetes.io/pv-protection"]},
  "spec":{"capacity":{"storage":"20Gi"},"accessModes":["ReadWriteOnce"],
   "storageClassName":"thin-csi","persistentVolumeReclaimPolicy":"Retain",
   "claimRef":{"kind":"PersistentVolumeClaim","namespace":"analytics","name":"cache","uid":"bbb-222"},
   "csi":{"driver":"csi.vsphere.vmware.com","volumeHandle":"11111111-2222-3333-4444-555555555555"}},
  "status":{"phase":"Released"}},

 {"metadata":{"name":"pvc-3c4d5e6f-kasten","uid":"3c4d5e6f","creationTimestamp":"$T_OLD",
   "deletionTimestamp":"$T_BACKUP",
   "finalizers":["kubernetes.io/pv-protection","kasten.io/k10-protection"]},
  "spec":{"capacity":{"storage":"100Gi"},"accessModes":["ReadWriteOnce"],
   "storageClassName":"thin-csi","persistentVolumeReclaimPolicy":"Delete",
   "claimRef":{"kind":"PersistentVolumeClaim","namespace":"kafka","name":"data-kafka-0","uid":"ccc-333"},
   "csi":{"driver":"csi.vsphere.vmware.com","volumeHandle":"99999999-8888-7777-6666-555555555555"}},
  "status":{"phase":"Bound"}},

 {"metadata":{"name":"pvc-4d5e6f70-node-gone","uid":"4d5e6f70","creationTimestamp":"$T_OLD",
   "finalizers":["kubernetes.io/pv-protection"]},
  "spec":{"capacity":{"storage":"10Gi"},"accessModes":["ReadWriteOnce"],
   "storageClassName":"thin-csi","persistentVolumeReclaimPolicy":"Delete",
   "claimRef":{"kind":"PersistentVolumeClaim","namespace":"registry","name":"registry-data","uid":"ddd-444"},
   "csi":{"driver":"csi.vsphere.vmware.com","volumeHandle":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}},
  "status":{"phase":"Bound"}},

 {"metadata":{"name":"pvc-5e6f7081-mystery","uid":"5e6f7081","creationTimestamp":"$T_OLD",
   "deletionTimestamp":"$T_UNKNOWN",
   "finalizers":["kubernetes.io/pv-protection","some-operator.example.com/cleanup"]},
  "spec":{"capacity":{"storage":"5Gi"},"accessModes":["ReadWriteOnce"],
   "storageClassName":"thin-csi","persistentVolumeReclaimPolicy":"Delete",
   "csi":{"driver":"csi.vsphere.vmware.com","volumeHandle":"deadbeef-0000-1111-2222-333333333333"}},
  "status":{"phase":"Released"}},

 {"metadata":{"name":"pvc-6f708192-healthy","uid":"6f708192","creationTimestamp":"$T_OLD",
   "finalizers":["kubernetes.io/pv-protection"]},
  "spec":{"capacity":{"storage":"8Gi"},"accessModes":["ReadWriteOnce"],
   "storageClassName":"thin-csi","persistentVolumeReclaimPolicy":"Delete",
   "claimRef":{"kind":"PersistentVolumeClaim","namespace":"registry","name":"registry-logs","uid":"fff-666"},
   "csi":{"driver":"csi.vsphere.vmware.com","volumeHandle":"cafe0000-1111-2222-3333-444444444444"}},
  "status":{"phase":"Bound"}},

 {"metadata":{"name":"pvc-708192a3-failed","uid":"708192a3","creationTimestamp":"$T_OLD",
   "finalizers":["kubernetes.io/pv-protection"]},
  "spec":{"capacity":{"storage":"12Gi"},"accessModes":["ReadWriteOnce"],
   "storageClassName":"thin-csi","persistentVolumeReclaimPolicy":"Delete",
   "claimRef":{"kind":"PersistentVolumeClaim","namespace":"analytics","name":"scratch","uid":"999-777"},
   "csi":{"driver":"csi.vsphere.vmware.com","volumeHandle":"f00d0000-1111-2222-3333-444444444444"}},
  "status":{"phase":"Failed","message":"no deletable volume plugin matched"}}
]}
EOF

cat > "$DIR/pvc.json" <<EOF
{"items":[
 {"metadata":{"name":"data-payments-0","namespace":"payments","uid":"aaa-111",
   "deletionTimestamp":"$T_SNAP","finalizers":["kubernetes.io/pvc-protection"]},
  "spec":{"volumeName":"pvc-1a2b3c4d-vsphere"},"status":{"phase":"Bound"}},
 {"metadata":{"name":"data-kafka-0","namespace":"kafka","uid":"ccc-333",
   "deletionTimestamp":"$T_BACKUP","finalizers":["kubernetes.io/pvc-protection"]},
  "spec":{"volumeName":"pvc-3c4d5e6f-kasten"},"status":{"phase":"Bound"}},
 {"metadata":{"name":"registry-logs","namespace":"registry","uid":"fff-666"},
  "spec":{"volumeName":"pvc-6f708192-healthy"},"status":{"phase":"Bound"}}
]}
EOF

cat > "$DIR/pods.json" <<EOF
{"items":[
 {"metadata":{"name":"payments-0","namespace":"payments"},
  "spec":{"nodeName":"worker-02","volumes":[{"name":"data","persistentVolumeClaim":{"claimName":"data-payments-0"}}]},
  "status":{"phase":"Running"}},
 {"metadata":{"name":"registry-7d9f8","namespace":"registry"},
  "spec":{"nodeName":"worker-01","volumes":[{"name":"logs","persistentVolumeClaim":{"claimName":"registry-logs"}}]},
  "status":{"phase":"Running"}}
]}
EOF

cat > "$DIR/nodes.json" <<'EOF'
{"items":[
 {"metadata":{"name":"worker-01"}},
 {"metadata":{"name":"worker-02"}},
 {"metadata":{"name":"worker-03"}},
 {"metadata":{"name":"worker-04"}}
]}
EOF

cat > "$DIR/volumeattachments.json" <<'EOF'
{"items":[
 {"metadata":{"name":"csi-88ffee00"},
  "spec":{"attacher":"csi.vsphere.vmware.com","nodeName":"worker-07",
   "source":{"persistentVolumeName":"pvc-4d5e6f70-node-gone"}},
  "status":{"attached":true}},
 {"metadata":{"name":"csi-11aabb22"},
  "spec":{"attacher":"csi.vsphere.vmware.com","nodeName":"worker-02",
   "source":{"persistentVolumeName":"pvc-1a2b3c4d-vsphere"}},
  "status":{"attached":true}}
]}
EOF

cat > "$DIR/events.json" <<EOF
{"items":[
 {"metadata":{"name":"e1"},"type":"Warning","reason":"VolumeFailedDelete","count":214,
  "lastTimestamp":"$T_BACKUP",
  "involvedObject":{"kind":"PersistentVolume","name":"pvc-1a2b3c4d-vsphere"},
  "message":"rpc error: code = FailedPrecondition desc = failed to delete volume e4f5a6b7-c8d9-4e0f-a1b2-c3d4e5f60718: the volume still has 2 snapshots"},
 {"metadata":{"name":"e2"},"type":"Warning","reason":"FailedAttachVolume","count":9,
  "lastTimestamp":"$T_BACKUP",
  "involvedObject":{"kind":"Pod","namespace":"registry","name":"registry-7d9f8"},
  "message":"Multi-Attach error for volume \\"pvc-4d5e6f70-node-gone\\" Volume is already exclusively attached to one node and can't be attached to another"}
]}
EOF

echo "fixtures written to $DIR"
