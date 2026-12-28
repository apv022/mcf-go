package mcf

import (
	"context"
	"io/fs"
	"os"
	"testing"
)

const candidateCorpus = "testdata/spec-1.2"

func runCandidate(t *testing.T, spec fs.FS) *ConformanceReport {
	t.Helper()
	report, err := ConformanceCandidate(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range report.Cases {
		if c.Problem != "" {
			t.Errorf("%s: %s %s: %s", c.File, c.Group, c.Name, c.Problem)
		}
	}
	t.Logf("%d passed, %d failed", report.Passed, report.Failed)
	return report
}

func TestConformanceCandidate(t *testing.T) {
	runCandidate(t, os.DirFS(candidateCorpus))
}
