package mcf

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// The fuzz targets run their seeds as ordinary tests. To search further:
//
//	go test -run XXX -fuzz FuzzLesson -fuzztime 1m .

// FuzzLesson checks that any lesson file is either refused with a reason or can
// be written, read back and exported safely.
func FuzzLesson(f *testing.F) {
	names, _ := filepath.Glob("testdata/cases/*.txt")
	for _, name := range names {
		files, _ := loadCase(f, name)
		for path, file := range files {
			if strings.HasSuffix(path, ".mcf") {
				f.Add(file.Data, strings.Contains(name, "/v10-"))
			}
		}
	}
	f.Fuzz(func(t *testing.T, lesson []byte, legacy bool) {
		files := fstest.MapFS{
			manifestFile: {Data: []byte(caseManifest + "assets: [{id: a, source: a.png}, {id: v, source: v.mp4}]\nrubrics: [{id: r, title: R, criteria: [{id: c, description: C, levels: [{id: x, description: X, points: 1}, {id: y, description: Y, points: 0}]}]}]\n")},
			"lesson.mcf": {Data: lesson}, "a.png": {}, "v.mp4": {}, "a.txt": {},
		}
		if legacy {
			files = fstest.MapFS{
				manifestFile:                 {Data: []byte("mcf: '1.0'\nid: p\ntitle: P\nlanguage: en\nchapters: [{source: chapters/c}]\n")},
				"chapters/c/chapter.yaml":    {Data: []byte("id: c\ntitle: C\nlessons: [lessons/a.mcf]\n")},
				"chapters/c/lessons/a.mcf":   {Data: lesson},
				"chapters/c/lessons/a.txt":   {},
				"chapters/c/lessons/a b.png": {},
			}
		}
		src := OpenFS(files, "fuzz")
		result := mustParse(t, src, Options{})
		checkDiagnostics(t, result, files)
		if !result.Valid {
			return
		}
		checkRoundTrip(t, files, result.Package)
		var page bytes.Buffer
		if _, err := Export(context.Background(), result.Package, files, &page); err != nil {
			t.Fatal(err)
		}
		checkSafeHTML(t, withoutScripts(page.String()))
	})
}

// FuzzManifest does the same for the YAML files of a package.
func FuzzManifest(f *testing.F) {
	names, _ := filepath.Glob("testdata/cases/*.txt")
	for _, name := range names {
		files, _ := loadCase(f, name)
		other := files["bank.yaml"]
		if other == nil {
			other = files["chapters/one/chapter.yaml"]
		}
		if other == nil {
			other = &fstest.MapFile{}
		}
		f.Add(files[manifestFile].Data, other.Data)
	}
	f.Fuzz(func(t *testing.T, manifest, other []byte) {
		lesson := &fstest.MapFile{Data: []byte(lessonEntries[1].data)}
		files := fstest.MapFS{
			manifestFile: {Data: manifest}, "bank.yaml": {Data: other}, "chapters/one/chapter.yaml": {Data: other},
			"lesson.mcf": lesson, "chapters/one/lessons/a.mcf": lesson, "chapters/one/lessons/b.mcf": {Data: []byte(strings.Replace(lessonEntries[1].data, "id: lesson", "id: b", 1))},
			"assets/a.png": {}, "a.svg": {},
		}
		result := mustParse(t, OpenFS(files, "fuzz"), Options{})
		checkDiagnostics(t, result, files)
		if result.Valid {
			checkRoundTrip(t, files, result.Package)
		}
	})
}

// checkDiagnostics looks at what every finding must satisfy.
func checkDiagnostics(t *testing.T, result *Result, files fstest.MapFS) {
	t.Helper()
	if result.Valid == slices.ContainsFunc(result.Diagnostics, func(d Diagnostic) bool { return d.Severity == SeverityError }) {
		t.Fatalf("valid = %v with %v", result.Valid, result.Diagnostics)
	}
	for _, d := range result.Diagnostics {
		lines := 1
		if file := files[d.File]; file != nil {
			lines += bytes.Count(file.Data, []byte("\n")) + bytes.Count(file.Data, []byte("\r")) // YAML also ends lines at a lone CR
		}
		if !strings.HasPrefix(d.Code, "MCF_") || d.Message == "" || d.File == "" || d.Line < 0 || d.Line > lines || !utf8.ValidString(d.Message) {
			t.Fatalf("malformed finding in %d lines: %+v", lines, d)
		}
	}
}

