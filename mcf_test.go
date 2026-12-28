package mcf

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func toJSON(t testing.TB, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// specDirectory finds the mcf-spec checkout. It is required when MCF_SPEC is
// set, as in CI, and otherwise looked for next to this repository.
func specDirectory(t testing.TB) string {
	t.Helper()
	dir := os.Getenv("MCF_SPEC")
	if dir == "" {
		dir = "../mcf-spec"
		if _, err := os.Stat(dir); err != nil {
			t.Skip("no mcf-spec checkout; set MCF_SPEC to its path")
		}
	}
	return dir
}

func TestConformance(t *testing.T) {
	report, err := Conformance(context.Background(), os.DirFS(specDirectory(t)))
	if err != nil {
		t.Fatal(err)
	}
	for _, failure := range report.Failures {
		t.Error(failure)
	}
	if report.Passed < 144 {
		t.Errorf("only %d cases ran", report.Passed)
	}
	t.Logf("%d passed, %d failed", report.Passed, report.Failed)
}

// TestSpecPackages round-trips, packs and exports every valid package of the
// spec repository, and checks that the archive form means the same.
func TestSpecPackages(t *testing.T) {
	spec := specDirectory(t)
	var roots []string
	for _, pattern := range []string{"courses/*", "fixtures/valid/*", "fixtures/valid/1.0/*"} {
		found, _ := filepath.Glob(filepath.Join(spec, pattern, "manifest.yaml"))
		roots = append(roots, found...)
	}
	if len(roots) < 9 {
		t.Fatalf("found only %d packages", len(roots))
	}
	for _, manifest := range roots {
		root := filepath.Dir(manifest)
		t.Run(filepath.Base(root), func(t *testing.T) {
			src, err := OpenDir(root)
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			result := mustParse(t, src, Options{})
			if !result.Valid {
				if result.Diagnostics[0].Code == "MCF_VERSION_UNSUPPORTED" {
					t.Skip("the package is for a later version")
				}
				t.Fatal(result.Diagnostics)
			}
			checkRoundTrip(t, os.DirFS(root), result.Package)

			archive := packed(t, src)
			fromArchive := mustParse(t, archive, Options{})
			if !fromArchive.Valid {
				t.Fatal(fromArchive.Diagnostics)
			}
			if toJSON(t, fromArchive.Package) != toJSON(t, result.Package) {
				t.Error("the archive gives a different model")
			}
			checkExport(t, result.Package, archive)
		})
	}
}

func TestEmbeddedSchemas(t *testing.T) {
	if _, err := loadSchemas(); err != nil {
		t.Fatal(err)
	}
}

func TestCapabilitiesAreValid(t *testing.T) {
	n, problem := parseYAML(toJSON(t, Capabilities()), 1, yamlProfile{maxDepth: 10, maxNodes: 1000})
	if problem != nil {
		t.Fatal(problem)
	}
	var found []violation
	schemaFor("1.1/capabilities.schema.json").check(n, "", "invalid", &found)
	if len(found) > 0 {
		t.Error(found)
	}
}

func bankAndCourse(bankVersion, wanted string) (course, bank Source) {
	bank = OpenFS(fstest.MapFS{
		"manifest.yaml": {Data: []byte("mcf: '1.1'\nkind: question_bank\nid: org.example.b\nversion: '" + bankVersion + "'\ntitle: B\nlanguage: en\nentry: b.yaml\n")},
		"b.yaml":        {Data: []byte("id: b\ntitle: B\nquestions:\n  - {id: q, type: numeric, prompt: P, answer: 2, points: 3}\n")},
	}, "bank")
	course = OpenFS(fstest.MapFS{
		"manifest.yaml": {Data: []byte(caseManifest + "relationships: [{type: requires, package: org.example.b, version: '" + wanted + "'}]\n")},
		"lesson.mcf": {Data: []byte("---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: practice\nid: a\n:::\nBefore\n" +
			"```mcf-question-ref\nbank: org.example.b\nquestion: q\n```\nAfter\n:::mcf-end\n")},
	}, "course")
	return course, bank
}

func TestPackageSet(t *testing.T) {
	course, bank := bankAndCourse("1", "1")
	result := mustParse(t, course, Options{Packages: []Source{bank}})
	if !result.Valid {
		t.Fatal(result.Diagnostics)
	}
	activity := result.Package.Lesson.Activities[0]
	if len(activity.Questions) != 1 || activity.Questions[0].Key() != "org.example.b:q" || activity.Questions[0].Points != 3 {
		t.Errorf("questions = %s", toJSON(t, activity.Questions))
	}
	if want := "Before\n<div data-mcf-question-ref=\"org.example.b:q\"></div>\nAfter"; activity.Content != want {
		t.Errorf("content = %q", activity.Content)
	}
	checkRoundTrip(t, course.fsys, stripResolved(result.Package))

	alone := mustParse(t, course, Options{})
	if !alone.Valid || len(alone.Diagnostics) != 2 || alone.Diagnostics[0].Code != "MCF_REMOTE_RESOURCE_UNAVAILABLE" {
		t.Errorf("on its own: %v", alone.Diagnostics)
	}
	if got := alone.Diagnostics[0].String() + "; " + alone.Diagnostics[1].String(); !strings.HasPrefix(got, "manifest.yaml:7:17: ") || !strings.Contains(got, "; lesson.mcf:11:1: ") {
		t.Errorf("positions: %s", got)
	}
	other, _ := bankAndCourse("1", "9")
	for name, test := range map[string]struct {
		packages []Source
		wanted   string
		code     string
	}{
		"other version": {[]Source{bank}, "2", "MCF_RELATIONSHIP_UNRESOLVED manifest.yaml:7"},
		"twice":         {[]Source{bank, bank}, "1", "MCF_PACKAGE_ID_COLLISION bank/manifest.yaml:3"},
		"absent":        {[]Source{OpenFS(fstest.MapFS{}, "empty")}, "1", "MCF_PACKAGE_ENTRY_MISSING empty/manifest.yaml"},
		// The member that is wrong is named, not the package being parsed.
		"other member": {[]Source{bank, OpenFS(renamed(t, other), "third")}, "1", "MCF_RELATIONSHIP_UNRESOLVED third/manifest.yaml:7"},
	} {
		course, _ := bankAndCourse("1", test.wanted)
		result := mustParse(t, course, Options{Packages: test.packages})
		if result.Valid || !strings.HasPrefix(errorsOf(result)[0], test.code) {
			t.Errorf("%s: %v", name, result.Diagnostics)
		}
	}
}

// renamed returns the files of src with another package ID.
func renamed(t testing.TB, src Source) fstest.MapFS {
	t.Helper()
	files := fstest.MapFS{}
	for name, file := range src.fsys.(fstest.MapFS) {
		data := file.Data
		if name == manifestFile {
			data = []byte(strings.Replace(string(data), "\nid: p\n", "\nid: other\n", 1))
		}
		files[name] = &fstest.MapFile{Data: data}
	}
	return files
}

// stripResolved undoes package-set resolution, which source does not record.
func stripResolved(p *Package) *Package {
	for _, lesson := range p.AllLessons() {
		for i := range lesson.Activities {
			lesson.Activities[i].Questions = []Question{}
		}
	}
	return p
}

func TestOptions(t *testing.T) {
	files := fstest.MapFS{
		"manifest.yaml": {Data: []byte(caseManifest + "extensions: {org.example.x: {required: true, data: null}}\n")},
		"lesson.mcf":    {Data: []byte("---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: notes\nid: a\n:::\n:::mcf-end\n")},
	}
	result := mustParse(t, OpenFS(files, "x"), Options{SupportedExtensions: []string{"org.example.x"}, ExpectedVersion: "1.1"})
	if !result.Valid || len(result.Diagnostics) != 0 {
		t.Error(result.Diagnostics)
	}
	if got := toJSON(t, result.Package.Extensions); got != `{"org.example.x":{"required":true,"data":null}}` {
		t.Error(got)
	}
	result = mustParse(t, OpenFS(files, "x"), Options{ExpectedVersion: "1.0"})
	if result.Valid || result.Diagnostics[0].Code != "MCF_VERSION_UNSUPPORTED" {
		t.Error(result.Diagnostics)
	}
}

func TestLimits(t *testing.T) {
	lesson := func(body string) []byte {
		return []byte("---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: notes\nid: a\n:::\n" + body + "\n:::mcf-end\n")
	}
	bomb := "extensions: {org.example.x: {required: false, data: " + strings.Repeat("[", 100) + strings.Repeat("]", 100) + "}}\n"
	for name, test := range map[string]struct {
		manifest string
		body     string
		limits   Limits
	}{
		"nesting":     {caseManifest + bomb, "", Limits{}},
		"file size":   {caseManifest, strings.Repeat("x", 1000), Limits{SourceBytes: 1000}},
		"nodes":       {caseManifest + "keywords: [a, b, c, d, e, f, g, h, i, j]\n", "", Limits{YAMLNodes: 20}},
		"rich text":   {caseManifest, strings.Repeat("x", 1001), Limits{RichTextBytes: 1000}},
		"delimiters":  {caseManifest, strings.Repeat("[a](", 20_000), Limits{}},
		"alias bomb":  {strings.Replace(strings.Replace(caseManifest, "'1.1'\nkind: lesson", "'1.0'", 1), "entry: lesson.mcf", "a: &a [x,x,x,x,x,x,x,x,x,x]\nb: &b [*a,*a,*a,*a,*a,*a,*a,*a,*a,*a]\nc: &c [*b,*b,*b,*b,*b,*b,*b,*b,*b,*b]\nd: &d [*c,*c,*c,*c,*c,*c,*c,*c,*c,*c]\ne: &e [*d,*d,*d,*d,*d,*d,*d,*d,*d,*d]\nf: [*e,*e,*e,*e,*e,*e,*e,*e,*e,*e]", 1), "", Limits{}},
		"alias cycle": {"mcf: '1.0'\na: &a [*a]\n", "", Limits{}},
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			result := mustParse(t, OpenFS(fstest.MapFS{"manifest.yaml": {Data: []byte(test.manifest)}, "lesson.mcf": {Data: lesson(test.body)}}, "x"), Options{Limits: test.limits})
			if result.Valid || !strings.HasPrefix(errorsOf(result)[0], "MCF_SECURITY_POLICY_REJECTED") {
				t.Error(result.Diagnostics)
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Errorf("took %v", elapsed)
			}
		})
	}
	// The number of diagnostics is bounded, and the package stays invalid.
	result := mustParse(t, OpenFS(fstest.MapFS{"manifest.yaml": {Data: []byte(caseManifest)}, "lesson.mcf": {Data: append(lesson(""), strings.Repeat("text\n", 5000)...)}}, "x"), Options{Limits: Limits{Diagnostics: 10}})
	if result.Valid || len(result.Diagnostics) != 11 {
		t.Errorf("%d diagnostics", len(result.Diagnostics))
	}
}

func TestOperationalErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Parse(ctx, OpenFS(fstest.MapFS{}, "x"), Options{}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if _, err := Parse(context.Background(), Source{}, Options{}); err == nil {
		t.Error("the zero Source was accepted")
	}
	if _, err := OpenFile(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Error("a missing path was opened")
	}
}

func TestSymlinks(t *testing.T) {
	outside, dir := t.TempDir(), t.TempDir()
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lesson := "---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: notes\nid: a\n:::\n![x](%s)\n:::mcf-end\n"
	write(outside, "secret.png", "x")
	write(dir, "manifest.yaml", caseManifest)
	write(dir, "real.png", "x")
	if err := os.Symlink(filepath.Join(outside, "secret.png"), filepath.Join(dir, "out.png")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink("real.png", filepath.Join(dir, "in.png")); err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]string{"in.png": "", "out.png": "MCF_PATH_TRAVERSAL lesson.mcf:9"} {
		write(dir, "lesson.mcf", strings.Replace(lesson, "%s", target, 1))
		src, err := OpenDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(errorsOf(mustParse(t, src, Options{})), ""); got != want {
			t.Errorf("%s: %q", target, got)
		}
		src.Close()
	}
}

func TestLanguageTags(t *testing.T) {
	for tag, want := range map[string]bool{
		"en": true, "EN-us": true, "sl-rozaj-biske-1994": true, "de-419-DE": false, "a-DE": false, "zh-gan-hak-yue": true,
		"en-a-bbb-x-a-ccc": true, "x-": false, "en-x": false, "qaa-Qaaa-QM-x-southern": true, "abcdefghi": false, "": false,
		"en-u-": false, "i-klingon": true, "i-other": false, "hy-Latn-IT-arevela": true, "é": false,
	} {
		if got := validLanguage(tag); got != want {
			t.Errorf("%q: %v", tag, got)
		}
	}
}
