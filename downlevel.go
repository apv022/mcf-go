package mcf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	gmtext "github.com/yuin/goldmark/text"
)

// This file writes MCF 1.1 from MCF 1.2-rc.1 (section 36).

// Loss is one entry of the report of Downlevel: an object that MCF 1.1 cannot
// hold as it was.
type Loss struct {
	File   string `json:"file"`
	Object string `json:"object"`
	Type   string `json:"type"`
	Lost   string `json:"lost"`
}

// DownlevelOptions controls Downlevel.
type DownlevelOptions struct {
	// Draw adds a drawing of the initial state as an SVG file under assets/ for
	// each figure that has no fallback image.
	Draw bool
}

// Downleveled is an MCF 1.1 form of a package.
type Downleveled struct {
	// Files holds the files that differ from the original package or are new, by
	// package path. Every other file stays as it is.
	Files map[string][]byte

	// Report has an entry for everything that was lost, in the order of the
	// package.
	Report []Loss
}

// Downlevel converts a package of MCF 1.2-rc.1 to MCF 1.1 for readers that do
// not support the candidate. It loses interaction and automatic scoring, never
// text. P is the result of parsing the package and fsys holds the package's own
// files, from Source.FS. Because the content differs, publish the result under a
// new package version.
func Downlevel(ctx context.Context, p *Package, fsys fs.FS, opt DownlevelOptions) (*Downleveled, error) {
	if p.MCF != Candidate {
		return nil, fmt.Errorf("mcf: only MCF %s can be converted, the package declares %s", Candidate, p.MCF)
	}
	d := &downleveler{p: p, files: &files{fsys: fsys}, opt: opt, out: &Downleveled{Files: map[string][]byte{}, Report: []Loss{}}}
	manifest, err := d.yaml(manifestFile)
	if err != nil {
		return nil, err
	}
	manifest.get("mcf").str = "1.1"
	d.out.Files[manifestFile] = formatYAML(manifest)
	for i := range p.Chapters {
		file := path.Clean(p.Chapters[i].Source) + "/chapter.yaml"
		if err := d.keep(file); err != nil {
			return nil, err
		}
	}
	if p.Kind == KindQuestionBank {
		if err := d.bank(p.Entry); err != nil {
			return nil, err
		}
	}
	for _, lesson := range p.AllLessons() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := d.lesson(lesson); err != nil {
			return nil, fmt.Errorf("mcf: %s: %w", lesson.Source, err)
		}
	}
	// A 1.1 reader must accept the result.
	result, err := Parse(ctx, Source{name: "result", fsys: fsys, written: d.out.Files}, Options{SupportedExtensions: extensionNames(p)})
	if err != nil {
		return nil, err
	}
	for _, problem := range result.Diagnostics {
		if problem.Severity == SeverityError {
			return nil, fmt.Errorf("mcf: the converted package is not valid: %s", problem)
		}
	}
	return d.out, nil
}

// extensionNames lists the required extensions of a package that was accepted,
// so that they are accepted again.
func extensionNames(p *Package) []string {
	var names []string
	add := func(e Extensions) {
		for name := range e {
			names = append(names, name)
		}
	}
	add(p.Extensions)
	if p.Bank != nil {
		add(p.Bank.Extensions)
	}
	questions := func(list []Question) {
		for i := range list {
			add(list[i].Extensions)
		}
	}
	questions(p.Questions)
	for i := range p.Chapters {
		add(p.Chapters[i].Extensions)
	}
	for _, lesson := range p.AllLessons() {
		add(lesson.Extensions)
		for i := range lesson.Activities {
			add(lesson.Activities[i].Extensions)
			questions(lesson.Activities[i].Questions)
			for _, reference := range lesson.Activities[i].QuestionReferences {
				add(reference.Extensions)
			}
		}
	}
	return names
}

type downleveler struct {
	p     *Package
	files *files
	opt   DownlevelOptions
	out   *Downleveled
}

