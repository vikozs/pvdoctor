package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vikozs/pvdoctor/internal/output"
)

const dump = "../../testdata/basic"

func cli(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	output.Color = false
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

// partial copies the fixture dump without the named files.
func partial(t *testing.T, without ...string) string {
	t.Helper()
	d := t.TempDir()
	files, _ := filepath.Glob(dump + "/*.json")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, filepath.Base(f)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, w := range without {
		if err := os.Remove(filepath.Join(d, w+".json")); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestBadCommandLines(t *testing.T) {
	for _, args := range [][]string{
		{}, {"nope"}, {"explain"}, {"scan", "--nope"}, {"scan", "extra", "--fail-on", "warning"},
		{"scan", "--fail-on", "warn"}, {"scan", "-o", "yaml"}, {"scan", "--rule", "stale"}, {"scan", "--timeout", "0s"},
		{"explain", "no-such-pv", "--from", dump},
	} {
		if code, out, errb := cli(t, args...); code != exitUsage || out != "" || errb == "" {
			t.Errorf("%v: code %d, stdout %q, stderr %q", args, code, out, errb)
		}
	}
}

func TestUnreadablePVsAreAnError(t *testing.T) {
	broken := partial(t)
	if err := os.WriteFile(filepath.Join(broken, "pv.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(t.TempDir(), "typo"), t.TempDir(), partial(t, "pv"), broken} {
		if code, out, errb := cli(t, "scan", "--from", d); code != exitIncomplete || out != "" || !strings.Contains(errb, "error:") {
			t.Errorf("%s: code %d, stdout %q, stderr %q", d, code, out, errb)
		}
	}
}

func TestMissingResourceIsNotEvidence(t *testing.T) {
	_, full, _ := cli(t, "scan", "--from", dump)
	for resource, rule := range map[string]string{"pvc": "stale-claimref", "nodes": "dangling-volumeattachment"} {
		if !strings.Contains(full, rule) {
			t.Fatalf("fixture does not trigger %s", rule)
		}
		d := partial(t, resource)
		code, out, _ := cli(t, "scan", "--from", d)
		findings, notChecked, _ := strings.Cut(out, "NOT CHECKED")
		if code != exitIncomplete || strings.Contains(findings, rule) || !strings.Contains(notChecked, rule) {
			t.Errorf("without %s: code %d\n%s", resource, code, out)
		}
		if code, _, _ := cli(t, "scan", "--from", d, "--allow-incomplete"); code != exitOK {
			t.Errorf("--allow-incomplete: code %d", code)
		}
	}
}

func TestJSON(t *testing.T) {
	type doc struct {
		Complete   bool     `json:"complete"`
		NotChecked []string `json:"not_checked"`
		Findings   []any    `json:"findings"`
	}
	read := func(args ...string) (d doc, code int) {
		code, out, _ := cli(t, args...)
		if err := json.Unmarshal([]byte(out), &d); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return d, code
	}
	if d, code := read("scan", "--from", dump, "-o", "json"); code != exitOK || !d.Complete || len(d.Findings) == 0 {
		t.Errorf("%d %+v", code, d)
	}
	if d, code := read("scan", "--from", partial(t, "events"), "-o", "json"); code != exitIncomplete || d.Complete || len(d.NotChecked) != 1 {
		t.Errorf("%d %+v", code, d)
	}
	// A healthy volume is still JSON.
	if d, code := read("explain", "pvc-6f708192-healthy", "--from", dump, "-o", "json"); code != exitOK || d.Findings == nil || len(d.Findings) != 0 {
		t.Errorf("%d %+v", code, d)
	}
}

func TestFailOn(t *testing.T) {
	if code, _, _ := cli(t, "scan", "--from", dump, "--fail-on", "critical"); code != exitFindings {
		t.Errorf("code %d", code)
	}
	if code, _, _ := cli(t, "scan", "--from", dump, "--fail-on", "critical", "--rule", "backup-finalizer"); code != exitOK {
		t.Errorf("code %d", code)
	}
}

func TestLiveCluster(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kubectl")
	stub := func(body string) {
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stub(`echo "error: You must be logged in" >&2; exit 1`)
	if code, out, errb := cli(t, "scan", "--kubectl", bin, "--fail-on", "critical"); code != exitIncomplete || out != "" || !strings.Contains(errb, "logged in") {
		t.Errorf("code %d, stdout %q, stderr %q", code, out, errb)
	}
	stub(`sleep 30`)
	if code, _, errb := cli(t, "scan", "--kubectl", bin, "--timeout", "200ms"); code != exitIncomplete || !strings.Contains(errb, "no answer within") {
		t.Errorf("code %d, stderr %q", code, errb)
	}
}
