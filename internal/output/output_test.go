package output

import (
	"bytes"
	"strings"
	"testing"

	"github.com/vikozs/pvdoctor/internal/model"
)

func TestCleanAndAlignment(t *testing.T) {
	if got := Clean("a\x1b[2Jb\nč\u202e\xff"); got != `a\x1b[2Jb\x0ač\u202e\xff` {
		t.Errorf("%q", got)
	}
	Color = true
	defer func() { Color = false }()
	var b bytes.Buffer
	Table(&b, []model.Diagnosis{{Object: "a", Title: "T1", Severity: model.SevCritical}, {Object: "bbb", Title: "T2"}}, nil)
	plain := b.String()
	for _, code := range []string{"\x1b[1m", "\x1b[1;31m", "\x1b[36m", "\x1b[0m"} {
		plain = strings.ReplaceAll(plain, code, "")
	}
	l := strings.Split(plain, "\n")
	if i := strings.Index(l[0], "SUMMARY"); i != strings.Index(l[1], "T1") || i != strings.Index(l[2], "T2") {
		t.Errorf("columns do not line up:\n%s", plain)
	}
}