func (d *downleveler) lost(file, object, kind, what string) {
	d.out.Report = append(d.out.Report, Loss{file, object, kind, what})
}

func (d *downleveler) read(file string) (string, error) {
	data, err := d.files.read(file, DefaultLimits().SourceBytes)
	if err != nil {
		return "", fmt.Errorf("mcf: %s: %w", file, err)
	}
	return string(data), nil
}

func (d *downleveler) yaml(file string) (*node, error) {
	source, err := d.read(file)
	if err != nil {
		return nil, err
	}
	n, problem := parseYAML(source, 1, downlevelProfile)
	if problem != nil {
		return nil, fmt.Errorf("mcf: %s: %w", file, problem)
	}
	return n, nil
}

var downlevelProfile = yamlProfile{maxDepth: 64, maxNodes: 500_000, plain: true}

// sameIn11 reports whether YAML text has the same value for a 1.1 reader, which
// takes some more unquoted words for booleans and numbers.
func sameIn11(source string, n *node) bool {
	profile := downlevelProfile
	profile.plain = false
	other, problem := parseYAML(source, 1, profile)
	return problem == nil && bytes.Equal(other.json(), n.json())
}

// keep rewrites a YAML file only if a 1.1 reader would read it differently.
func (d *downleveler) keep(file string) error {
	source, err := d.read(file)
	if err != nil {
		return err
	}
	n, err := d.yaml(file)
	if err == nil && !sameIn11(source, n) {
		d.out.Files[file] = formatYAML(n)
	}
	return err
}

func (d *downleveler) bank(file string) error {
	source, err := d.read(file)
	if err != nil {
		return err
	}
	n, err := d.yaml(file)
	if err != nil {
		return err
	}
	changed := !sameIn11(source, n)
	for i, q := range n.get("questions").list() {
		if converted := d.question(q, file, nil); converted != nil {
			n.get("questions").items[i] = converted
			changed = true
		}
	}
	if changed {
		d.out.Files[file] = formatYAML(n)
	}
	return nil
}

// edit replaces lines from..to (counted from 0, to excluded) of a file.
type edit struct {
	from, to int
	lines    []string
}

func (d *downleveler) lesson(lesson *Lesson) error {
	file := lesson.Source
	source, err := d.read(file)
	if err != nil {
		return err
	}
	source = strings.ReplaceAll(source, "\r\n", "\n")
	lexed, problems := lexLesson(source, editions[Candidate])
	if len(problems) > 0 || len(lexed.activities) != len(lesson.Activities) {
		return errors.New("the files are not those of the package")
	}
	lines := strings.Split(source, "\n")
	parse := func(text string) (*node, error) {
		n, problem := parseYAML(text, 1, downlevelProfile)
		if problem != nil {
			return nil, problem
		}
		return n, nil
	}
	figures, err := lesson.Figures()
	if err != nil {
		return err
	}
	var edits []edit
	headers := make([]*node, len(lexed.activities))
	changedHeader := make([]bool, len(lexed.activities))
	unscored := map[string]bool{} // activities that lost all scored questions
	converted := map[string]bool{}
	for i := range lexed.activities {
		a := &lexed.activities[i]
		if headers[i], err = parse(a.header); err != nil {
			return err
		}
		changedHeader[i] = !sameIn11(a.header, headers[i])
		scoredBefore, scoredAfter := false, len(lesson.Activities[i].QuestionReferences) > 0
		for j := range lesson.Activities[i].Questions {
			q := &lesson.Activities[i].Questions[j]
			if q.SourceReference != nil && j == 0 {
				scoredAfter = false // the references are resolved, so their types are known
			}
			if mode := q.mode(); q.Points > 0 && (mode == EvaluationAutomatic || mode == EvaluationManual) {
				scoredBefore = true
				scoredAfter = scoredAfter || !selfChecked[q.Type]
			}
		}
		for _, q := range lesson.Activities[i].Questions {
			if q.SourceReference == nil && selfChecked[q.Type] {
				converted[q.ID] = true
			}
		}
		more, err := d.body(a, lines, file, figures, parse)
		if err != nil {
			return err
		}
		edits = append(edits, more...)
		if id := headers[i].get("id").text(); scoredBefore && !scoredAfter {
			unscored[id] = true
			if headers[i].has("passing_score") {
				headers[i].remove("passing_score")
				changedHeader[i] = true
				d.lost(file, id, headers[i].get("type").text(), "passing_score")
			}
		}
	}
	for i, changed := range changedHeader {
		if a := &lexed.activities[i]; changed {
			edits = append(edits, edit{a.headerLine - 1, a.bodyLine - 2, yamlLines(headers[i])})
		}
	}
	front, err := parse(lexed.front)
	if err != nil {
		return err
	}
	before := len(d.out.Report)
	d.completion(front.get("completion"), file, unscored, converted)
	if len(d.out.Report) > before || !sameIn11(lexed.front, front) {
		edits = append(edits, edit{1, lexed.end - 1, yamlLines(front)})
	}
	if len(edits) == 0 {
		return nil
	}
	slices.SortFunc(edits, func(a, b edit) int { return a.from - b.from })
	var out []string
	at := 0
	for _, e := range edits {
		out = append(append(out, lines[at:e.from]...), e.lines...)
		at = e.to
	}
	d.out.Files[file] = []byte(strings.Join(append(out, lines[at:]...), "\n"))
	return nil
}

