# Contributing

The most valuable contribution is a **failure mode**, not code.

## Reporting one

```sh
mkdir dump && for r in pv pvc pods nodes volumeattachments namespaces events; do
  kubectl get $r -A -o json > dump/$r.json 2>/dev/null || kubectl get $r -o json > dump/$r.json
done
```

Redact it (namespace names, volume handles, hostnames — the shapes matter, the
values don't) and open an issue with:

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
- defer to a more specific rule rather than double-reporting the same volume
- classify every step's `Danger` honestly
- carry an `AntiFix` if the condition is one where finalizer removal is the
  popular internet answer

### Rules must never

- emit a command that removes finalizers (there is a test for this)
- suggest deleting a PV or PVC as a workaround for a fixable backend condition
