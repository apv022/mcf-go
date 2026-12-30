package mcf

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/apv022/mcf-go/expr"
)

// ConformanceCandidate runs the cases for MCF 1.2-rc.1 of a checkout of the
// mcf-spec repository, as listed in conformance/1.2/suite.yaml. Passing them all
// is not a claim of conformance, which nobody can make for a candidate.
func ConformanceCandidate(ctx context.Context, spec fs.FS) (*ConformanceReport, error) {
	r := &candidateRun{conformanceRun: conformanceRun{ctx: ctx, spec: spec, report: &ConformanceReport{Cases: []ConformanceCase{}}}, seen: map[string]bool{}}
	if err := r.run(); err != nil {
		return nil, err
	}
	return r.report, nil
}

type candidateRun struct {
	conformanceRun
	seen map[string]bool // codes that some case produced
}

var plainProfile = yamlProfile{maxDepth: 64, maxNodes: 200_000, plain: true}

func (r *candidateRun) load(name string) (*node, error) {
	data, err := fs.ReadFile(r.spec, name)
	if err != nil {
		return nil, err
	}
	if path.Ext(name) == ".json" {
		n, err := nodeFromJSON(json.NewDecoder(bytes.NewReader(data)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		return n, nil
	}
	n, problem := parseYAML(string(data), 1, plainProfile)
	if problem != nil {
		return nil, fmt.Errorf("%s:%d: %s", name, problem.line, problem.message)
	}
	return n, nil
}

func (r *candidateRun) run() error {
	const directory = "conformance/1.2/"
	suite, err := r.load(directory + "suite.yaml")
	if err != nil {
		return err
	}
	names, err := fs.Glob(r.spec, "schemas/1.2/*.schema.json")
	if err != nil {
		return err
	}
	for _, name := range names {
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

	limitsFile := suite.get("limits").text()
	limits, err := r.load(limitsFile)
	if err != nil {
		return err
	}
	for i, k := range limits.keys {
		problem := ""
		if ours, ok := canonicalLimits[k.name]; !ok || float64(ours) != limits.items[i].num {
			problem = fmt.Sprintf("the limit is %v, ours %v", limits.items[i].num, ours)
		}
		r.result(limitsFile, "limit", k.name, problem)
	}

	runners := map[string]func(file string, cases *node) error{
		"expression-cases.json": r.expressions, "model-cases.json": r.models, "mark-cases.yaml": r.marks,
		"figure-cases.yaml": r.figures, "limit-cases.json": r.figures, "question-cases.yaml": r.questions, "steps-cases.yaml": r.steps,
		"evaluation-cases.yaml": r.evaluations, "text-cases.yaml": r.texts, "lesson-cases.yaml": r.lessons, "capability-cases.yaml": r.capabilities,
	}
	for _, entry := range suite.get("cases").list() {
		file := directory + entry.text()
		run := runners[entry.text()]
		if run == nil {
			return fmt.Errorf("no runner for %s", file)
		}
		cases, err := r.load(file)
		if err != nil {
			return err
		}
		if err := run(file, cases); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	for _, c := range suite.get("packages").list() {
		name := c.get("path").text()
		found, err := r.packageCodes(name)
		if err != nil {
			return err
		}
		r.result(directory+"suite.yaml", "package", name, r.codes(c, found))
	}
	for _, c := range suite.get("downlevel").list() {
		problem, err := r.downlevel(c)
		if err != nil {
			return err
		}
		r.result(directory+"suite.yaml", "downlevel", c.get("input").text(), problem)
	}

	catalogFile := suite.get("error_catalog").text()
	catalog, err := r.load(catalogFile)
	if err != nil {
		return err
	}
	for i, k := range catalog.keys {
		for _, entry := range catalog.items[i].list() {
			code, problem := entry.get("code").text(), ""
			if entry.get("since").text() != "1.2" {
				continue // triggered by the corpus of 1.1
			}
			if !r.seen[code] {
				problem = "no case produces this code"
			} else if severity := severityOf(code); severity != strings.TrimSuffix(k.name, "s") {
				problem = "the severity is " + severity
			}
			r.result(catalogFile, "error catalog", code, problem)
		}
	}
	return nil
}

// canonicalLimits names the limits as limits.yaml does.
var canonicalLimits = map[string]int{
	"fence_bytes": maxFenceBytes, "blocks_per_lesson": maxBlocks, "parameters": maxParameters, "definitions": maxDefinitions,
	"datasets": maxDatasets, "observations": maxObservations, "choices": maxChoices, "dataset_columns": maxDatasetColumns,
	"dataset_rows": maxDatasetRows, "csv_bytes": maxCSVBytes, "views": maxViews, "marks": maxMarks, "axis_ticks": maxTicks, "feedback_cases": maxFeedbackCases, "repeat_copies": maxRepeatCopies,
	"view_copies": maxViewCopies, "points": maxPoints, "flow_nodes": maxFlowNodes, "flow_edges": maxFlowEdges,
	"timeline_events": maxTimelineEvents, "circuit_components": maxComponents, "table_columns": maxTableColumns, "states": maxStates,
	"time_steps": maxTimeSteps, "run_operations": maxRunOperations, "expression_characters": expr.MaxCharacters,
	"expression_nodes": expr.MaxNodes, "expression_parentheses": expr.MaxParentheses, "loop_terms": expr.MaxTerms,
	"expression_operations": expr.MaxOperations, "steps": maxSteps, "expression_variables": maxVariables, "matrix_rows": maxMatrixSide,
	"matrix_columns": maxMatrixSide, "manipulative_checks": maxChecks, "observation_columns": maxObservedColumns,
}

// codes compares the codes that were found with the exact set a case states.
func (r *candidateRun) codes(c *node, found []string) string {
	want := []string{}
	for _, code := range c.get("expected").list() {
		want = append(want, code.text())
	}
	if valid := c.get("valid"); valid != nil && !valid.bool && len(want) == 0 {
		want = []string{limitExceeded} // limit-cases.json
	}
	for _, code := range found {
		r.seen[code] = true
	}
	slices.Sort(want)
	slices.Sort(found)
	if !slices.Equal(want, found) {
		return fmt.Sprintf("expected [%s], got [%s]", strings.Join(want, ", "), strings.Join(found, ", "))
	}
	return ""
}

// agree is the comparison of section 27.6. Undefined agrees with undefined.
func agree(got, want, absolute, relative float64) bool {
	if want != want {
		return got != got
	}
	return math.Abs(got-want) <= absolute+relative*math.Abs(want)
}

func (r *candidateRun) expressions(file string, cases *node) error {
	for i, group := range cases.keys {
		for _, c := range cases.items[i].list() {
			r.result(file, "expression: "+group.name, c.get("id").text(), expressionCase(c, group.name == "learner"))
		}
	}
	return nil
}

func expressionCase(c *node, learner bool) string {
	names := expr.NewNames()
	variables := map[string]expr.Variable{}
	values := c.get("values")
	if values != nil {
		for i, k := range values.keys {
			typ := expr.Number
			if values.items[i].kind == kindBool {
				typ = expr.Boolean
			}
			variable, err := names.Declare(k.name, typ, false)
			if err != nil {
				return err.Error()
			}
			variables[k.name] = variable
		}
	}
	// The figure checker reads definitions and datasets, so use it.
	checker := &figureChecker{f: &Figure{names: names, datasets: map[string]*expr.Dataset{}}, n: c, report: func(string, *node, string, ...any) {}}
	checker.declare()
	if len(checker.unreported) > 0 {
		return checker.unreported[0].message
	}
	x, err := names.Compile(c.get("source").value(), expr.Options{Learner: learner})
	if c.has("invalid") || c.has("limit") {
		var problem *expr.Error
		switch {
		case !errors.As(err, &problem):
			return "it was accepted"
		case problem.Limit != c.has("limit"):
			return "refused for another reason: " + problem.Message
		}
		return ""
	}
	if err != nil {
		return err.Error()
	}
	e := names.Evaluator()
	for name, variable := range variables {
		value := values.get(name)
		if value.kind == kindBool {
			e.SetBoolean(variable, value.bool)
		} else {
			e.Set(variable, value.num)
		}
	}
	got, want := e.Number(x), c.get("expected")
	switch want.kind {
	case kindBool:
		if x.Type() != expr.Boolean || (got == 1) != want.bool {
			return fmt.Sprintf("got %v", got)
		}
	case kindString:
		if x.Type() != expr.Number || got == got {
			return fmt.Sprintf("got %v", got)
		}
	default:
		if x.Type() != expr.Number || !agree(got, want.num, 1e-12, 1e-9) {
			return fmt.Sprintf("got %v, want %v", got, want.num)
		}
	}
	return ""
}

// parser returns a parser for objects without a package, and the scope of a
// lesson with the given figures.
func (r *candidateRun) parser(figures *node) (*parser, *lessonScope) {
	limits := DefaultLimits()
	p := &parser{
		ctx: r.ctx, limits: limits, work: limits.Operations, diags: &collector{limit: 100}, edition: editions[Candidate],
		files: &files{fsys: &archiveFS{children: map[string][]string{".": nil}}},
	}
	scope := &lessonScope{file: "case", activities: map[string]bool{}, questions: map[string]bool{}, blockIDs: map[string]bool{}, figures: map[string]*Figure{}, checks: map[string]bool{}}
	for _, figure := range figures.list() {
		p.figureBlock(figure, scope)
	}
	return p, scope
}

func (p *parser) finishCase(scope *lessonScope) []string {
	for _, check := range scope.later {
		check()
	}
	return codesOf(p.diags.list, true)
}

func (r *candidateRun) figure(n *node) (*Figure, error) {
	p, scope := r.parser(&node{kind: kindList, items: []*node{n}})
	if len(p.diags.list) > 0 {
		return nil, errors.New(p.diags.list[0].Message)
	}
	return scope.figures[n.get("id").text()], nil
}

func (r *candidateRun) models(file string, cases *node) error {
	for i, c := range cases.get("cases").list() {
		f, err := r.figure(c.get("figure"))
		if err != nil {
			r.result(file, "model", caseName(c, i), err.Error())
			continue
		}
		values, _ := c.get("parameters").value().(map[string]any)
		run, err := f.Simulate(values)
		problem := ""
		switch {
		case err != nil:
			problem = err.Error()
		case run.Status != c.get("status").text() || float64(len(run.Points)) != c.get("points").num:
			problem = fmt.Sprintf("status %s with %d points", run.Status, len(run.Points))
		default:
			for _, sample := range c.get("samples").list() {
				n := int(sample.get("n").num)
				for j, want := range sample.get("values").list() {
					if got := run.Points[n][j]; !agree(got, want.num, 1e-9, 1e-7) {
						problem = fmt.Sprintf("point %d, value %d: got %v, want %v", n, j, got, want.num)
					}
				}
			}
		}
		r.result(file, "model", caseName(c, i), problem)
	}
	return nil
}

func (r *candidateRun) marks(file string, cases *node) error {
	for i, c := range cases.get("cases").list() {
		f, err := r.figure(c.get("figure"))
		problem := ""
		if err != nil {
			problem = err.Error()
		} else {
			problem = markCase(f, c)
		}
		r.result(file, "mark", caseName(c, i), problem)
	}
	return nil
}

func markCase(f *Figure, c *node) string {
	fields, _ := c.get("parameters").value().(map[string]any)
	values, err := f.parameterValues(fields)
	if err != nil {
		return err.Error()
	}
	s := f.newScene(math.MaxInt)
	s.reset(values)
	if cursor, ok := c.get("cursor").number(); ok {
		s.place(int(cursor))
	}
	m := f.views[0].marks[int(c.get("mark").num)]
	copies, expected := s.copies(m), c.get("expect").list()
	if len(copies) != len(expected) {
		return fmt.Sprintf("%d copies exist, expected %d", len(copies), len(expected))
	}
	for i, want := range expected {
		for j, k := range want.keys {
			var got []float64
			switch {
			case k.name == "index":
				got = copies[i].index
			case m.kind == "data" || m.kind == "trajectory":
				for _, row := range copies[i].rows(k.name) {
					got = append(got, row[0])
				}
			case m.sees[k.name]:
				for _, sample := range c.get("samples").list() {
					var variables []float64
					for _, name := range m.variables {
						variables = append(variables, sample.get(name).num)
					}
					got = append(got, copies[i].values(k.name, variables...)...)
				}
			default:
				got = copies[i].values(k.name)
			}
			list := want.items[j].list()
			if want.items[j].kind != kindList {
				list = []*node{want.items[j]}
			}
			same := len(got) == len(list)
			for l := range list {
				value := list[l].num
				if list[l].kind == kindNull {
					value = math.NaN()
				}
				same = same && agree(got[l], value, 1e-12, 1e-9)
			}
			if !same {
				return fmt.Sprintf("copy %d: %s is %v", i, k.name, got)
			}
		}
	}
	return ""
}

func (r *candidateRun) figures(file string, cases *node) error {
	group := "figure"
	if strings.Contains(file, "limit") {
		group = "limit case"
	}
	for i, c := range cases.get("cases").list() {
		p, scope := r.parser(nil)
		p.figureBlock(c.get("figure"), scope)
		r.result(file, group, caseName(c, i), r.codes(c, p.finishCase(scope)))
	}
	return nil
}

func (r *candidateRun) questions(file string, cases *node) error {
	for i, c := range cases.get("cases").list() {
		p, scope := r.parser(cases.get("figures"))
		p.question(c.get("question"), "case", scope.questions, scope)
		r.result(file, "question", caseName(c, i), r.codes(c, p.finishCase(scope)))
	}
	return nil
}

func (r *candidateRun) steps(file string, cases *node) error {
	for i, c := range cases.get("cases").list() {
		p, scope := r.parser(cases.get("figures"))
		p.stepsBlock(c.get("steps"), scope)
		r.result(file, "steps", caseName(c, i), r.codes(c, p.finishCase(scope)))
	}
	return nil
}

func (r *candidateRun) evaluations(file string, cases *node) error {
	for i, c := range cases.get("cases").list() {
		p, scope := r.parser(cases.get("figures"))
		q := p.question(c.get("question"), "case", scope.questions, scope)
		if codes := p.finishCase(scope); len(codes) > 0 || q == nil {
			r.result(file, "evaluation", caseName(c, i), fmt.Sprintf("the question gives %v", codes))
			continue
		}
		q.figure = scope.figures[q.Figure]
		for j, item := range c.get("responses").list() {
			got := Judge(q, item.get("response").json())
			result := item.get("result").list()
			feedback := []string{}
			for _, text := range item.get("feedback").list() {
				feedback = append(feedback, text.text())
			}
			problem := ""
			fraction, hasFraction := result[1].number()
			if got.Status != result[0].text() || hasFraction != (got.Fraction != nil) || hasFraction && math.Abs(*got.Fraction-fraction) > 1e-12 || !slices.Equal(got.Feedback, feedback) {
				shown, _ := json.Marshal(got)
				problem = fmt.Sprintf("the response %s gave %s", item.get("response").json(), shown)
			}
			r.result(file, "evaluation", fmt.Sprintf("%s, response %d", caseName(c, i), j+1), problem)
		}
	}
	return nil
}

func (r *candidateRun) texts(file string, cases *node) error {
	for i, c := range cases.get("labels").list() {
		want := []LabelRun{}
		for _, run := range c.get("runs").list() {
			want = append(want, LabelRun{run.items[1].text(), run.items[0].text()})
		}
		problem := ""
		if got := ParseLabel(c.get("source").text()); !slices.Equal(got, want) {
			problem = fmt.Sprintf("got %q", got)
		}
		r.result(file, "label text", caseName(c, i), problem)
	}
	for i, c := range cases.get("counts").list() {
		q := &Question{Type: "essay"}
		for _, keyword := range c.get("find").list() {
			q.Keywords = append(q.Keywords, keyword.text())
		}
		var got Evaluation
		got.countText(q, c.get("text").text())
		problem := ""
		if keywords, ok := c.get("keywords").number(); float64(got.Words) != c.get("words").num || float64(got.Sentences) != c.get("sentences").num || ok && float64(got.Keywords) != keywords {
			problem = fmt.Sprintf("counted %d words, %d sentences, %d keywords", got.Words, got.Sentences, got.Keywords)
		}
		r.result(file, "counting", caseName(c, i), problem)
	}
	for i, c := range cases.get("normalization").list() {
		q := &Question{Normalization: new(Normalization)}
		if err := json.Unmarshal(c.get("options").json(), q.Normalization); err != nil {
			return err
		}
		problem := ""
		if got := q.normalize(c.get("text").text()); got != c.get("expected").text() {
			problem = fmt.Sprintf("got %q", got)
		}
		r.result(file, "normalization", caseName(c, i), problem)
	}
	for i, c := range cases.get("csv").list() {
		var columns []string
		for _, column := range c.get("columns").list() {
			columns = append(columns, column.text())
		}
		rows, problem := readCSV([]byte(c.get("text").text()), columns)
		if c.has("invalid") {
			if problem != "" {
				problem = ""
			} else {
				problem = "it was accepted"
			}
		} else if want := c.get("rows").list(); problem == "" {
			same := len(rows) == len(want)
			for j := 0; same && j < len(want); j++ {
				same = slices.EqualFunc(rows[j], want[j].list(), func(got float64, want *node) bool {
					return got == want.num || got != got && want.kind == kindNull
				})
			}
			if !same {
				problem = fmt.Sprintf("read %v", rows)
			}
		}
		r.result(file, "CSV", caseName(c, i), problem)
	}
	for _, c := range cases.get("scalars").list() {
		n, err := parseYAML(c.get("text").text(), 1, plainProfile)
		problem := ""
		if c.has("invalid") {
			if err == nil {
				problem = "it was accepted"
			}
		} else if err != nil {
			problem = err.message
		} else if got, want := n.get("v").json(), c.get("json").json(); !bytes.Equal(got, want) {
			problem = fmt.Sprintf("got %s, want %s", got, want)
		}
		r.result(file, "scalar", c.get("text").text(), problem)
	}
	return nil
}

func (r *candidateRun) lessons(file string, cases *node) error {
	parse := func(c *node) (*Result, error) {
		source := c.get("lesson").text()
		if source == "" {
			source = "---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: practice\nid: a\n:::\n" + strings.TrimSuffix(c.get("body").text(), "\n") + "\n:::mcf-end\n"
		}
		return Parse(r.ctx, minimalPackage(map[string]string{
			manifestFile: "mcf: '" + Candidate + "'\nkind: lesson\nid: example\ntitle: Example\nlanguage: en\nentry: lesson.mcf\n", "lesson.mcf": source,
		}), Options{})
	}
	for i, c := range cases.get("cases").list() {
		result, err := parse(c)
		if err != nil {
			return err
		}
		problem := r.codes(c, codesOf(result.Diagnostics, false))
		if problem == "" && result.Valid {
			lesson := result.Package.Lesson
			if blocks := c.get("blocks"); blocks != nil {
				got, _ := json.Marshal(lesson.Activities[0].Blocks)
				var ours any
				_ = json.Unmarshal(got, &ours)
				if !reflect.DeepEqual(ours, blocks.value()) {
					problem = "the blocks are " + string(got)
				}
			}
			types, features := lesson.Features()
			for _, list := range []struct {
				name string
				got  []string
			}{{"question_types", types}, {"features", features}} {
				if want := c.get(list.name); want != nil && !slices.Equal(list.got, stringList(want.value())) {
					problem = fmt.Sprintf("%s are %v", list.name, list.got)
				}
			}
		}
		r.result(file, "lesson", caseName(c, i), problem)
	}
	for i, c := range cases.get("fallbacks").list() {
		result, err := parse(c)
		if err != nil {
			return err
		}
		problem := r.codes(c, codesOf(result.Diagnostics, false))
		if problem == "" {
			reader := c.get("reader")
			got := result.Package.Lesson.Fallbacks(stringList(reader.get("question_types").value()), stringList(reader.get("features").value()))
			want := stringList(c.get("fallback").value())
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				problem = fmt.Sprintf("fallbacks for %v", got)
			}
			r.seen["MCF_FEATURE_FALLBACK"] = true
		}
		r.result(file, "fallback", caseName(c, i), problem)
	}
	return nil
}

func (r *candidateRun) capabilities(file string, cases *node) error {
	for i, c := range cases.get("cases").list() {
		problem := ""
		if schemaFor("1.2/capabilities.schema.json").accepts(c.get("value")) != c.get("valid").bool {
			problem = fmt.Sprintf("expected valid=%v", c.get("valid").bool)
		}
		r.result(file, "capability", caseName(c, i), problem)
	}
	return nil
}

// downlevel converts a package and compares it with the expected 1.1 package.
// YAML is compared by value, and Markdown and rich strings exactly.
func (r *candidateRun) downlevel(c *node) (string, error) {
	input, err := fs.Sub(r.spec, c.get("input").text())
	if err != nil {
		return "", err
	}
	result, err := Parse(r.ctx, OpenFS(input, "input"), Options{})
	if err != nil {
		return "", err
	}
	if !result.Valid {
		return "the input is not valid: " + result.Diagnostics[0].String(), nil
	}
	got, err := Downlevel(r.ctx, result.Package, input, DownlevelOptions{}) // which checks that the result is valid
	if err != nil {
		return err.Error(), nil
	}
	if want := c.get("report"); want != nil {
		var expected []Loss
		if err := json.Unmarshal(want.json(), &expected); err != nil {
			return "", err
		}
		if !slices.EqualFunc(got.Report, expected, func(a, b Loss) bool { // what was lost is free text
			a.Lost = b.Lost
			return a == b
		}) {
			return fmt.Sprintf("the report is %v", got.Report), nil
		}
	}
	if c.get("expected") == nil {
		return "", nil
	}
	expected, err := fs.Sub(r.spec, c.get("expected").text())
	if err != nil {
		return "", err
	}
	problem := ""
	err = fs.WalkDir(expected, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || problem != "" {
			return err
		}
		want, err := fs.ReadFile(expected, name)
		if err != nil {
			return err
		}
		ours, changed := got.Files[name]
		if !changed {
			if ours, err = fs.ReadFile(input, name); err != nil {
				return err
			}
		}
		switch path.Ext(name) {
		case ".yaml":
			if !sameYAML(string(ours), string(want)) {
				problem = name + " has another value"
			}
		case ".mcf":
			if difference := lessonDifference(string(ours), string(want)); difference != "" {
				problem = name + ": " + difference
			}
		default:
			if !bytes.Equal(ours, want) {
				problem = name + " differs"
			}
		}
		return nil
	})
	return problem, err
}

func sameYAML(a, b string) bool {
	x, problem := parseYAML(a, 1, yamlProfile{maxDepth: 64, maxNodes: 100_000})
	y, other := parseYAML(b, 1, yamlProfile{maxDepth: 64, maxNodes: 100_000})
	return problem == nil && other == nil && reflect.DeepEqual(x.value(), y.value())
}

// writtenBlocks splits a body of 1.1 output. Blank lines beside a fence do not count.
func writtenBlocks(body []string) []block {
	edition := *editions["1.1"]
	edition.bodyFences = true
	var found []block
	for _, b := range splitBlocks(body, 1, &edition) {
		if b.fence == "" {
			b.text = strings.Trim(b.text, "\n")
		}
		if b.fence != "" || strings.TrimSpace(b.text) != "" {
			found = append(found, b)
		}
	}
	return found
}

func lessonDifference(a, b string) string {
	x, problems := lexLesson(a, editions["1.1"])
	y, others := lexLesson(b, editions["1.1"])
	if len(problems) > 0 || len(others) > 0 || len(x.activities) != len(y.activities) {
		return "another structure"
	}
	if !sameYAML(x.front, y.front) {
		return "other frontmatter"
	}
	for i := range x.activities {
		if !sameYAML(x.activities[i].header, y.activities[i].header) {
			return fmt.Sprintf("activity %d has another header", i+1)
		}
		ours, theirs := writtenBlocks(x.activities[i].body), writtenBlocks(y.activities[i].body)
		if len(ours) != len(theirs) {
			return fmt.Sprintf("activity %d has %d blocks, expected %d", i+1, len(ours), len(theirs))
		}
		for j := range ours {
			same := ours[j].fence == theirs[j].fence
			if ours[j].fence == "" {
				same = same && ours[j].text == theirs[j].text
			} else {
				same = same && sameYAML(ours[j].text, theirs[j].text)
			}
			if !same {
				return fmt.Sprintf("activity %d, block %d is %q, expected %q", i+1, j+1, ours[j].text, theirs[j].text)
			}
		}
	}
	return ""
}