func yamlLines(n *node) []string {
	return strings.Split(strings.TrimSuffix(string(formatYAML(n)), "\n"), "\n")
}

// selfChecked holds the types that 1.1 readers can only leave to the learner.
var selfChecked = map[string]bool{"expression": true, "matrix": true, "manipulative": true}

// completion changes the conditions that could no longer be met (section 36.5).
func (d *downleveler) completion(n *node, file string, unscored, converted map[string]bool) {
	for _, name := range []string{"all", "any"} {
		for _, item := range n.get(name).list() {
			d.completion(item, file, unscored, converted)
			requirement := item.get("requirement")
			if requirement.text() != "passed" {
				continue
			}
			target := ""
			if id := item.get("question").text(); converted[id] {
				target, requirement.str = id, "answered"
			} else if id := item.get("activity").text(); unscored[id] {
				target, requirement.str = id, "attempted"
			}
			if target != "" {
				item.remove("minimum_score")
				d.lost(file, target, "completion", "passed condition")
			}
		}
	}
}

// body converts the fences of an activity.
func (d *downleveler) body(a *lexedActivity, lines []string, file string, figures map[string]*Figure, parse func(string) (*node, error)) ([]edit, error) {
	var edits []edit
	blank := func(line int) bool { return strings.Trim(lines[line], " \t") == "" }
	first, last := a.bodyLine-1, a.bodyLine-1+len(a.body) // lines of the body, last excluded
	separated := -1                                       // the line before which a blank line was added
	for _, b := range splitBlocks(a.body, a.bodyLine, editions[Candidate]) {
		if b.fence == "" {
			// A 1.1 reader could take these code blocks for questions.
			text := strings.Split(codeAsText(b.text), "\n")
			for i, line := range text {
				if at := b.line - 1 + i; line != lines[at] {
					edits = append(edits, edit{at, at + 1, []string{line}})
				}
			}
			// It also takes some lines for fences that are part of a comment or a list.
			for _, inner := range splitBlocks(text, b.line, editions["1.1"]) {
				if at := inner.line - 2; inner.fence != "" {
					edits = append(edits, edit{at, at + 1, []string{strings.Replace(lines[at], inner.fence, "text", 1)}})
				}
			}
			continue
		}
		n, err := parse(b.text)
		if err != nil {
			return nil, err
		}
		from, to := b.line-2, b.end
		id := n.get("id").text()
		var blocks []string
		switch b.fence {
		case "mcf-question":
			q := d.question(n, file, figures[n.get("figure").text()])
			if q == nil && !sameIn11(b.text, n) {
				q = n
			}
			if q != nil {
				edits = append(edits, edit{from, to, strings.Split(formatFence("mcf-question", q), "\n")})
			}
			continue
		case "mcf-question-ref":
			if !sameIn11(b.text, n) {
				edits = append(edits, edit{from, to, strings.Split(formatFence(b.fence, n), "\n")})
			}
			continue
		case "mcf-figure":
			d.lost(file, id, "figure", lostWith("interaction", n))
			if blocks, err = d.figure(n, file, figures[id]); err != nil {
				return nil, err
			}
		case "mcf-steps":
			parts := []*node{n}
			for _, step := range n.get("steps").list() {
				parts = append(parts, step.get("check"))
			}
			d.lost(file, id, "steps", lostWith("step-by-step display", parts...))
			blocks = d.steps(n, figures)
		}
		text := strings.Split(strings.Join(blocks, "\n\n"), "\n")
		// The blocks are paragraphs, so they need a blank line on both sides.
		if from > first && !blank(from-1) && separated != from {
			text = append([]string{""}, text...)
		}
		if to < last && !blank(to) {
			text = append(text, "")
			separated = to
		}
		edits = append(edits, edit{from, to, text})
	}
	return edits, nil
}

