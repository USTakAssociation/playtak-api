package jsonsuite_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var testFunc = regexp.MustCompile(`(?m)^func (Test\w+)\(`)

func testNames(t *testing.T, glob string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(glob)
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files match %s: %v", glob, err)
	}
	names := map[string]bool{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range testFunc.FindAllStringSubmatch(string(data), -1) {
			names[m[1]] = true
		}
	}
	return names
}

// TestMappingCoversTextSuite keeps MAPPING.md one-to-one with ../suite:
// every text test has a row, and every JSON test a row names exists.
func TestMappingCoversTextSuite(t *testing.T) {
	data, err := os.ReadFile("MAPPING.md")
	if err != nil {
		t.Fatal(err)
	}
	mapped := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "## JSON only") {
			break
		}
		cells := strings.Split(line, "|")
		if len(cells) < 4 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "Test") {
			continue
		}
		mapped[strings.TrimSpace(cells[1])] = strings.TrimSpace(cells[2])
	}
	ours := testNames(t, "*_test.go")
	for name := range testNames(t, "../suite/*_test.go") {
		json, ok := mapped[name]
		switch {
		case !ok:
			t.Errorf("%s is not in MAPPING.md", name)
		case strings.HasPrefix(json, "none: "):
		case !ours[json]:
			t.Errorf("MAPPING.md maps %s to %s, which doesn't exist", name, json)
		}
	}
}
