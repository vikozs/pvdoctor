// Command pvdoctor diagnoses stuck PersistentVolumes and tells you the safe fix.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"sort"
	"strings"

	"github.com/vikozs/pvdoctor/internal/collect"
	"github.com/vikozs/pvdoctor/internal/model"
	"github.com/vikozs/pvdoctor/internal/output"
	"github.com/vikozs/pvdoctor/internal/rules"
)

// version is set by the release build.
var version = ""

const usage = `pvdoctor - diagnose stuck PersistentVolumes, safely.

USAGE
  pvdoctor scan [flags]              Find and rank stuck volumes
  pvdoctor explain <pv-name> [flags] Full diagnosis for one volume
  pvdoctor rules                     List diagnostic rules
  pvdoctor version

FLAGS
  --from <dir>     Read an offline dump instead of a live cluster
  --kubectl <bin>  CLI to use (default: kubectl, then oc)
  --context <ctx>  kubeconfig context
  --rule <id,...>  Only run these rules
  -o <format>      table | json  (default table)
  --timeout <dur>  Limit for each kubectl call (default 2m)
  --no-color       Disable ANSI colour
  --fail-on <sev>  Exit 1 if a finding at or above this severity exists
                   (critical | warning | info). Useful in CI.
  --allow-incomplete  Exit 0 even if some resources could not be read

EXIT CODES
  0 done   1 --fail-on reached   2 bad command line   3 failed or incomplete

pvdoctor never writes to your cluster. It prints commands; you run them.
`

const (
	exitOK         = 0
	exitFindings   = 1
	exitUsage      = 2
	exitIncomplete = 3
)

func main() {
	if fi, err := os.Stdout.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 || os.Getenv("NO_COLOR") != "" {
		output.Color = false
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	switch cmd := args[0]; cmd {
	case "scan":
		return scan(args[1:], "", stdout, stderr)
	case "explain":
		if len(args) < 2 || strings.HasPrefix(args[1], "-") {
			return bad(stderr, "explain requires a PV name")
		}
		return scan(args[2:], strings.TrimPrefix(args[1], "pv/"), stdout, stderr)
	case "rules":
		for _, r := range rules.All() {
			fmt.Fprintf(stdout, "%-28s %s\n", r.ID(), r.Summary())
		}
		return exitOK
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, "pvdoctor "+buildVersion())
		return exitOK
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return exitOK
	default:
		return bad(stderr, "unknown command %q", cmd)
	}
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "dev"
}

func bad(stderr io.Writer, format string, a ...any) int {
	fmt.Fprintf(stderr, "error: "+format+"\nRun 'pvdoctor help' for usage.\n", a...)
	return exitUsage
}

// scan diagnoses every volume, or only the one named in pvName.
func scan(args []string, pvName string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	from := fs.String("from", "", "")
	kubectl := fs.String("kubectl", "", "")
	kctx := fs.String("context", "", "")
	ruleFilter := fs.String("rule", "", "")
	format := fs.String("o", "table", "")
	timeout := fs.Duration("timeout", collect.DefaultTimeout, "")
	noColor := fs.Bool("no-color", false, "")
	failOn := fs.String("fail-on", "", "")
	allowIncomplete := fs.Bool("allow-incomplete", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return exitOK
		}
		return bad(stderr, "%v", err)
	}

	// Validate everything before touching the cluster. A mistyped option must
	// not quietly turn a gate off.
	if fs.NArg() > 0 {
		return bad(stderr, "unexpected argument %q", fs.Arg(0))
	}
	if *format != "table" && *format != "json" {
		return bad(stderr, "unknown format %q (table, json)", *format)
	}
	if *timeout <= 0 {
		return bad(stderr, "--timeout must be positive")
	}
	threshold, gate := map[string]model.Severity{
		"info": model.SevInfo, "warning": model.SevWarning, "critical": model.SevCritical,
	}[strings.ToLower(*failOn)]
	if *failOn != "" && !gate {
		return bad(stderr, "unknown severity %q for --fail-on (critical, warning, info)", *failOn)
	}
	known := map[string]bool{}
	for _, r := range rules.All() {
		known[r.ID()] = true
	}
	filter := map[string]bool{}
	for _, id := range strings.Split(*ruleFilter, ",") {
		if id = strings.TrimSpace(id); id == "" {
			continue
		}
		if !known[id] {
			return bad(stderr, "unknown rule %q (see 'pvdoctor rules')", id)
		}
		filter[id] = true
	}

	if *noColor {
		output.Color = false
	}
	var src collect.Source = &collect.KubectlSource{Bin: *kubectl, Context: *kctx, Timeout: *timeout}
	if *from != "" {
		src = collect.DirSource{Dir: *from}
	}
	st, err := collect.Collect(src, func(msg string) { fmt.Fprintln(stderr, "warning: "+output.Clean(msg)) })
	if err != nil {
		fmt.Fprintln(stderr, "error: "+output.Clean(err.Error()))
		return exitIncomplete
	}
	var incomplete []string
	for _, why := range st.Missing {
		incomplete = append(incomplete, why)
	}
	sort.Strings(incomplete)

	ds := rules.Run(st, filter)
	if pvName != "" {
		if _, ok := st.PV(pvName); !ok {
			fmt.Fprintf(stderr, "error: there is no PersistentVolume %q\n", pvName)
			return exitUsage
		}
		var own []model.Diagnosis
		for _, d := range ds {
			if d.Object == "pv/"+pvName {
				own = append(own, d)
			}
		}
		ds = own
	}

	switch {
	case *format == "json":
		if err := output.JSON(stdout, ds, incomplete); err != nil {
			fmt.Fprintln(stderr, "error: "+err.Error())
			return exitIncomplete
		}
	case pvName != "" && len(ds) == 0:
		fmt.Fprintf(stdout, "No findings for pv/%s. Either it is healthy, or pvdoctor has no rule for its condition.\n", output.Clean(pvName))
		output.NotChecked(stdout, incomplete)
	case pvName != "":
		output.Explain(stdout, ds, incomplete)
	default:
		output.Table(stdout, ds, incomplete)
	}

	if gate {
		for _, d := range ds {
			if d.Severity >= threshold {
				return exitFindings
			}
		}
	}
	if len(incomplete) > 0 && !*allowIncomplete {
		return exitIncomplete
	}
	return exitOK
}
