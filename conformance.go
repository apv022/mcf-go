package mcf

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
)

// ConformanceReport is the outcome of a run of the MCF conformance corpus.
type ConformanceReport struct {
	Passed int               `json:"passed"`
	Failed int               `json:"failed"`
	Cases  []ConformanceCase `json:"cases"`
}

// ConformanceCase is the outcome of one case.
type ConformanceCase struct {
	File    string `json:"file"` // corpus file that states the case
	Group   string `json:"group"`
	Name    string `json:"name"`
	Problem string `json:"problem,omitempty"` // empty when the case passed
}

// Conformance runs every MCF 1.0 and 1.1 case of a checkout of the mcf-spec
// repository against this implementation: the embedded schemas, each case
// file, each diagnostic trigger, the valid and invalid packages, and the writer
// round trip. The error reports a corpus that cannot be read.
func Conformance(ctx context.Context, spec fs.FS) (*ConformanceReport, error) {
	r := &conformanceRun{ctx: ctx, spec: spec, report: &ConformanceReport{Cases: []ConformanceCase{}}}
	if err := r.run(); err != nil {
		return nil, err
	}
	return r.report, nil
}

type conformanceRun struct {
	ctx    context.Context
	spec   fs.FS
	report *ConformanceReport
}

func (r *conformanceRun) result(file, group, name, problem string) {
	r.report.Cases = append(r.report.Cases, ConformanceCase{file, group, name, problem})
	if problem == "" {
		r.report.Passed++
	} else {
		r.report.Failed++
	}
}

func (r *conformanceRun) load(name string) (*node, error) {
	data, err := fs.ReadFile(r.spec, name)
	if err != nil {
		return nil, err
	}
	n, problem := parseYAML(string(data), 1, yamlProfile{maxDepth: 64, maxNodes: 100_000})
	if problem != nil {
		return nil, fmt.Errorf("%s:%d: %s", name, problem.line, problem.message)
	}
	return n, nil
}

func (r *conformanceRun) run() error {
	const suiteFile = "conformance/suite.yaml"
	suite, err := r.load(suiteFile)
	if err != nil {
		return err
	}
	file := func(name string) (string, *node, error) {
		path := suite.get(name).text()
		if path == "" {
			return "", nil, fmt.Errorf("%s does not name its %s", suiteFile, name)
		}
		n, err := r.load(path)
		return path, n, err
	}

	// Every schema must be the one this library enforces.
	names, err := fs.Glob(r.spec, "schemas/*/*.schema.json")
	if err != nil {
		return err
	}
	for _, name := range names {
		directory := path.Base(path.Dir(name))
		if directory != "1.0" && directory != "1.1" {
			continue // a later version has a suite of its own
		}
		published, err := fs.ReadFile(r.spec, name)
		if err != nil {
			return err
		}
		embedded, _ := schemaFiles.ReadFile(name)
		problem := ""
		if !bytes.Equal(published, embedded) {
			problem = "differs from the embedded copy"
		}
		r.result(name, "schema", path.Base(name), problem)
	}

	catalogFile, catalog, err := file("error_catalog")
	if err != nil {
		return err
	}
	questionsFile, questions, err := file("question_cases")
	if err != nil {
		return err
	}
	diagnosticsFile, diagnostics, err := file("diagnostic_cases")
	if err != nil {
		return err
	}
	triggered := map[string]bool{}
	for _, c := range diagnostics.get("cases").list() {
		code := c.get("code").text()
		found, err := r.probe(c, questions)
		if err != nil {
			return fmt.Errorf("diagnostic case %s: %w", code, err)
		}
		triggered[code] = true
		r.result(diagnosticsFile, "diagnostic", c.get("probe").text()+" "+code, missingCodes([]string{code}, found))
	}
	for _, group := range []string{"errors", "warnings"} {
		for _, entry := range catalog.get(group).list() {
			code, problem := entry.get("code").text(), ""
			if !triggered[code] {
				problem = "no diagnostic case triggers this code"
			}
			r.result(catalogFile, "error catalog", code, problem)
		}
	}

	simple := []struct {
		group, file string
		accepts     func(c *node) bool
	}{
		{"language", "language_cases", func(c *node) bool { return validLanguage(c.get("tag").text()) }},
		{"yaml", "yaml_cases", func(c *node) bool {
			_, problem := parseYAML(c.get("text").text(), 1, yamlProfile{maxDepth: 64, maxNodes: 1000})
			return problem == nil
		}},
		{"relationship", "relationship_cases", func(c *node) bool { return schemaFor("1.1/common.schema.json#relationship").accepts(c.get("value")) }},
		{"asset", "asset_cases", func(c *node) bool { return schemaFor("1.1/common.schema.json#asset").accepts(c.get("value")) }},
		{"question reference", "question_reference_cases", func(c *node) bool { return schemaFor("1.1/question-ref.schema.json").accepts(c.get("value")) }},
		{"capability", "capability_cases", func(c *node) bool { return schemaFor("1.1/capabilities.schema.json").accepts(c.get("value")) }},
	}
	for _, s := range simple {
		casesFile, cases, err := file(s.file)
		if err != nil {
			return err
		}
		for i, c := range cases.get("cases").list() {
			problem := ""
			if want := c.get("valid"); want == nil || want.bool != s.accepts(c) {
				problem = fmt.Sprintf("expected valid=%v", want.value())
			}
			r.result(casesFile, s.group, caseName(c, i), problem)
		}
	}

	richFile, rich, err := file("rich_content_cases")
	if err != nil {
		return err
	}
	for i, c := range rich.get("cases").list() {
		r.result(richFile, "rich content", caseName(c, i), richContentCase(c))
	}

	for i, c := range questions.get("cases").list() {
		r.result(questionsFile, "question", caseName(c, i), expectCodes(c, r.object(func(p *parser) {
			p.question(c.get("question"), "question", map[string]bool{}, nil)
		})))
	}
	activitiesFile, activities, err := file("activity_cases")
	if err != nil {
		return err
	}
	for i, c := range activities.get("cases").list() {
		r.result(activitiesFile, "activity", caseName(c, i), expectCodes(c, r.object(func(p *parser) { p.activityHeader(c.get("activity"), "activity") })))
	}

	for _, c := range suite.get("valid").list() {
		name := c.get("path").text()
		found, err := r.packageCodes(name)
		if err != nil {
			return err
		}
		problem := ""
		if len(found) > 0 {
			problem = "expected no errors, got " + strings.Join(found, ", ")
		}
		r.result(suiteFile, "valid package", name, problem)
	}
	for _, c := range suite.get("invalid").list() {
		name := c.get("path").text()
		found, err := r.packageCodes(name)
		if err != nil {
			return err
		}
		r.result(suiteFile, "invalid package", name, expectCodes(c, found))
	}
	for _, c := range suite.get("roundtrip").list() {
		name := c.get("path").text()
		n, err := r.load(name)
		if err != nil {
			return err
		}
		r.result(suiteFile, "round trip", name, roundTrip(n))
	}
	return nil
}