// lostWith adds the extensions that disappear with a block to what is lost.
func lostWith(what string, parts ...*node) string {
	var names []string
	for _, part := range parts {
		if extensions := part.get("extensions"); extensions != nil {
			for _, k := range extensions.keys {
				names = append(names, k.name)
			}
		}
	}
	if len(names) == 0 {
		return what
	}
	slices.Sort(names)
	return what + "; the extensions " + strings.Join(slices.Compact(names), ", ")
}

// codeAsText gives every code block whose info string starts with mcf- the info
// string text, also inside lists and quotations.
func codeAsText(source string) string {
	if !strings.Contains(source, "mcf-") {
		return source
	}
	type span struct{ from, to int }
	var infos []span
	_ = ast.Walk(blockParser.Parse(gmtext.NewReader([]byte(source))), func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if fence, ok := n.(*ast.FencedCodeBlock); ok && entering && fence.Info != nil {
			at := fence.Info.Segment
			if strings.HasPrefix(source[at.Start:at.Stop], "mcf-") {
				infos = append(infos, span{at.Start, at.Stop})
			}
		}
		return ast.WalkContinue, nil
	})
	for _, info := range slices.Backward(infos) {
		source = source[:info.from] + "text" + source[info.to:]
	}
	return source
}

// inserted prepares rich content that is written into an activity body. None of
// its lines is a container marker there, none of its code blocks a question, and
// one that is left open is closed, because it would swallow what follows.
func inserted(source string) string {
	lines := strings.Split(codeAsText(strings.TrimRight(source, " \t\n")), "\n")
	opens := editions[Candidate].newFences(lines)
	for i := 0; i < len(lines); i++ {
		if fence := opens(i); fence != nil {
			for i++; i < len(lines) && !fence.closes(lines[i]); i++ {
			}
			if i == len(lines) {
				lines = append(lines, strings.Repeat(string(fence.marker), fence.length))
			}
			continue
		}
		if line := lines[i]; line == ":::" || line == ":::mcf-activity" || line == ":::mcf-end" {
			lines[i] = "&#58;" + line[1:]
		}
	}
	return strings.Join(lines, "\n")
}

// bulletList writes the items of a list, further lines indented.
func bulletList(items []string) string {
	var lines []string
	for _, item := range items {
		lines = append(lines, "- "+strings.ReplaceAll(strings.TrimRight(item, " \t\n"), "\n", "\n  "))
	}
	return strings.Join(lines, "\n")
}

// paragraphs collects Markdown blocks and leaves out empty ones.
type paragraphs []string

func (p *paragraphs) add(prefix, text, suffix string) {
	if text = strings.TrimRight(text, " \t\n"); !blankText(text) {
		*p = append(*p, prefix+text+suffix)
	}
}

// rich adds rich content.
func (p *paragraphs) rich(prefix, text string) {
	if !blankText(text) {
		*p = append(*p, inserted(prefix+text))
	}
}

