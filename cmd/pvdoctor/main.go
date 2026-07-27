// Command pvdoctor diagnoses stuck PersistentVolumes and tells you the safe fix.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/vikozs/pvdoctor/internal/collect"
	"github.com/vikozs/pvdoctor/internal/model"
	"github.com/vikozs/pvdoctor/internal/output"
	"github.com/vikozs/pvdoctor/internal/rules"
)

var version = "0.1.0-dev"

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
  --no-color       Disable ANSI colour
  --fail-on <sev>  Exit 1 if a finding at or above this severity exists
                   (critical | warning | info). Useful in CI.

pvdoctor never writes to your cluster. It prints commands; you run them.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	switch cmd {
	case "scan":
		os.Exit(runScan(args, ""))
	case "explain":
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			fmt.Fprintln(os.Stderr, "explain requires a PV name")
			os.Exit(2)
		}
		os.Exit(runScan(args[1:], args[0]))
	case "rules":
		for _, r := range rules.All() {
			fmt.Printf("%-28s %s\n", r.ID(), r.Summary())
		}
	case "version", "--version", "-v":
		fmt.Println("pvdoctor " + version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
}

func runScan(args []string, only string) int {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	from := fs.String("from", "", "read offline dump from directory")
	kubectl := fs.String("kubectl", "", "kubectl/oc binary")
	kctx := fs.String("context", "", "kubeconfig context")
	ruleFilter := fs.String("rule", "", "comma-separated rule IDs")
	format := fs.String("o", "table", "output format: table|json")
	noColor := fs.Bool("no-color", false, "disable colour")
	failOn := fs.String("fail-on", "", "exit 1 on findings at/above this severity")
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	_ = fs.Parse(args)

	if *noColor || os.Getenv("NO_COLOR") != "" || *format == "json" {
		output.Color = false
	}

	var src collect.Source
	if *from != "" {
		src = collect.DirSource{Dir: *from}
	} else {
		src = &collect.KubectlSource{Bin: *kubectl, Context: *kctx}
	}

	warn := func(msg string) {
		if *format != "json" {
			fmt.Fprintln(os.Stderr, "warning: "+msg)
		}
	}

	st, err := collect.Collect(src, warn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: "+err.Error())
		return 1
	}

	filter := map[string]bool{}
	for _, r := range strings.Split(*ruleFilter, ",") {
		if r = strings.TrimSpace(r); r != "" {
			filter[r] = true
		}
	}

	ds := rules.Run(st, filter)

	if only != "" {
		want := strings.TrimPrefix(only, "pv/")
		var f []model.Diagnosis
		for _, d := range ds {
			if d.Object == "pv/"+want {
				f = append(f, d)
			}
		}
		if len(f) == 0 {
			fmt.Printf("No findings for pv/%s. Either it is healthy, or pvdoctor has no rule for its condition.\n", want)
			return 0
		}
		ds = f
	}

	switch *format {
	case "json":
		if err := output.JSON(os.Stdout, ds); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	default:
		if only != "" {
			output.Explain(os.Stdout, ds)
		} else {
			output.Table(os.Stdout, ds)
		}
	}

	if *failOn != "" {
		threshold := map[string]model.Severity{
			"info": model.SevInfo, "warning": model.SevWarning, "critical": model.SevCritical,
		}[strings.ToLower(*failOn)]
		for _, d := range ds {
			if d.Severity >= threshold {
				return 1
			}
		}
	}
	return 0
}
