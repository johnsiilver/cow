package cow_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestConsumerCannotConvertAccessRights(t *testing.T) {
	const dir = "testdata/permissions"
	src, err := os.ReadFile(dir + "/permissions.go")
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("go", "build", "-gcflags=-e", "./"+dir).CombinedOutput()
	if err == nil {
		t.Fatal("consumer compiled with forbidden conversions")
	}
	diagnostics := strings.Split(string(out), "\n")
	for i, line := range bytes.Split(src, []byte("\n")) {
		_, want, marked := strings.Cut(string(line), "// ERROR ")
		if !marked {
			continue
		}
		location := fmt.Sprintf("permissions.go:%d:", i+1)
		found := false
		for _, d := range diagnostics {
			if strings.Contains(d, location) && strings.Contains(d, want) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing %q diagnostic at %s\n%s", want, location, out)
		}
	}
}