func caseName(c *node, i int) string {
	for _, field := range []string{"id", "tag"} {
		if name := c.get(field).text(); name != "" {
			return name
		}
	}
	return fmt.Sprint(i + 1)
}

func missingCodes(want, found []string) string {
	for _, code := range want {
		if !slices.Contains(found, code) {
			return fmt.Sprintf("expected %s, got [%s]", code, strings.Join(found, ", "))
		}
	}
	return ""
}

func expectCodes(c *node, found []string) string {
	if valid := c.get("valid"); valid != nil && valid.bool {
		if len(found) > 0 {
			return "expected no errors, got " + strings.Join(found, ", ")
		}
		return ""
	}
	var want []string
	for _, code := range c.get("expected").list() {
		want = append(want, code.text())
	}
	if len(want) == 0 {
		return "the case expects nothing"
	}
	return missingCodes(want, found)
}

func richContentCase(c *node) string {
	source, field, want := c.get("source").text(), c.get("field").text(), c.get("expected").text()
	profile := yamlProfile{maxDepth: 64, maxNodes: 1000}
	n, problem := parseYAML(source, 1, profile)
	if problem != nil {
		return problem.message
	}
	if got := n.get(field).text(); got != want {
		return fmt.Sprintf("decoded %q, expected %q", got, want)
	}
	again, problem := parseYAML(string(formatYAML(n)), 1, profile)
	if problem != nil {
		return "written source does not parse: " + problem.message
	}
	if got := again.get(field).text(); got != want {
		return fmt.Sprintf("a round trip gave %q", got)
	}
	// The math must reach the renderer with its TeX unchanged.
	for _, span := range protectMath(want).spans {
		if !strings.Contains(want, span.source()) {
			return fmt.Sprintf("math source changed to %q", span.source())
		}
	}
	return ""
}

func roundTrip(n *node) string {
	profile := yamlProfile{maxDepth: 64, maxNodes: 100_000}
	once := formatYAML(n)
	decoded, problem := parseYAML(string(once), 1, profile)
	if problem != nil {
		return "written source does not parse: " + problem.message
	}
	before, _ := json.Marshal(n.value())
	after, _ := json.Marshal(decoded.value())
	if !bytes.Equal(before, after) {
		return "the round trip changed the value"
	}
	if !bytes.Equal(once, formatYAML(decoded)) {
		return "the writer is not deterministic"
	}
	return ""
}

