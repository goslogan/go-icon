package gosrc

import (
	"os"
	"strings"
	"testing"
)

func TestModule(t *testing.T) {
	want := "module m\n\ngo " + goVersion + "\n\nrequire " + ModulePath + " v1.2.3\n"
	if got := modText("m", "v1.2.3", ""); string(got) != want {
		t.Errorf("got:\n%s", got)
	}
	if b, err := os.ReadFile("../../go.mod"); err != nil || !strings.Contains(string(b), "\ngo "+goVersion+"\n") {
		t.Error("goVersion is not the version in go.mod")
	}
	for file, want := range map[string]string{
		"dir/a.icn": "a", "a b.c.icn": "a-b-c", "+.icn": "program", "x.u1": "x",
	} {
		if got := moduleName(file); got != want {
			t.Errorf("moduleName(%q) = %q, not %q", file, got, want)
		}
	}
}
