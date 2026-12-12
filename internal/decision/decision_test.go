package decision

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestLeanDecisions(t *testing.T) {
	fixture, err := os.ReadFile("testdata/lean.tsv")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(fixture)), "\n")
	if len(lines) != 32 {
		t.Fatalf("got %d vectors, want 32", len(lines))
	}
	for _, line := range lines {
		fields := strings.Split(line, "\t")
		switch fields[0] {
		case "C":
			if got := Classify(fields[1], fields[2], fields[3]); got != fields[4] {
				t.Errorf("%s: got %s", line, got)
			}
		case "R":
			if got := strconv.FormatBool(Reusable(fields[1] == "true", fields[2] == "true", fields[3] == "true")); got != fields[4] {
				t.Errorf("%s: got %s", line, got)
			}
		default:
			t.Fatalf("unexpected fixture row: %q", line)
		}
	}
}

func TestUnknownEvidenceDoesNotVerify(t *testing.T) {
	for _, evidence := range [][3]string{
		{"unexpected", "matched", "trusted"},
		{"valid", "unexpected", "trusted"},
		{"valid", "matched", "unexpected"},
	} {
		if got := Classify(evidence[0], evidence[1], evidence[2]); got != "indeterminate" {
			t.Errorf("%v: got %s", evidence, got)
		}
	}
}
