package mcf

import (
	"context"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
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

// Only the ID of the question itself has a code of its own, and a wrong one
// hides no other fault of shape (section 37.1).
func TestCandidateQuestionCodes(t *testing.T) {
	for question, want := range map[string]string{
		`{id: q, type: multiple_choice, prompt: P, options: [{id: A 1, text: a}, {id: b, text: b}], answer: b}`: "MCF_QUESTION_FIELDS_INVALID",
		`{id: Q 1, type: matrix, prompt: P, answer: [[1, 2], [3]]}`:                                             "MCF_ID_INVALID MCF_QUESTION_FIELDS_INVALID",
		`{id: q, prompt: P, figure: F 1}`:                                                                       "MCF_QUESTION_FIELDS_INVALID",
	} {
		files := fstest.MapFS{
			"manifest.yaml": {Data: []byte("mcf: \"1.2-rc.1\"\nkind: lesson\nid: org.example.x\ntitle: T\nlanguage: en\nentry: lesson.mcf\n")},
			"lesson.mcf":    {Data: []byte("---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: practice\nid: a\n:::\n```mcf-question\n" + question + "\n```\n:::mcf-end\n")},
		}
		result, err := Parse(context.Background(), OpenFS(files, "test"), Options{})
		if err != nil {
			t.Fatal(err)
		}
		var codes []string
		for _, d := range result.Diagnostics {
			codes = append(codes, d.Code)
		}
		slices.Sort(codes)
		if got := strings.Join(slices.Compact(codes), " "); got != want {
			t.Errorf("%s: %s, want %s", question, got, want)
		}
	}
}
