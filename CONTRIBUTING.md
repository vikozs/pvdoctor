# Contributing

The most valuable contribution is a **failure mode**, not code.

## Reporting one

```sh
(
  set -euo pipefail
  umask 077
  mkdir dump
  for r in pv pvc pods nodes volumeattachments events; do
    kubectl get "$r" -A -o json | jq '{items: [.items[] | {
      metadata: (.metadata | {name, namespace, uid, finalizers, creationTimestamp, deletionTimestamp}),
      spec: (.spec // {} | {nodeName, attacher, volumeName, capacity, accessModes, storageClassName,
        persistentVolumeReclaimPolicy, claimRef,
        source: {persistentVolumeName: .source.persistentVolumeName?},
        csi: (.csi | if . then {driver, volumeHandle, fsType} else null end),
        volumes: [.volumes[]? | select(.persistentVolumeClaim) | {name, persistentVolumeClaim}]}),
      status: (.status // {} | {phase, reason, message, attached, attachError, detachError}),
      reason, message, type, count, lastTimestamp, involvedObject}]}' > "dump/$r.json"
  done
)
```

The filter drops environment variables, arguments, annotations and
`volumeAttributes`, which often hold credentials. Do not replace it with a plain
`-o json`.

Then redact what is left (namespace names, volume handles, hostnames, event
messages: the shapes matter, the values don't) and open an issue with:

- the dump
- what the symptom looked like
- **what actually fixed it**

That last line is the part nobody writes down, and it's the part that becomes a
rule.

## Adding a rule

1. Add a struct to `internal/rules/rules.go` implementing `Rule`, and
   `register()` it in `init()`.
2. Add the triggering objects to `hack/gen-fixtures.sh`.
3. Add an expectation to `internal/rules/rules_test.go`.
4. Add a section to `docs/failure-modes.md` with the anchor your `DocsRef` uses.
   Include the literal error strings people search for — that documentation is
   how most users will find this project.
5. `make test`

### Rules must

- be pure: no I/O, no mutation, no clock reads except `st.Now`
- stay silent when they conclude something from a missing object and
  `st.Unread(resource)` is true
- build commands with `step()`, which quotes values from the cluster
- defer to a more specific rule rather than double-reporting the same volume
- classify every step's `Danger` honestly
- carry an `AntiFix` if the condition is one where finalizer removal is the
  popular internet answer

### Rules must never

- emit a command that removes finalizers (there is a test for this)
- suggest deleting a PV or PVC as a workaround for a fixable backend condition