func (d *downleveler) figure(n *node, file string, f *Figure) ([]string, error) {
	var out paragraphs
	out.add("**", n.get("title").text(), "**")
	description := plainText11(n.get("description").text())
	fallback := n.get("fallback")
	image := fallback.get("image").text()
	target := image
	if image != "" && !strings.HasPrefix(image, "asset:") {
		target = relativePath(path.Dir(file), path.Clean(image))
	}
	if image == "" && d.opt.Draw && f != nil {
		if drawing := f.SVG(); drawing != nil {
			name, err := d.freeName("assets/figures/" + strings.TrimSuffix(path.Base(file), path.Ext(file)) + "-" + f.id)
			if err != nil {
				return nil, err
			}
			d.out.Files[name] = drawing
			target = relativePath(path.Dir(file), name)
		}
	}
	if target != "" {
		if strings.ContainsAny(target, " \t()") {
			target = "<" + target + ">"
		}
		out.add("", "!["+description+"]("+target+")", "")
	} else {
		out.add("", description, "")
	}
	if table := fallback.get("table"); table != nil {
		columns := table.get("columns").items
		rows := []string{tableRow(columns), "| " + strings.Repeat("--- | ", len(columns)-1) + "--- |"}
		for _, row := range table.get("rows").items {
			rows = append(rows, tableRow(row.items))
		}
		out.add("", strings.Join(rows, "\n"), "")
	}
	out.rich("", fallback.get("text").text())
	out.rich("", n.get("caption").text())
	return out, nil
}

// freeName finds an unused package path for a drawing.
func (d *downleveler) freeName(name string) (string, error) {
	for i := 1; ; i++ {
		candidate := name + ".svg"
		if i > 1 {
			candidate = fmt.Sprintf("%s-%d.svg", name, i)
		}
		_, found, err := d.files.stat(candidate)
		if err != nil {
			return "", err
		}
		if _, used := d.out.Files[candidate]; !found && !used {
			return candidate, nil
		}
	}
}

var lineBreak = regexp.MustCompile(`\r?\n`)

func tableRow(cells []*node) string {
	var out strings.Builder
	out.WriteString("|")
	for _, cell := range cells {
		text := strings.TrimRight(cell.text(), " \t\n")
		if cell.kind == kindNumber {
			text = scriptNumber(cell.num)
		}
		out.WriteString(" " + strings.ReplaceAll(lineBreak.ReplaceAllString(text, " "), "|", `\|`) + " |")
	}
	return out.String()
}

func (d *downleveler) steps(n *node, figures map[string]*Figure) []string {
	var out paragraphs
	out.add("**", n.get("title").text(), "**")
	out.rich("", n.get("introduction").text())
	for i, step := range n.get("steps").items {
		name := "**Step " + strconv.Itoa(i+1)
		if !blankText(step.get("title").text()) {
			out.add(name+": ", step.get("title").text(), "**")
		} else {
			out = append(out, name+"**")
		}
		out.rich("", step.get("content").text())
		out.rich("*Hint:* ", step.get("hint").text())
		check := step.get("check")
		if check == nil {
			continue
		}
		out.rich("*Check:* ", check.get("prompt").text())
		var bullets []string
		for _, name := range []string{"options", "premises", "responses", "items"} {
			for _, item := range check.get(name).list() {
				bullets = append(bullets, item.get("text").text())
			}
		}
		if len(bullets) > 0 {
			out.rich("", bulletList(bullets))
		}
		out.rich("*Answer:* ", answerText(check, figures[check.get("figure").text()]))
		out.rich("", check.get("explanation").text())
	}
	out.rich("", n.get("conclusion").text())
	return out
}

