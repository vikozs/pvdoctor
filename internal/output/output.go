package output

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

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
		return "1;31"
	case model.SevWarning:
		return "1;33"
	default:
		return "36"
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

// Clean makes text from the cluster safe to print: control and other invisible characters become visible escapes, so a
// crafted name can neither move the cursor nor hide a line.
func Clean(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case unicode.IsPrint(r):
			b.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
		i += n
	}
	return b.String()
}

// Table prints one line per diagnosis. incomplete lists what could not be read;
// when it is not empty the scan is never described as clean.
func Table(w io.Writer, ds []model.Diagnosis, incomplete []string) {
	if len(ds) == 0 {
		none(w, incomplete)
		return
	}
	rows := [][]string{{"SEVERITY", "OBJECT", "RULE", "SUMMARY"}}
	for _, d := range ds {
		rows = append(rows, []string{d.Severity.String(), Clean(d.Object), d.Rule, Clean(d.Title)})
	}
	width := make([]int, 4)
	for _, r := range rows {
		for i, cell := range r {
			width[i] = max(width[i], utf8.RuneCountInString(cell))
		}
	}
	for n, r := range rows {
		for i, cell := range r {
			// Pad first, colour second: escape codes must not count as width.
			text := cell
			if i < len(r)-1 {
				text += strings.Repeat(" ", width[i]-utf8.RuneCountInString(cell)+2)
			}
			switch {
			case n == 0:
				text = c("1", text)
			case i == 0:
				text = c(sevColor(ds[n-1].Severity), text)
			}
			fmt.Fprint(w, text)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "\n%d finding(s). Run %s for the full diagnosis.\n",
		len(ds), c("1", "pvdoctor explain <pv>"))
	NotChecked(w, incomplete)
}

func none(w io.Writer, incomplete []string) {
	if len(incomplete) == 0 {
		fmt.Fprintln(w, c("32", "No stuck volumes found."))
		return
	}
	fmt.Fprintln(w, c("1;33", "No stuck volumes found in what could be checked, but the scan is INCOMPLETE."))
	NotChecked(w, incomplete)
}

func NotChecked(w io.Writer, incomplete []string) {
	if len(incomplete) == 0 {
		return
	}
	fmt.Fprintln(w, "\n"+c("1;33", fmt.Sprintf("NOT CHECKED (%d)", len(incomplete))))
	for _, s := range incomplete {
		fmt.Fprintln(w, "  - "+Clean(s))
	}
}

// Explain prints the full diagnosis for one or more findings.
func Explain(w io.Writer, ds []model.Diagnosis, incomplete []string) {
	for i, d := range ds {
		if i > 0 {
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "%s  %s\n", c(sevColor(d.Severity), d.Severity.String()), c("1", Clean(d.Title)))
		fmt.Fprintf(w, "%s  rule=%s\n\n", Clean(d.Object), d.Rule)

		fmt.Fprintln(w, c("1", "WHY"))
		fmt.Fprintln(w, indent(wrap(Clean(d.Cause), 76), "  "))

		if len(d.Evidence) > 0 {
			fmt.Fprintln(w, "\n"+c("1", "EVIDENCE"))
			for _, e := range d.Evidence {
				fmt.Fprintln(w, "  - "+wrapCont(Clean(e), 74, "    "))
			}
		}

		if len(d.Remediation) > 0 {
			fmt.Fprintln(w, "\n"+c("1", "FIX"))
			for n, s := range d.Remediation {
				fmt.Fprintf(w, "  %d. [%s]\n", n+1, dangerColor(s.Danger))
				if s.Cmd != "" {
					fmt.Fprintf(w, "     %s\n", c("36", Clean(s.Cmd)))
				}
				if s.Note != "" {
					fmt.Fprintln(w, "     "+wrapCont(Clean(s.Note), 70, "     "))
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
	NotChecked(w, incomplete)
}

// JSON prints machine-readable output for CI and monitoring.
func JSON(w io.Writer, ds []model.Diagnosis, incomplete []string) error {
	if ds == nil {
		ds = []model.Diagnosis{}
	}
	if incomplete == nil {
		incomplete = []string{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(map[string]any{
		"findings":    ds,
		"complete":    len(incomplete) == 0,
		"not_checked": incomplete,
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
		if utf8.RuneCountInString(line)+1+utf8.RuneCountInString(w) > width {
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
