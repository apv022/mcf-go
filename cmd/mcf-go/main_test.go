package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	mcf "github.com/apv022/mcf-go"
)

const spec = "../../testdata/spec/"

func call(t *testing.T, args ...string) (status int, stdout, stderr string) {
	t.Helper()
	var out, errors bytes.Buffer
	status = run(context.Background(), args, &out, &errors)
	return status, out.String(), errors.String()
}

func TestStatusAndOutput(t *testing.T) {
	required := filepath.Join(t.TempDir(), "required")
	if err := os.Mkdir(required, 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := "mcf: '1.1'\nkind: lesson\nid: p\ntitle: P\nlanguage: en\nentry: lesson.mcf\nextensions: {org.example.x: {required: true, data: null}}\n"
	lesson := "---\nid: l\ntitle: L\n---\n:::mcf-activity\ntype: notes\nid: a\n:::\nText\n:::mcf-end\n"
	for name, text := range map[string]string{"manifest.yaml": manifest, "lesson.mcf": lesson} {
		if err := os.WriteFile(filepath.Join(required, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range []struct {
		args           string
		status         int
		stdout, stderr string // parts of the output
	}{
		{"", 1, "", "Usage:"},
		{"help", 0, "Usage:", ""},
		{"validate -h", 0, "Usage:", ""},
		{"nonsense", 1, "", "unknown command"},
		{"validate", 1, "", "takes 1 argument(s), got 0"},
		{"validate a b", 1, "", "got 2"},
		{"validate --what a", 1, "", "what"},
		{"validate --format xml a", 1, "", "text or json"},
		{"validate missing", 1, "", "missing"},
		{"validate --format json missing", 1, "", `"error": `},
		{"validate @courses/minimal", 0, "Valid MCF 1.1 course: ", ""},
		{"validate @fixtures/archives/valid-lesson.mcf.zip", 0, "Valid MCF 1.1 lesson: ", ""},
		{"validate @fixtures/valid/1.0/minimal --expected-version 1.0", 0, "Valid MCF 1.0", ""},
		{"validate @courses/minimal --expected-version 1.0", 3, "", "manifest.yaml:1:6: error MCF_VERSION_UNSUPPORTED"},
		{"validate @fixtures/invalid/unsupported-version", 3, "", "MCF_VERSION_UNSUPPORTED"},
		{"validate @fixtures/invalid/duplicate-option", 2, "", "chapters/test/lessons/test.mcf:18:9: error MCF_QUESTION_DUPLICATE_OPTION_ID: "},
		{"validate @fixtures/archives/path-traversal.mcf.zip", 2, "", "MCF_PATH_TRAVERSAL"},
		{"validate " + required, 4, "", "MCF_EXTENSION_REQUIRED_UNSUPPORTED"},
		{"validate --supported-extension org.example.x " + required, 0, "Valid", ""},
		{"inspect @courses/feature-showcase", 0, "Questions: ", "MCF_EXTENSION_OPTIONAL_UNSUPPORTED"},
		{"inspect @courses/minimal --format json", 0, `"kind": "course"`, ""},
		{"compile @fixtures/invalid/missing-title", 2, "", "MCF_SCHEMA_INVALID"},
		{"compile @fixtures/invalid/missing-title --format json", 2, "", `"code":"MCF_SCHEMA_INVALID"`},
		{"compile @courses/minimal", 0, `"mcf": "1.1"`, ""},
		{"evaluate @courses/minimal nothing 1", 1, "", "no question"},
		{"export @courses/minimal", 1, "", "-o OUTPUT is required"},
		{"pack @courses/minimal -o x.zip", 1, "", ".mcf.zip"},
		{"unpack @courses/minimal -o x", 1, "", "is not an archive"},
		{"capabilities", 0, `"package_reader"`, ""},
		{"conformance @", 0, "total ", ""},
		{"conformance @ --format json", 0, `"failed": 0`, ""},
		{"version", 0, "mcf-go " + mcf.Version, ""},
		{"version --format json", 0, `"version": "` + mcf.Version + `"`, ""},
	} {
		status, stdout, stderr := call(t, strings.Fields(strings.ReplaceAll(test.args, "@", spec))...)
		if status != test.status || !strings.Contains(stdout, test.stdout) || !strings.Contains(stderr, test.stderr) || test.stderr == "" && stderr != "" {
			t.Errorf("%s: status %d\nstdout %.300s\nstderr %.300s", test.args, status, stdout, stderr)
		}
	}
}

// TestJSONReport fixes the shape that tools read.
func TestJSONReport(t *testing.T) {
	_, stdout, stderr := call(t, "validate", "--format", "json", spec+"fixtures/invalid/duplicate-option")
	var report struct {
		Valid       *bool
		Diagnostics []map[string]any
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil || stderr != "" {
		t.Fatal(err, stderr)
	}
	if report.Valid == nil || *report.Valid || len(report.Diagnostics) != 1 {
		t.Fatal(stdout)
	}
	got := report.Diagnostics[0]
	delete(got, "message")
	text, _ := json.Marshal(got)
	if string(text) != `{"code":"MCF_QUESTION_DUPLICATE_OPTION_ID","column":9,"file":"chapters/test/lessons/test.mcf","line":18,"object_id":"q1","severity":"error"}` {
		t.Error(string(text))
	}
	_, stdout, _ = call(t, "validate", "--format", "json", spec+"courses/minimal")
	if !strings.Contains(stdout, `"diagnostics": []`) {
		t.Errorf("no findings are not an empty list: %s", stdout)
	}
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	source := spec + "courses/feature-showcase"
	for _, step := range []struct {
		args   []string
		status int
		file   string // must exist afterwards
	}{
		{[]string{"compile", source, "-o", at("a.json")}, 0, "a.json"},
		{[]string{"compile", source, "-o", at("a.json")}, 1, "a.json"}, // never overwrites
		{[]string{"pack", source, "-o", at("a.mcf.zip")}, 0, "a.mcf.zip"},
		{[]string{"unpack", at("a.mcf.zip"), "-o", at("unpacked")}, 0, "unpacked/manifest.yaml"},
		{[]string{"unpack", at("a.mcf.zip"), "-o", at("unpacked")}, 1, ""},
		{[]string{"pack", at("unpacked"), "-o", at("b.mcf.zip")}, 0, "b.mcf.zip"},
		{[]string{"compile", at("b.mcf.zip"), "-o", at("b.json")}, 0, "b.json"},
		{[]string{"export", source, "-o", at("page.html")}, 0, "page.html"},
		{[]string{"export", source, "-o", at("site")}, 0, "site/index.html"},
		{[]string{"pack", spec + "fixtures/invalid/missing-title", "-o", at("bad.mcf.zip")}, 2, ""},
		{[]string{"unpack", spec + "fixtures/archives/path-traversal.mcf.zip", "-o", at("evil")}, 2, ""},
	} {
		status, _, stderr := call(t, step.args...)
		if status != step.status {
			t.Fatalf("%v: status %d: %s", step.args, status, stderr)
		}
		if _, err := os.Stat(at(step.file)); err != nil {
			t.Error(err)
		}
	}
	candidate := "../../testdata/spec-1.2/fixtures/1.2/downlevel/input"
	for want, args := range map[int][]string{0: {"downlevel", candidate, "-o", at("old"), "--draw"}, 1: {"downlevel", source, "-o", at("never")}} {
		if status, _, stderr := call(t, args...); status != want {
			t.Errorf("%v: status %d: %s", args, status, stderr)
		}
	}
	if status, _, stderr := call(t, "validate", at("old"), "--expected-version", "1.1"); status != 0 {
		t.Errorf("the 1.1 form is refused: %s", stderr)
	}
	for _, name := range []string{"bad.mcf.zip", "evil", "never"} {
		if _, err := os.Stat(at(name)); err == nil {
			t.Errorf("%s was written for a refused package", name)
		}
	}
	for _, pair := range [][2]string{{"a.json", "b.json"}, {"a.mcf.zip", "b.mcf.zip"}} {
		a, _ := os.ReadFile(at(pair[0]))
		b, _ := os.ReadFile(at(pair[1]))
		if len(a) == 0 || !bytes.Equal(a, b) {
			t.Errorf("%v differ", pair)
		}
	}
}

func TestEvaluate(t *testing.T) {
	for _, test := range []struct {
		args, want string
		status     int
	}{
		{spec + "fixtures/valid/question-bank|two-plus-two|4", `"complete": true`, 0},
		{spec + "fixtures/valid/question-bank|two-plus-two|null", `"complete": false`, 0},
		{spec + "fixtures/valid/question-bank|two-plus-two|four", "", 1},
		{spec + "fixtures/valid/question-bank|two-plus-two|[1]", "", 1},
	} {
		status, stdout, stderr := call(t, append([]string{"evaluate"}, strings.Split(test.args, "|")...)...)
		if status != test.status || !strings.Contains(stdout, test.want) {
			t.Errorf("%s: status %d, %s%s", test.args, status, stdout, stderr)
		}
	}
}
