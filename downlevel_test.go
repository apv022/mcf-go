package mcf

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
)

// The edges of section 36.1 that the corpus does not have.
func TestDownlevelEdges(t *testing.T) {
	fence := func(kind, text string) string { return "```mcf-" + kind + "\n" + text + "\n```\n" }
	files := fstest.MapFS{
		"manifest.yaml": {Data: []byte("mcf: \"1.2-rc.1\"\nkind: lesson\nid: org.example.x\ntitle: T\nlanguage: en\nentry: lesson.mcf\n")},
		"lesson.mcf": {Data: []byte("---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: practice\nid: a\n:::\n" + strings.Join([]string{
			"- item\n\n  ~~~mcf-question\n  id: x\n  ~~~\n",
			"```mcf-other\ncode\n```\n",
			fence("question", `{id: q, type: code, language: c, prompt: "Read:\n\n`+"```"+`text\nopen", solution: " ", tests: [{input: "", expected: " a"}]}`),
			fence("steps", `{id: s, title: T, extensions: {org.example.one: {required: false, data: 1}}, steps: [{id: a, content: ":::\n\n~~~\n:::"}]}`),
		}, "\n") + ":::mcf-end\n")},
	}
	ctx := context.Background()
	result, err := Parse(ctx, OpenFS(files, "test"), Options{})
	if err != nil || !result.Valid {
		t.Fatal(err, result.Diagnostics)
	}
	down, err := Downlevel(ctx, result.Package, files, DownlevelOptions{})
	if err != nil {
		t.Fatal(err)
	}
	text := string(down.Files["lesson.mcf"])
	for _, want := range []string{"\n  ~~~text\n", "\n```text\ncode\n```\n", "\n&#58;::\n\n~~~\n:::\n~~~\n", "- input (empty); expected `  a `", "  open\n  ```\n\n  *Language:* c\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in\n%s", want, text)
		}
	}
	if strings.Contains(text, "Solution") {
		t.Error("a blank solution is not left out")
	}
	if lost := down.Report[len(down.Report)-1].Lost; !strings.Contains(lost, "org.example.one") {
		t.Errorf("the report does not name the extension: %q", lost)
	}
}