// answerText describes the answer of an automatically evaluated question
// (section 36.3).
func answerText(q *node, f *Figure) string {
	answer := q.get("answer")
	texts := func(list string, ids []string, separator string) string {
		var out []string
		for _, id := range ids {
			for _, item := range q.get(list).list() {
				if item.get("id").text() == id {
					out = append(out, strings.TrimRight(item.get("text").text(), " \t\n"))
				}
			}
		}
		return strings.Join(out, separator)
	}
	switch q.get("type").text() {
	case "multiple_choice", "multiple_select":
		chosen := setOf(append(stringList(answer.value()), answer.text()))
		var ids []string
		for _, option := range q.get("options").list() {
			if id := option.get("id").text(); chosen[id] {
				ids = append(ids, id)
			}
		}
		return texts("options", ids, "; ")
	case "true_false":
		if answer.bool {
			return "True"
		}
		return "False"
	case "numeric":
		if unit := q.get("unit").text(); unit != "" {
			return scriptNumber(answer.num) + " " + plainText11(unit)
		}
		return scriptNumber(answer.num)
	case "short_answer":
		if answers := q.get("answers").list(); len(answers) > 0 {
			return plainText11(answers[0].text())
		}
		return plainText11(answer.text())
	case "matching":
		var pairs []string
		for _, premise := range q.get("premises").list() {
			id := premise.get("id").text()
			pairs = append(pairs, texts("premises", []string{id}, "")+" → "+texts("responses", []string{answer.get(id).text()}, ""))
		}
		return strings.Join(pairs, "; ")
	case "ordering":
		return texts("items", stringList(answer.value()), " → ")
	case "expression":
		return codeSpan(entryText(answer))
	case "matrix":
		var rows []string
		for _, row := range answer.list() {
			var entries []string
			for _, entry := range row.list() {
				entries = append(entries, entryText(entry))
			}
			rows = append(rows, strings.Join(entries, ", "))
		}
		return codeSpan("[" + strings.Join(rows, "; ") + "]")
	case "manipulative":
		var pairs []string
		if f == nil {
			break
		}
		for _, p := range f.parameters {
			if value := answer.get(p.name); value != nil {
				text := scriptNumber(value.num)
				if value.kind == kindBool {
					text = strconv.FormatBool(value.bool)
				}
				pairs = append(pairs, p.name+" = "+text)
			}
		}
		return strings.Join(pairs, ", ")
	}
	return ""
}

func entryText(n *node) string {
	if n.kind == kindNumber {
		return scriptNumber(n.num)
	}
	return n.text()
}