// FuzzYAML checks the decoder, the writer, and that tidying tabs changes
// nothing that the library reads by itself.
func FuzzYAML(f *testing.F) {
	for _, seed := range []string{"a: 1\n", "a: |2-\n   b\n\tc\n", "- [a, {b: 'c'}]\n- \"\\u2028\"\n", "a: >+\n  b\n\n\t\n c: d", "? a\n: b\n", "a: 0x10\nb: 1e3\nc: ~\n", "a: \"x\n\t# y\n  z\"\n", "- |\n\t\n"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, source string) {
		profile := yamlProfile{maxDepth: 64, maxNodes: 10_000}
		n, problem := parseYAML(source, 1, profile)
		if problem != nil {
			if problem.message == "" || problem.line < 1 || problem.line > strings.Count(source, "\n")+strings.Count(source, "\r")+1 {
				t.Fatalf("problem %+v", problem)
			}
			return
		}
		if reason := roundTrip(n); reason != "" {
			t.Fatal(reason)
		}
	})
}

// FuzzArchive compares the archive reader with archive/zip: what it accepts,
// the standard library must read as the same files.
func FuzzArchive(f *testing.F) {
	f.Add(buildZip(f, lessonEntries...))
	f.Add(buildZip(f, zipEntry{name: "a/"}, zipEntry{name: "a/b", data: strings.Repeat("x", 100)}, zipEntry{name: "é", data: "1", change: func(h *zip.FileHeader) { h.Method = zip.Store }}))
	f.Add(withZip64(f, buildZip(f, lessonEntries...), nil))
	names, _ := filepath.Glob(corpus + "/fixtures/archives/*.zip")
	for _, name := range names {
		if data, err := os.ReadFile(name); err == nil && len(data) < 10_000 {
			f.Add(data)
		}
	}
	limits := Limits{ArchiveEntries: 50, EntryBytes: 1 << 20, TotalBytes: 4 << 20}
	f.Fuzz(func(t *testing.T, data []byte) {
		files, err := OpenZip(bytes.NewReader(data), int64(len(data)), "fuzz").FS(context.Background(), limits)
		if err != nil {
			var refused *ArchiveError
			if !errors.As(err, &refused) || len(refused.Diagnostics) == 0 {
				t.Fatal(err)
			}
			return
		}
		mine := map[string]string{}
		err = fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			if pathProblem(name) != "" {
				t.Errorf("unsafe name %q", name)
			}
			content, err := fs.ReadFile(files, name)
			mine[name] = string(content)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		standard, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatalf("archive/zip refuses it: %v", err)
		}
		theirs := map[string]string{}
		for _, entry := range standard.File {
			if entry.FileInfo().IsDir() {
				continue
			}
			r, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			content, err := io.ReadAll(r)
			if err != nil {
				t.Fatalf("archive/zip cannot read %q: %v", entry.Name, err)
			}
			theirs[entry.Name] = string(content)
		}
		if !maps.Equal(mine, theirs) {
			t.Fatalf("read %q, archive/zip reads %q", mine, theirs)
		}
	})
}

// FuzzEvaluate checks that no answer can earn more than there is or break the
// result.
func FuzzEvaluate(f *testing.F) {
	data, err := os.ReadFile("testdata/evaluation.json")
	if err != nil {
		f.Fatal(err)
	}
	var groups []struct {
		Question Question
		Cases    []evaluationCase
	}
	if err := json.Unmarshal(data, &groups); err != nil {
		f.Fatal(err)
	}
	for i, group := range groups {
		for _, c := range group.Cases {
			f.Add(uint8(i), []byte(c.Response))
		}
	}
	f.Add(uint8(7), []byte(`{"value":"1e308","unit":"m"}`))
	f.Fuzz(func(t *testing.T, which uint8, response []byte) {
		q := &groups[int(which)%len(groups)].Question
		got, err := Evaluate(q, response)
		if err != nil {
			return
		}
		if _, err := json.Marshal(got); err != nil {
			t.Fatal(err)
		}
		if got.Earned != nil && (math.IsNaN(*got.Earned) || *got.Earned < 0 || *got.Earned > q.Points) {
			t.Fatalf("earned %v of %v", *got.Earned, q.Points)
		}
		if got.Correct != nil && *got.Correct != (*got.Earned == q.Points) || got.Correct == nil && got.Mode == EvaluationAutomatic && *got.Earned != 0 {
			t.Fatalf("inconsistent: %s", toJSON(t, got))
		}
		if len(bytes.Trim(response, " \t\r\n")) > 0 && !json.Valid(response) {
			t.Fatalf("malformed JSON %q was accepted", response)
		}
	})
}