// object runs a check on one MCF 1.1 object outside any package.
func (r *conformanceRun) object(check func(*parser)) []string {
	return r.objectWith(nil, check)
}

func (r *conformanceRun) objectWith(supported []string, check func(*parser)) []string {
	diags := &collector{limit: 100}
	check(&parser{ctx: r.ctx, limits: DefaultLimits(), supported: supported, diags: diags, edition: editions["1.1"], files: &files{fsys: &archiveFS{children: map[string][]string{".": nil}}}})
	return codesOf(diags.list, true)
}

func codesOf(diagnostics []Diagnostic, all bool) []string {
	var codes []string
	for _, d := range diagnostics {
		if (all || d.Severity == SeverityError) && !slices.Contains(codes, d.Code) {
			codes = append(codes, d.Code)
		}
	}
	return codes
}

func (r *conformanceRun) packageCodes(name string) ([]string, error) {
	var src Source
	if strings.HasSuffix(name, ".mcf.zip") {
		data, err := fs.ReadFile(r.spec, name)
		if err != nil {
			return nil, err
		}
		src = OpenZip(bytes.NewReader(data), int64(len(data)), path.Base(name))
	} else {
		sub, err := fs.Sub(r.spec, name)
		if err != nil {
			return nil, err
		}
		if _, err := fs.Stat(sub, "."); err != nil {
			return nil, err
		}
		src = OpenFS(sub, name)
	}
	return r.sourceCodes(src, Options{})
}

func (r *conformanceRun) sourceCodes(src Source, opt Options) ([]string, error) {
	result, err := Parse(r.ctx, src, opt)
	if err != nil {
		return nil, err
	}
	return codesOf(result.Diagnostics, false), nil
}

// minimalPackage is a valid lesson package with some files replaced or added.
func minimalPackage(edit map[string]string) Source {
	contents := map[string]string{
		manifestFile: "mcf: '1.1'\nkind: lesson\nid: example\ntitle: Example\nlanguage: en\nentry: lesson.mcf\n",
		"lesson.mcf": "---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: notes\nid: notes\n:::\nText.\n:::mcf-end\n",
	}
	maps.Copy(contents, edit)
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	for _, name := range sortedKeys(contents) {
		if entry, err := w.Create(name); err == nil {
			_, _ = io.WriteString(entry, contents[name]) // a bytes.Buffer does not fail
		}
	}
	_ = w.Close()
	return OpenZip(bytes.NewReader(archive.Bytes()), int64(archive.Len()), "example")
}

