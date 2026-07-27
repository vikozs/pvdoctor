package output

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/vikozs/pvdoctor/internal/model"
)

// ANSI colours, disabled when not a terminal or when --no-color is set.
var Color = true

func c(code, s string) string {
	if !Color {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}

func sevColor(s model.Severity) string {
	switch s {
	case model.SevCritical:
		return c("1;31", s.String())
	case model.SevWarning:
		return c("1;33", s.String())
	default:
		return c("36", s.String())
	}
}

func dangerColor(d model.Danger) string {
	switch d {
	case model.Destructive:
		return c("1;41", " DESTRUCTIVE ")
	case model.Caution:
		return c("1;33", "caution")
	default:
		return c("32", "safe")
	}
}

// Table prints one line per diagnosis.
func Table(w io.Writer, ds []model.Diagnosis) {
	if len(ds) == 0 {
		fmt.Fprintln(w, c("32", "No stuck volumes found."))
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, c("1", "SEVERITY\tOBJECT\tRULE\tSUMMARY"))
	for _, d := range ds {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", sevColor(d.Severity), d.Object, d.Rule, d.Title)
	}
	tw.Flush()
	fmt.Fprintf(w, "\n%d finding(s). Run %s for the full diagnosis.\n",
		len(ds), c("1", "pvdoctor explain <pv>"))
}

// Explain prints the full diagnosis for one or more findings.
func Explain(w io.Writer, ds []model.Diagnosis) {
	for i, d := range ds {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%s  %s\n", sevColor(d.Severity), c("1", d.Title))
		fmt.Fprintf(w, "%s  rule=%s\n\n", d.Object, d.Rule)

		fmt.Fprintln(w, c("1", "WHY"))
		fmt.Fprintln(w, indent(wrap(d.Cause, 76), "  "))

		if len(d.Evidence) > 0 {
			fmt.Fprintln(w, "\n"+c("1", "EVIDENCE"))
			for _, e := range d.Evidence {
				fmt.Fprintln(w, "  - "+wrapCont(e, 74, "    "))
			}
		}

		if len(d.Remediation) > 0 {
			fmt.Fprintln(w, "\n"+c("1", "FIX"))
			for n, s := range d.Remediation {
				fmt.Fprintf(w, "  %d. [%s]\n", n+1, dangerColor(s.Danger))
				if s.Cmd != "" {
					fmt.Fprintf(w, "     %s\n", c("36", s.Cmd))
				}
				if s.Note != "" {
					fmt.Fprintln(w, "     "+wrapCont(s.Note, 70, "     "))
				}
			}
		}

		if d.AntiFix != "" {
			fmt.Fprintln(w, "\n"+c("1;31", "DO NOT"))
			for _, para := range strings.Split(d.AntiFix, "\n\n") {
				fmt.Fprintln(w, "  "+wrapCont(para, 74, "  "))
			}
		}
		if d.DocsRef != "" {
			fmt.Fprintf(w, "\n%s %s\n", c("2", "more:"), d.DocsRef)
		}
	}
}

// JSON prints machine-readable output for CI and monitoring.
func JSON(w io.Writer, ds []model.Diagnosis) error {
	if ds == nil {
		ds = []model.Diagnosis{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(map[string]any{
		"findings": ds,
		"summary": map[string]int{
			"total":    len(ds),
			"critical": count(ds, model.SevCritical),
			"warning":  count(ds, model.SevWarning),
			"info":     count(ds, model.SevInfo),
		},
	})
}

func count(ds []model.Diagnosis, s model.Severity) int {
	n := 0
	for _, d := range ds {
		if d.Severity == s {
			n++
		}
	}
	return n
}

func wrap(s string, width int) string { return wrapCont(s, width, "") }

func wrapCont(s string, width int, cont string) string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return ""
	}
	var b strings.Builder
	line := words[0]
	for _, w := range words[1:] {
		if len(line)+1+len(w) > width {
			b.WriteString(line + "\n" + cont)
			line = w
			continue
		}
		line += " " + w
	}
	b.WriteString(line)
	return b.String()
}

func indent(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}