// FuzzFigure draws and converts whatever figure is accepted.
func FuzzFigure(f *testing.F) {
	run := &candidateRun{conformanceRun: conformanceRun{ctx: f.Context(), spec: os.DirFS(candidateCorpus)}}
	for _, file := range []string{"figure-cases.yaml", "mark-cases.yaml", "model-cases.json"} {
		cases, err := run.load("conformance/1.2/" + file)
		if err != nil {
			f.Fatal(err)
		}
		for _, c := range cases.get("cases").list() {
			if figure := c.get("figure"); figure != nil {
				f.Add(string(figure.json()))
			}
		}
	}
	f.Fuzz(func(t *testing.T, figure string) {
		if strings.Contains(figure, "```") {
			return
		}
		files := fstest.MapFS{
			"manifest.yaml": {Data: []byte("mcf: 1.2-rc.1\nkind: lesson\nid: a.b.c\ntitle: T\nlanguage: en\nversion: 1.0.0\nentry: l.mcf\n")},
			"l.mcf":         {Data: []byte("---\nid: l\ntitle: T\n---\n:::mcf-activity\ntype: notes\nid: n\n:::\n````mcf-figure\n" + figure + "\n````\n:::mcf-end\n")},
		}
		src := OpenFS(files, "test")
		defer src.Close()
		result, err := Parse(t.Context(), src, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if !result.Valid {
			return
		}
		for _, lesson := range result.Package.AllLessons() {
			figures, err := lesson.Figures()
			if err != nil {
				t.Fatal(err)
			}
			for id, figure := range figures {
				if svg := figure.SVG(); svg != nil {
					checkSVG(t, id, svg)
				}
			}
		}
		if _, err := Downlevel(t.Context(), result.Package, files, DownlevelOptions{}); err != nil {
			t.Fatal(err)
		}
		checkExport(t, result.Package, src)
	})
}

// FuzzRender checks the sanitizer with an independent HTML parser, and that
// mathematics is never changed.
func FuzzRender(f *testing.F) {
	for _, seed := range []string{
		"$a$ `$b$` $$c$$ \\$d\\$", "[a](javascript:x) ![b](c \"d\") @[video](e)", "<a href=javascript:x onclick=y>z</a><svg><script>1</script></svg>",
		"|a|b|\n|-|-|\n|$|$|c|", "```js\n$x$\n```\n<!-- $y$ -->", "<style><img src=x onerror=alert(1)></style>", "[a]: <b> 'c'\n[a] ![a]", "<https://a.b/?c&d> <mailto:e@f>",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, source string) {
		if !utf8.ValidString(source) {
			return // source files are checked before
		}
		if protected := protectMath(source); protected.restore(protected.text) != source {
			t.Fatalf("mathematics changed: %q", protected.restore(protected.text))
		}
		checkSafeHTML(t, Render(source, RenderOptions{}))
	})
}

// checkSafeHTML parses markup and fails on anything that could run or load.
func checkSafeHTML(t *testing.T, markup string) {
	t.Helper()
	tokens := html.NewTokenizer(strings.NewReader(markup))
	for tokens.Next() != html.ErrorToken {
		token := tokens.Token()
		if token.Type != html.StartTagToken && token.Type != html.SelfClosingTagToken {
			continue
		}
		switch token.Data {
		case "script", "style", "iframe", "object", "embed", "svg", "math", "base", "form":
			t.Fatalf("element <%s> in %q", token.Data, clip(markup))
		}
		for _, attribute := range token.Attr {
			value := strings.ToLower(strings.TrimSpace(attribute.Val))
			if strings.HasPrefix(attribute.Key, "on") || attribute.Key == "srcdoc" {
				t.Fatalf("attribute %s in %q", attribute.Key, clip(markup))
			}
			if attribute.Key != "href" && attribute.Key != "src" && attribute.Key != "poster" && attribute.Key != "action" {
				continue
			}
			switch s := scheme(value); {
			case s == "" && !strings.HasPrefix(value, "//"), attribute.Key == "href" && (s == "http" || s == "https" || s == "mailto"), passiveData.MatchString(attribute.Val):
			default:
				t.Fatalf("%s=%q", attribute.Key, attribute.Val)
			}
		}
	}
}