// probe runs one diagnostic trigger and returns every code it produced. Where
// the corpus describes a trigger abstractly, the probe builds a real package
// that shows it.
func (r *conformanceRun) probe(c, questions *node) ([]string, error) {
	const manifest = "mcf: '1.1'\nkind: lesson\nid: example\ntitle: Example\nlanguage: en\nentry: lesson.mcf\n"
	value := c.get("value")
	switch probe := c.get("probe").text(); probe {
	case "input":
		return r.packageCodes(c.get("path").text())
	case "yaml":
		return r.object(func(p *parser) { p.yaml(c.get("text").text(), 1, "MCF_YAML_INVALID", "text") }), nil
	case "schema":
		name := strings.TrimPrefix(c.get("schema").text(), "schemas/")
		return r.object(func(p *parser) { p.validate(schemaFor(name), value, "MCF_SCHEMA_INVALID", "value", "") }), nil
	case "package_text":
		return r.sourceCodes(minimalPackage(map[string]string{manifestFile: c.get("text").text()}), Options{})
	case "package_set":
		if c.get("diagnostic").text() == "MCF_ID_DUPLICATE" {
			// The corpus reuses the package-set probe here; the code itself is
			// about identifiers inside one package.
			activity := ":::mcf-activity\ntype: notes\nid: same\n:::\n:::mcf-end\n"
			return r.sourceCodes(minimalPackage(map[string]string{"lesson.mcf": "---\nid: lesson\ntitle: Lesson\n---\n" + activity + activity}), Options{})
		}
		var members []Source
		for _, identity := range c.get("identities").list() {
			pair := identity.list()
			if len(pair) != 2 {
				return nil, errors.New("an identity must be a pair")
			}
			text := fmt.Sprintf("mcf: '1.1'\nkind: lesson\nid: %s\nversion: '%s'\ntitle: Example\nlanguage: en\nentry: lesson.mcf\n", pair[0].text(), pair[1].text())
			members = append(members, minimalPackage(map[string]string{manifestFile: text}))
		}
		if len(members) < 2 {
			return nil, errors.New("a package set needs two members")
		}
		return r.sourceCodes(members[0], Options{Packages: members[1:]})
	case "path":
		if code := pathProblem(value.text()); code != "" {
			return []string{code}, nil
		}
		return nil, nil
	case "id":
		text := "mcf: '1.1'\nkind: lesson\nid: '" + value.text() + "'\ntitle: Example\nlanguage: en\nentry: lesson.mcf\n"
		return r.sourceCodes(minimalPackage(map[string]string{manifestFile: text}), Options{})
	case "lesson":
		return r.sourceCodes(minimalPackage(map[string]string{"lesson.mcf": c.get("text").text()}), Options{})
	case "activity":
		return r.object(func(p *parser) { p.activityHeader(value, "activity") }), nil
	case "question":
		return r.object(func(p *parser) { p.question(value, "question", map[string]bool{}, nil) }), nil
	case "question_case":
		for _, item := range questions.get("cases").list() {
			if item.get("id").text() == c.get("id").text() {
				return r.object(func(p *parser) { p.question(item.get("question"), "question", map[string]bool{}, nil) }), nil
			}
		}
		return nil, fmt.Errorf("no question case %q", c.get("id").text())
	case "rubric", "completion":
		n := value
		if probe == "rubric" {
			n = &node{kind: kindList, items: []*node{value}}
		}
		front := string(formatYAML(&node{kind: kindMap, keys: []key{{name: "id"}, {name: "title"}, {name: probe + map[string]string{"rubric": "s"}[probe]}}, items: []*node{{kind: kindString, str: "lesson"}, {kind: kindString, str: "Lesson"}, n}}))
		return r.sourceCodes(minimalPackage(map[string]string{"lesson.mcf": "---\n" + front + "---\n:::mcf-activity\ntype: notes\nid: notes\n:::\n:::mcf-end\n"}), Options{})
	case "reference":
		target := c.get("target").text()
		body, extra, opt := "Text.", "", Options{}
		switch c.get("kind").text() {
		case "asset":
			body = "![Missing](asset:" + target + ")"
		case "relationship":
			extra = "relationships:\n  - {type: requires, package: " + target + "}\n"
		case "question_bank":
			body = "```mcf-question-ref\nbank: " + target + "\nquestion: q\n```"
		default:
			return nil, fmt.Errorf("unknown reference kind %q", c.get("kind").text())
		}
		if c.get("kind").text() != "asset" {
			other := strings.Replace(manifest, "id: example", "id: other", 1)
			opt.Packages = []Source{minimalPackage(map[string]string{manifestFile: other})}
		}
		return r.sourceCodes(minimalPackage(map[string]string{
			manifestFile: manifest + extra,
			"lesson.mcf": "---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: practice\nid: practice\n:::\n" + body + "\n:::mcf-end\n",
		}), opt)
	case "integrity":
		text := "mcf: '1.1'\nkind: asset_collection\nid: example\ntitle: Example\nlanguage: en\nassets:\n  - {id: a, source: a.txt, integrity: " + c.get("integrity").text() + "}\n"
		return r.sourceCodes(minimalPackage(map[string]string{manifestFile: text, "a.txt": c.get("content").text()}), Options{})
	case "language":
		return r.sourceCodes(minimalPackage(map[string]string{manifestFile: strings.Replace(manifest, "language: en", "language: "+value.text(), 1)}), Options{})
	case "extension":
		var supported []string
		for _, name := range c.get("supported").list() {
			supported = append(supported, name.text())
		}
		return r.objectWith(supported, func(p *parser) {
			p.extensions(&node{kind: kindMap, keys: []key{{name: "extensions"}}, items: []*node{value}}, "value", "")
		}), nil
	case "policy":
		return r.policy(c.get("event").text())
	default:
		return nil, fmt.Errorf("unknown probe %q", probe)
	}
}

// policy triggers the diagnostics that come from this library's own decisions.
func (r *conformanceRun) policy(event string) ([]string, error) {
	body := map[string]string{
		"rejected":           "[Run](javascript:alert(1))",
		"remote_unavailable": "![Remote](https://example.org/picture.png)",
		"raw_html_sanitized": "<script>alert(1)</script>",
	}[event]
	if body == "" {
		return nil, fmt.Errorf("unknown policy event %q", event)
	}
	src := minimalPackage(map[string]string{"lesson.mcf": "---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: notes\nid: notes\n:::\n" + body + "\n:::mcf-end\n"})
	result, err := Parse(r.ctx, src, Options{})
	if err != nil {
		return nil, err
	}
	if !result.Valid {
		return codesOf(result.Diagnostics, true), nil
	}
	files, err := src.FS(r.ctx, DefaultLimits())
	if err != nil {
		return nil, err
	}
	var page bytes.Buffer
	found, err := Export(r.ctx, result.Package, files, &page)
	return codesOf(append(result.Diagnostics, found...), true), err
}