// question converts one question (section 36.4). It returns nil when the
// question can stay as it is.
func (d *downleveler) question(n *node, file string, f *Figure) *node {
	id, kind := n.get("id").text(), n.get("type").text()
	convert := func(to string, fields ...string) *node {
		out := &node{kind: kindMap}
		for _, name := range append([]string{"id", "type", "prompt", "hint", "required", "learning_outcomes", "extensions"}, fields...) {
			if value := n.get(name); value != nil {
				out.set(name, value)
			}
		}
		out.get("type").str = to
		return out
	}
	text := func(s string) *node { return &node{kind: kindString, str: s} }
	explain := func(out *node, blocks paragraphs) {
		blocks.add("", n.get("explanation").text(), "")
		if len(blocks) > 0 {
			out.set("explanation", text(strings.Join(blocks, "\n\n")))
		}
	}
	var prompt paragraphs // of the types that add something to it
	prompt.rich("", n.get("prompt").text())
	switch kind {
	case "expression", "matrix", "manipulative":
		answer := answerText(n, f)
		out := convert("open_response")
		out.set("points", &node{kind: kindNumber})
		explain(out, paragraphs{"**Answer:** " + answer})
		d.lost(file, id, kind, "automatic evaluation")
		return out
	case "observation":
		out := convert("open_response")
		out.set("points", &node{kind: kindNumber})
		var columns []string
		for _, column := range n.get("columns").list() {
			line := strings.TrimRight(column.get("label").text(), " \t\n")
			if unit := column.get("unit").text(); unit != "" {
				line += " (" + plainText11(unit) + ")"
			}
			columns = append(columns, line)
		}
		prompt = append(prompt, "*Record:*", bulletList(columns))
		out.set("prompt", text(strings.Join(prompt, "\n\n")))
		explain(out, nil)
		d.lost(file, id, kind, "structured response")
		return out
	case "code":
		out := convert("essay", "points", "evaluation")
		if !out.has("evaluation") {
			out.set("evaluation", text(EvaluationManual))
		}
		prompt = append(prompt, "*Language:* "+plainText11(n.get("language").text()))
		if starter := n.get("starter").text(); !blankText(starter) {
			prompt = append(prompt, codeBlock(starter))
		}
		if tests := n.get("tests").list(); len(tests) > 0 {
			var bullets []string
			for _, test := range tests {
				var parts []string
				if description := strings.TrimRight(test.get("description").text(), " \t\n"); description != "" {
					parts = append(parts, description)
				}
				if input := test.get("input"); input != nil {
					parts = append(parts, "input "+testText(input.text()))
				}
				parts = append(parts, "expected "+testText(test.get("expected").text()))
				bullets = append(bullets, strings.Join(parts, "; "))
			}
			prompt = append(prompt, "*Tests:*", bulletList(bullets))
		}
		out.set("prompt", text(strings.Join(prompt, "\n\n")))
		var solution paragraphs
		if source := n.get("solution").text(); !blankText(source) {
			solution = paragraphs{"**Solution:**", codeBlock(source)}
		}
		explain(out, solution)
		d.lost(file, id, kind, "structured response")
		return out
	}
	if !n.has("feedback_cases") && !n.has("figure") {
		return nil
	}
	out := &node{kind: kindMap, keys: slices.Clone(n.keys), items: slices.Clone(n.items)}
	out.remove("feedback_cases")
	out.remove("figure")
	d.lost(file, id, kind, "feedback_cases or figure link")
	return out
}

// testText writes a string of a test in one line.
func testText(s string) string {
	if s == "" {
		return "(empty)"
	}
	return codeSpan(lineBreak.ReplaceAllString(s, `\n`))
}

// longestRun returns the length of the longest run of backticks.
func longestRun(s string) int {
	longest, run := 0, 0
	for i := range len(s) {
		if s[i] == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return longest
}

// codeSpan writes text that is not empty as a code span. A space at each side
// keeps a backtick or a space at the ends.
func codeSpan(s string) string {
	fence := strings.Repeat("`", longestRun(s)+1)
	if strings.ContainsRune("` ", rune(s[0])) || strings.ContainsRune("` ", rune(s[len(s)-1])) {
		s = " " + s + " "
	}
	return fence + s + fence
}

func codeBlock(s string) string {
	fence := strings.Repeat("`", max(3, longestRun(s)+1))
	return fence + "\n" + strings.TrimRight(s, "\n") + "\n" + fence
}

var (
	whitespaceRun = regexp.MustCompile(`[\s\x{85}\p{Z}]+`)
	plainEscapes  = regexp.MustCompile("[\\\\`*_\\[\\]<>$#|~&]")
)

// plainText11 writes plain text as Markdown (section 36.1).
func plainText11(s string) string {
	return plainEscapes.ReplaceAllString(whitespaceRun.ReplaceAllString(s, " "), `\$0`)
}

// scriptNumber writes a number as ECMAScript's Number.prototype.toString does.
func scriptNumber(v float64) string {
	if v == 0 {
		return "0"
	}
	if size := math.Abs(v); size >= 1e-6 && size < 1e21 {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(v, 'e', -1, 64), "e")
	return mantissa + "e" + exponent[:1] + strings.TrimLeft(exponent[1:], "0")
}

// relativePath returns target as seen from a directory, both package paths.
func relativePath(directory, target string) string {
	from := strings.Split(directory, "/")
	if directory == "." {
		from = nil
	}
	to := strings.Split(target, "/")
	for len(from) > 0 && len(to) > 1 && from[0] == to[0] {
		from, to = from[1:], to[1:]
	}
	return strings.Repeat("../", len(from)) + strings.Join(to, "/")
}
