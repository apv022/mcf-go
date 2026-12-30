package mcf

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

const manifestFile = "manifest.yaml"

// edition holds what differs between MCF versions. Dispatch is by the exact
// version string, and nothing outside this table names a version.
type edition struct {
	version       string
	schemas       string // directory of the schemas under schemas/
	activityTypes []string
	questionTypes []string
	fences        map[string]bool // info strings that are not ordinary code

	// legacy selects MCF 1.0. Its text asks only for valid YAML, so aliases are
	// allowed; it defines no lexical grammar, so marker lines may have trailing
	// whitespace; its paths may contain "." and ".." inside the package; it has
	// only courses, no asset references and no evaluation modes; and other
	// compilers fixed the blank lines in its normalized content.
	legacy bool

	// blocks selects what MCF 1.2 adds: activities have ordered blocks with
	// figures and worked examples (sections 28 and 31); plain YAML scalars have
	// fewer special forms (4); only backtick fences of the body itself are MCF
	// fences (10); and a fault stops the checks that depend on it (37.1).
	blocks bool

	// bodyFences selects only the rule for fences of blocks.
	bodyFences bool

	questionSchema func(questionType string) *schema
}

var editions = map[string]*edition{
	"1.0": {
		version:       "1.0",
		schemas:       "1.0",
		activityTypes: []string{"notes", "practice", "assessment"},
		questionTypes: []string{"multiple_choice", "multiple_select", "true_false", "numeric", "short_answer", "essay"},
		fences:        map[string]bool{"mcf-question": true},
		legacy:        true,
		questionSchema: func(questionType string) *schema {
			return schemaFor("local/question-1.0.schema.json#" + questionType)
		},
	},
	"1.1": {
		version:       "1.1",
		schemas:       "1.1",
		activityTypes: []string{"notes", "practice", "assessment", "assignment"},
		questionTypes: []string{"multiple_choice", "multiple_select", "true_false", "numeric", "short_answer", "essay", "open_response", "matching", "ordering"},
		fences:        map[string]bool{"mcf-question": true, "mcf-question-ref": true},
		questionSchema: func(questionType string) *schema {
			return schemaFor("1.1/question.schema.json#" + map[string]string{
				"multiple_choice": "multipleChoice", "multiple_select": "multipleSelect",
				"true_false": "trueFalse", "numeric": "numeric", "short_answer": "shortAnswer",
				"essay": "essay", "open_response": "openResponse", "matching": "matching", "ordering": "ordering",
			}[questionType])
		},
	},
	Candidate: {
		version:       Candidate,
		schemas:       "1.2",
		activityTypes: []string{"notes", "practice", "assessment", "assignment"},
		questionTypes: []string{"multiple_choice", "multiple_select", "true_false", "numeric", "short_answer", "essay", "open_response", "matching", "ordering", "expression", "matrix", "manipulative", "observation", "code"},
		fences:        map[string]bool{"mcf-question": true, "mcf-question-ref": true, "mcf-figure": true, "mcf-steps": true},
		blocks:        true,
		questionSchema: func(questionType string) *schema {
			return schemaFor("1.2/question.schema.json#" + firstText(map[string]string{
				"multiple_choice": "multipleChoice", "multiple_select": "multipleSelect", "true_false": "trueFalse",
				"short_answer": "shortAnswer", "open_response": "openResponse",
			}[questionType], questionType))
		},
	},
}

// Candidate is the version string of the MCF 1.2 release candidate. A stable 1.2
// will be another version.
const Candidate = "1.2-rc.1"

var packageKinds = map[string]string{ // kind to manifest schema definition
	KindCourse: "course", KindModule: "module", KindLesson: "lesson",
	KindQuestionBank: "questionBank", KindAssetCollection: "assetCollection",
}

func (e *edition) schema(name string) *schema {
	return schemaFor(e.schemas + "/" + name + ".schema.json")
}

// parser validates one package and builds its model.
type parser struct {
	ctx       context.Context
	limits    Limits
	supported []string
	diags     *collector
	prefix    string // prepended to file names of other package-set members

	files   *files
	edition *edition
	rubrics map[string]bool // package scope
	assets  map[string]bool

	assetFiles map[string]string // asset ID to its file, if that exists
	errors     int               // error diagnostics reported so far
	work       int               // operations left for evaluating figures and questions
	err        error             // first operational failure

	lineSearch int // see yamlProfile.search

	// Positions that later checks need and the model does not keep.
	idAt            position
	relationshipsAt []position
	referencesAt    map[referenceKey]position
	lessonsAt       map[string]position // lesson file to its id field
}

type position struct{ line, column int }

func positionOf(n *node) position {
	if n == nil {
		return position{}
	}
	return position{n.line, n.column}
}

// referenceKey names the index-th question reference of an activity.
type referenceKey struct {
	file, activity string
	index          int
}

// report adds a diagnostic at a node. at may be nil.
func (p *parser) report(code, file string, at *node, object, format string, args ...any) {
	line, column := 0, 0
	if at != nil {
		line, column = at.line, at.column
	}
	p.reportAt(code, file, line, column, object, format, args...)
}

func (p *parser) reportAt(code, file string, line, column int, object, format string, args ...any) {
	if severityOf(code) == SeverityError {
		p.errors++
	}
	p.diags.add(Diagnostic{Code: code, Message: fmt.Sprintf(format, args...), File: p.prefix + file, Line: line, Column: column, ObjectID: object})
}

// validate applies a schema and reports whether the value satisfies it.
func (p *parser) validate(s *schema, n *node, code, file, object string) bool {
	var found []violation
	s.check(n, "", code, &found)
	for _, v := range found {
		p.reportAt(v.code, file, v.line, v.column, object, "%s", v.message)
	}
	return len(found) == 0
}

func (p *parser) yamlProfile() yamlProfile {
	return yamlProfile{maxDepth: p.limits.YAMLDepth, maxNodes: p.limits.YAMLNodes, aliases: p.edition != nil && p.edition.legacy, plain: p.edition != nil && p.edition.blocks, search: &p.lineSearch}
}

// yaml parses text that must hold one mapping. code is the diagnostic for text
// that does not.
func (p *parser) yaml(text string, firstLine int, code, file string) *node {
	n, err := parseYAML(text, firstLine, p.yamlProfile())
	if err != nil {
		switch {
		case err.duplicate && code != "MCF_FIGURE_YAML_INVALID" && code != "MCF_STEPS_INVALID":
			code = "MCF_YAML_DUPLICATE_KEY"
		case err.limit:
			code = "MCF_SECURITY_POLICY_REJECTED"
		}
		p.reportAt(code, file, err.line, err.column, "", "%s", err.message)
		return nil
	}
	if n.kind != kindMap {
		if code == "MCF_YAML_INVALID" {
			code = "MCF_SCHEMA_INVALID"
		}
		p.report(code, file, n, "", "expected a mapping, found %s", n.kind)
		return nil
	}
	return n
}

// read returns a source file, reporting missing under the given code.
func (p *parser) read(file, missing string) ([]byte, bool) {
	data, err := p.files.read(file, p.limits.SourceBytes)
	switch {
	case err == nil:
		return data, true
	case errors.Is(err, fs.ErrNotExist):
		p.reportAt(missing, file, 0, 0, "", "file does not exist")
	case errors.Is(err, errTooLarge):
		p.reportAt("MCF_SECURITY_POLICY_REJECTED", file, 0, 0, "", "file is larger than %d bytes", p.limits.SourceBytes)
	default:
		p.fail(err)
	}
	return nil, false
}

func (p *parser) fail(err error) {
	if p.err == nil {
		p.err = err
	}
}

func (p *parser) parse(src Source, expected string) (*Package, error) {
	var err error
	p.files, err = src.open(p.ctx, p.limits, func(d Diagnostic) {
		d.File = p.prefix + d.File
		p.diags.add(d)
	})
	if err != nil || p.files == nil {
		return nil, err
	}
	p.lineSearch = maxLineSearch
	p.work = p.limits.Operations
	pkg := p.manifest(expected)
	if p.err != nil {
		return nil, p.err
	}
	return pkg, p.ctx.Err()
}

func (p *parser) manifest(expected string) *Package {
	data, ok := p.read(manifestFile, "MCF_PACKAGE_ENTRY_MISSING")
	if !ok {
		return nil
	}
	// The version decides which YAML rules apply, so look for it under the most
	// permissive ones first and parse again if they turn out to be stricter.
	p.edition = &edition{legacy: true}
	n := p.yaml(string(data), 1, "MCF_YAML_INVALID", manifestFile)
	if n == nil {
		return nil
	}
	version := n.get("mcf")
	p.edition = editions[version.text()]
	if p.edition == nil {
		switch {
		case version == nil:
			p.report("MCF_VERSION_UNSUPPORTED", manifestFile, n, "", "the manifest does not declare an mcf version")
		case version.kind == kindNumber:
			p.report("MCF_VERSION_UNSUPPORTED", manifestFile, version, "", "the mcf version must be a quoted string")
		default:
			p.report("MCF_VERSION_UNSUPPORTED", manifestFile, version, "", "MCF version %q is not supported", clip(version.text()))
		}
		return nil
	}
	if expected != "" && expected != p.edition.version {
		p.report("MCF_VERSION_UNSUPPORTED", manifestFile, version, "", "expected MCF %s, but the package declares %s", expected, p.edition.version)
		return nil
	}
	if !p.edition.legacy {
		if n = p.yaml(string(data), 1, "MCF_YAML_INVALID", manifestFile); n == nil {
			return nil
		}
	}

	if p.files.written != nil {
		// Downlevel checks its own output, in which text inside an HTML block that looks
		// like a question fence stays as the author wrote it.
		strict := *p.edition
		strict.bodyFences = true
		p.edition = &strict
	}

	pkg := &Package{Kind: KindCourse}
	shape := p.edition.schema("manifest")
	if !p.edition.legacy {
		if n.has("kind") {
			pkg.Kind = n.get("kind").text()
		}
		if packageKinds[pkg.Kind] == "" {
			p.report("MCF_PACKAGE_KIND_UNSUPPORTED", manifestFile, n.get("kind"), "", "package kind %q is not supported", clip(pkg.Kind))
			return nil
		}
		shape = schemaFor(p.edition.schemas + "/manifest.schema.json#" + packageKinds[pkg.Kind])
	}
	id := n.get("id").text()
	p.validate(shape, n, "MCF_SCHEMA_INVALID", manifestFile, id)
	if p.extensions(n, manifestFile, id) {
		return nil
	}
	p.decode(n, pkg, manifestFile, "chapters", "lessons")
	p.idAt = positionOf(n.get("id"))
	for _, relationship := range n.get("relationships").list() {
		p.relationshipsAt = append(p.relationshipsAt, positionOf(relationship))
	}
	p.referencesAt = map[referenceKey]position{}
	p.lessonsAt = map[string]position{}

	p.rubrics = p.checkRubrics(n.get("rubrics"), manifestFile)
	p.checkAssets(n.get("assets"))
	if cover := n.get("cover"); cover != nil && cover.kind == kindString {
		if !p.edition.legacy || !isRemote(cover.str) {
			p.resolve(".", cover, manifestFile, false)
		}
	}

	switch pkg.Kind {
	case KindCourse:
		pkg.Chapters = p.chapters(n)
	case KindModule:
		pkg.Lessons = []Lesson{}
		for _, entry := range n.get("lessons").list() {
			if source := entry.get("source"); source.text() != "" {
				if file, ok := p.resolve(".", source, manifestFile, false); ok {
					pkg.Lessons = append(pkg.Lessons, p.lesson(file))
				}
			}
		}
		p.uniqueLessons(pkg)
	case KindLesson:
		if entry := n.get("entry"); entry.text() != "" {
			if file, ok := p.resolve(".", entry, manifestFile, false); ok {
				lesson := p.lesson(file)
				pkg.Lesson = &lesson
			}
		}
	case KindQuestionBank:
		pkg.Questions = []Question{}
		if entry := n.get("entry"); entry.text() != "" {
			if file, ok := p.resolve(".", entry, manifestFile, false); ok {
				p.bank(pkg, file)
			}
		}
	}
	return pkg
}

// decode copies a validated node into a model struct through JSON, whose field
// names are the source field names. Problems it finds in already invalid source
// are not reported again.
func (p *parser) decode(n *node, into any, file string, skip ...string) {
	value := n.value().(map[string]any)
	for _, name := range skip {
		delete(value, name)
	}
	data, err := json.Marshal(value)
	if err == nil {
		err = json.Unmarshal(data, into)
	}
	if err != nil && !p.diags.failed {
		// The schema allows integers of any size; the model does not.
		p.report("MCF_SECURITY_POLICY_REJECTED", file, n, "", "a number is out of range: %v", err)
	}
}

// resolve checks a path that is relative to directory base and returns it
// relative to the package root.
func (p *parser) resolve(base string, n *node, file string, directory bool) (string, bool) {
	if n.kind != kindString {
		return "", false
	}
	target := n.str
	code := pathProblem(target)
	if p.edition.legacy {
		code = ""
		switch target = path.Join(base, n.str); {
		case n.str == "" || strings.ContainsAny(n.str, "\\\x00") || path.IsAbs(n.str) || hasDrive(n.str):
			code = "MCF_PATH_INVALID"
		case target == ".." || strings.HasPrefix(target, "../"):
			code = "MCF_PATH_TRAVERSAL"
		}
	} else if code == "" {
		target = path.Join(base, n.str)
	}
	if code != "" {
		if !p.diags.has(code, p.prefix+file, n.line, n.column) { // the schema may have said so
			p.report(code, file, n, "", "%q is not a permitted package path", clip(n.str))
		}
		return "", false
	}
	return target, p.exists(target, n, file, directory)
}

func (p *parser) exists(target string, n *node, file string, directory bool) bool {
	isDirectory, found, err := p.files.stat(target)
	if errors.Is(err, errEscapes) {
		p.report("MCF_PATH_TRAVERSAL", file, n, "", "%q: %v", clip(target), err)
		return false
	}
	if err != nil {
		p.fail(err)
		return false
	}
	what := "file"
	if directory {
		what = "directory"
	}
	if !found || isDirectory != directory {
		p.report("MCF_FILE_MISSING", file, n, "", "%s %q does not exist", what, clip(target))
		return false
	}
	return true
}

func (p *parser) chapters(n *node) []Chapter {
	chapters := []Chapter{}
	ids := map[string]bool{}
	for _, entry := range n.get("chapters").list() {
		source := entry.get("source")
		if source.text() == "" {
			continue
		}
		directory, ok := p.resolve(".", source, manifestFile, true)
		if !ok {
			continue
		}
		if !strings.HasPrefix(directory, "chapters/") {
			p.report("MCF_PATH_INVALID", manifestFile, source, "", "a chapter source must be a directory under chapters/")
			continue
		}
		file := directory + "/chapter.yaml"
		data, ok := p.read(file, "MCF_PACKAGE_ENTRY_MISSING")
		if !ok {
			continue
		}
		c := p.yaml(string(data), 1, "MCF_YAML_INVALID", file)
		if c == nil {
			continue
		}
		chapter := Chapter{Lessons: []Lesson{}}
		id := c.get("id").text()
		p.validate(p.edition.schema("chapter"), c, "MCF_SCHEMA_INVALID", file, id)
		if ids[id] {
			p.report("MCF_ID_DUPLICATE", file, c.get("id"), id, "chapter ID %q is already used in this course", clip(id))
		}
		ids[id] = id != ""
		if p.extensions(c, file, id) {
			continue
		}
		p.decode(c, &chapter, file, "lessons")
		chapter.Source = source.str
		for _, reference := range c.get("lessons").list() {
			if reference.text() == "" {
				continue
			}
			if lessonFile, ok := p.resolve(directory, reference, file, false); ok {
				if !strings.HasPrefix(lessonFile, directory+"/lessons/") {
					p.report("MCF_PATH_INVALID", file, reference, id, "a lesson must be a .mcf file under lessons/")
					continue
				}
				chapter.Lessons = append(chapter.Lessons, p.lesson(lessonFile))
			}
		}
		chapters = append(chapters, chapter)
	}
	p.uniqueLessons(&Package{Chapters: chapters})
	return chapters
}

func (p *parser) uniqueLessons(pkg *Package) {
	seen := map[string]string{}
	for _, lesson := range pkg.AllLessons() {
		if other, ok := seen[lesson.ID]; ok && lesson.ID != "" {
			at := p.lessonsAt[lesson.Source]
			p.reportAt("MCF_ID_DUPLICATE", lesson.Source, at.line, at.column, lesson.ID, "lesson ID %q is already used by %s", clip(lesson.ID), other)
		}
		seen[lesson.ID] = lesson.Source
	}
}

// bankHeader is the question-bank schema without its question items, which are
// checked one by one under question codes.
func bankHeader(e *edition) *schema {
	bank := *e.schema("question-bank")
	bank.Properties = maps.Clone(bank.Properties)
	questions := *bank.Properties["questions"]
	questions.Items = nil
	bank.Properties["questions"] = &questions
	return &bank
}

func (p *parser) bank(pkg *Package, file string) {
	data, ok := p.read(file, "MCF_FILE_MISSING")
	if !ok {
		return
	}
	n := p.yaml(string(data), 1, "MCF_YAML_INVALID", file)
	if n == nil {
		return
	}
	id := n.get("id").text()
	p.validate(bankHeader(p.edition), n, "MCF_SCHEMA_INVALID", file, id)
	if p.extensions(n, file, id) {
		return
	}
	pkg.Bank = new(Bank)
	p.decode(n, pkg.Bank, file, "questions")
	ids := map[string]bool{}
	for _, item := range n.get("questions").list() {
		if q := p.question(item, file, ids, nil); q != nil {
			pkg.Questions = append(pkg.Questions, *q)
		}
	}
}

// extensions reports unsupported extensions of an object. It returns true when
// one of them is required, which ends processing of that object.
func (p *parser) extensions(n *node, file, object string) (stop bool) {
	extensions := n.get("extensions")
	if extensions == nil || extensions.kind != kindMap {
		return false
	}
	for i, k := range extensions.keys {
		required := extensions.items[i].get("required")
		if slices.Contains(p.supported, k.name) || required == nil || required.kind != kindBool {
			continue
		}
		if required.bool {
			stop = true
			p.reportAt("MCF_EXTENSION_REQUIRED_UNSUPPORTED", file, k.line, k.column, object, "required extension %q is not supported", clip(k.name))
		} else {
			p.reportAt("MCF_EXTENSION_OPTIONAL_UNSUPPORTED", file, k.line, k.column, object, "optional extension %q is preserved but not interpreted", clip(k.name))
		}
	}
	return stop
}

// checkRubrics applies the rubric rules that the schema cannot express and
// returns the declared IDs.
func (p *parser) checkRubrics(n *node, file string) map[string]bool {
	ids := p.uniqueIDs(n.list(), "MCF_ID_DUPLICATE", file, "", "rubric")
	for _, rubric := range n.list() {
		object := rubric.get("id").text()
		p.richText(rubric.get("description"), file, object)
		criteria := rubric.get("criteria").list()
		p.uniqueIDs(criteria, "MCF_ID_DUPLICATE", file, object, "criterion")
		for _, criterion := range criteria {
			p.richText(criterion.get("description"), file, object)
			levels := criterion.get("levels").list()
			p.uniqueIDs(levels, "MCF_ID_DUPLICATE", file, object, "level")
			points := map[float64]bool{}
			for _, level := range levels {
				p.richText(level.get("description"), file, object)
				value := level.get("points")
				if value == nil || value.kind != kindNumber {
					continue
				}
				if points[value.num] {
					p.report("MCF_RUBRIC_INVALID", file, value, object, "two levels of one criterion have the same points (%v)", value.num)
				}
				points[value.num] = true
			}
		}
	}
	return ids
}

// uniqueIDs reports repeated id fields and returns the set of IDs.
func (p *parser) uniqueIDs(items []*node, code, file, object, what string) map[string]bool {
	seen := map[string]bool{}
	for _, item := range items {
		id := item.get("id").text()
		if id == "" {
			continue
		}
		if seen[id] {
			p.report(code, file, item.get("id"), object, "%s ID %q occurs more than once", what, clip(id))
		}
		seen[id] = true
	}
	return seen
}

func (p *parser) checkAssets(n *node) {
	p.assets = p.uniqueIDs(n.list(), "MCF_ID_DUPLICATE", manifestFile, "", "asset")
	check := func(resource *node) (string, bool) {
		source := resource.get("source")
		if source.text() == "" || pathProblem(source.str) != "" {
			return "", false // reported by the schema
		}
		return p.resolve(".", source, manifestFile, false)
	}
	p.assetFiles = map[string]string{}
	for _, asset := range n.list() {
		file, ok := check(asset)
		if ok {
			p.assetFiles[asset.get("id").text()] = file
			p.integrity(asset, file)
		}
		check(asset.get("transcript"))
		check(asset.get("audio_description"))
		for _, resource := range slices.Concat(asset.get("captions").list(), asset.get("alternates").list()) {
			check(resource)
		}
	}
}

func (p *parser) integrity(asset *node, file string) {
	declared := asset.get("integrity")
	algorithm, encoded, _ := strings.Cut(declared.text(), "-")
	newHash, ok := map[string]func() hash.Hash{"sha256": sha256.New, "sha384": sha512.New384, "sha512": sha512.New}[algorithm]
	if !ok {
		return // absent, or reported by the schema
	}
	f, err := p.files.fsys.Open(file)
	if err != nil {
		p.fail(err)
		return
	}
	defer f.Close()
	digest := newHash()
	if _, err := io.Copy(digest, contextReader{p.ctx, f}); err != nil {
		p.fail(err)
		return
	}
	expected, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || !bytes.Equal(expected, digest.Sum(nil)) {
		id := asset.get("id").text()
		p.report("MCF_ASSET_INTEGRITY_MISMATCH", manifestFile, declared, id, "the bytes of %q do not match the declared integrity", clip(file))
	}
}

func (p *parser) lesson(file string) Lesson {
	lesson := Lesson{Source: file, Activities: []Activity{}}
	if err := p.ctx.Err(); err != nil {
		p.fail(err)
	}
	if p.err != nil {
		return lesson
	}
	data, ok := p.read(file, "MCF_FILE_MISSING")
	if !ok {
		return lesson
	}
	const frontInvalid = "MCF_LESSON_FRONTMATTER_INVALID"
	if !utf8.Valid(data) {
		p.reportAt(frontInvalid, file, invalidUTF8Line(string(data)), 0, "", "source is not valid UTF-8")
		return lesson
	}
	lexed, problems := lexLesson(string(data), p.edition)
	for _, problem := range problems {
		p.reportAt(problem.code, file, problem.line, 0, "", "%s", problem.message)
	}
	if lexed == nil {
		return lesson
	}
	front := p.yaml(lexed.front, 2, frontInvalid, file)
	if front == nil {
		return lesson
	}
	id := front.get("id").text()
	p.validate(p.edition.schema("lesson-frontmatter"), front, frontInvalid, file, id)
	if p.extensions(front, file, id) {
		return lesson
	}
	p.decode(front, &lesson, file)
	p.lessonsAt[file] = positionOf(front.get("id"))

	scope := &lessonScope{
		file: file, rubrics: p.checkRubrics(front.get("rubrics"), file), activities: map[string]bool{}, questions: map[string]bool{},
		blockIDs: map[string]bool{}, figures: map[string]*Figure{}, checks: map[string]bool{},
	}
	for i := range lexed.activities {
		if activity := p.activity(&lexed.activities[i], scope); activity != nil {
			lesson.Activities = append(lesson.Activities, *activity)
		}
	}
	for _, check := range scope.later {
		check()
	}
	for i := range lesson.Activities {
		for j := range lesson.Activities[i].Questions {
			q := &lesson.Activities[i].Questions[j]
			q.figure = scope.figures[q.Figure]
		}
	}
	if len(lexed.activities) == 0 && len(problems) == 0 {
		p.reportAt("MCF_SCHEMA_INVALID", file, lexed.end, 0, id, "a lesson needs at least one activity")
	}
	if completion := front.get("completion"); completion != nil && !scope.stopped {
		p.checkCompletion(completion, scope, id, 1)
	}
	return lesson
}

// lessonScope tracks the names that references inside one lesson can use.
type lessonScope struct {
	file       string
	rubrics    map[string]bool
	activities map[string]bool
	questions  map[string]bool
	stopped    bool // an object was skipped, so its names are unknown

	// MCF 1.2 only.
	blocks         int                // figures and steps blocks so far
	blockIDs       map[string]bool    // which they share
	figures        map[string]*Figure // those whose shape is sound
	figuresUnknown bool               // a figure was skipped, so its ID is unknown
	checks         map[string]bool    // IDs of questions in steps, also in questions
	later          []func()           // checks that need every figure of the lesson
}

func (p *parser) checkRubricReference(n *node, scope *lessonScope, object string) {
	if id := n.text(); id != "" && !scope.rubrics[id] && !p.rubrics[id] {
		p.report("MCF_RUBRIC_REFERENCE_UNRESOLVED", scope.file, n, object, "rubric %q is not declared in the lesson or package", clip(id))
	}
}

const maxCompletionDepth = 8

func (p *parser) checkCompletion(n *node, scope *lessonScope, object string, depth int) {
	if depth > maxCompletionDepth {
		p.report("MCF_COMPLETION_INVALID", scope.file, n, object, "completion rules are nested more than %d levels deep", maxCompletionDepth)
		return
	}
	for _, name := range []string{"all", "any"} {
		for _, item := range n.get(name).list() {
			if item.has("all") || item.has("any") {
				p.checkCompletion(item, scope, object, depth+1)
				continue
			}
			if target := item.get("activity"); target.text() != "" && !scope.activities[target.str] {
				p.report("MCF_COMPLETION_REFERENCE_UNRESOLVED", scope.file, target, object, "activity %q is not in this lesson", clip(target.str))
			}
			if target := item.get("question"); target.text() != "" && (!scope.questions[target.str] || scope.checks[target.str]) {
				p.report("MCF_COMPLETION_REFERENCE_UNRESOLVED", scope.file, target, object, "question %q is not in this lesson", clip(target.str))
			}
		}
	}
}

// activityHeader checks the fields of an activity header and returns its ID.
func (p *parser) activityHeader(header *node, file string) string {
	const invalid = "MCF_ACTIVITY_HEADER_INVALID"
	id := header.get("id").text()
	if kind := header.get("type"); kind.text() != "" && !slices.Contains(p.edition.activityTypes, kind.str) {
		p.report("MCF_ACTIVITY_TYPE_UNSUPPORTED", file, kind, id, "activity type %q is not supported", clip(kind.str))
		return id
	}
	p.validate(p.edition.schema("activity"), header, invalid, file, id)
	if low, high := header.get("submission").get("minimum_files"), header.get("submission").get("maximum_files"); low != nil && high != nil && low.num > high.num {
		p.report(invalid, file, low, id, "minimum_files is greater than maximum_files")
	}
	return id
}

func (p *parser) activity(lexed *lexedActivity, scope *lessonScope) *Activity {
	file := scope.file
	header := p.yaml(lexed.header, lexed.headerLine, "MCF_ACTIVITY_HEADER_INVALID", file)
	if header == nil {
		scope.stopped = true
		return nil
	}
	id := p.activityHeader(header, file)
	if id != "" {
		if scope.activities[id] {
			p.report("MCF_ID_DUPLICATE", file, header.get("id"), id, "activity ID %q is already used in this lesson", clip(id))
		}
		scope.activities[id] = true
	}
	if p.extensions(header, file, id) {
		scope.stopped = true
		return nil
	}
	activity := &Activity{Questions: []Question{}}
	if p.edition.fences["mcf-question-ref"] {
		activity.QuestionReferences = []Reference{}
	}
	p.decode(header, activity, file)
	p.checkRubricReference(header.get("rubric"), scope, id)

	body, bodyLine := lexed.body, lexed.bodyLine
	if p.edition.legacy { // the established 1.0 model starts at the first text
		for len(body) > 1 && strings.TrimSpace(body[0]) == "" {
			body, bodyLine = body[1:], bodyLine+1
		}
	}
	var content []string
	count := 0
	add := func(b Block) {
		if p.edition.blocks {
			activity.Blocks = append(activity.Blocks, b)
		}
	}
	if p.edition.blocks {
		activity.Blocks = []Block{}
	}
	for _, b := range splitBlocks(body, bodyLine, p.edition) {
		switch b.fence {
		case "":
			content = append(content, b.text)
			p.richReferences(b.text, file, id, b.line, 0)
			if text := trimBlankLines(b.text); text != "" {
				add(Block{Kind: BlockMarkdown, Content: text})
			}
		case "mcf-question":
			count++
			n := p.yaml(b.text, b.line, "MCF_QUESTION_YAML_INVALID", file)
			if n == nil {
				scope.stopped = true
				continue
			}
			q := p.question(n, file, scope.questions, scope)
			if q == nil {
				continue
			}
			activity.Questions = append(activity.Questions, *q)
			content = append(content, p.placeholder(questionPlaceholder(q))...)
			add(Block{Kind: BlockQuestion, ID: q.ID})
		case "mcf-question-ref":
			count++
			n := p.yaml(b.text, b.line, "MCF_QUESTION_YAML_INVALID", file)
			if n == nil {
				scope.stopped = true
				continue
			}
			if !p.validate(p.edition.schema("question-ref"), n, "MCF_QUESTION_FIELDS_INVALID", file, id) || p.extensions(n, file, id) {
				scope.stopped = true
				continue
			}
			var reference Reference
			p.decode(n, &reference, file)
			p.referencesAt[referenceKey{file, activity.ID, len(activity.QuestionReferences)}] = positionOf(n)
			activity.QuestionReferences = append(activity.QuestionReferences, reference)
			content = append(content, p.placeholder(referencePlaceholder(reference))...)
			add(Block{Kind: BlockQuestionReference, Bank: reference.Bank, Question: reference.Question})
		case "mcf-figure", "mcf-steps":
			if scope.blocks++; scope.blocks > maxBlocks {
				scope.figuresUnknown = true
				if scope.blocks == maxBlocks+1 {
					p.reportAt("MCF_FIGURE_LIMIT_EXCEEDED", file, b.line-1, 0, id, "the lesson has more than %d figures and worked examples", maxBlocks)
				}
				continue
			}
			block, figure := p.steps, b.fence == "mcf-figure"
			if figure {
				block = p.figure
			}
			if result := block(b, scope); result != nil {
				content = append(content, blockPlaceholder(result.Kind, result.ID))
				result.ID = ""
				add(*result)
			}
		}
	}
	activity.Content = strings.Join(content, "\n")
	if size := header.get("question_pool_size"); size != nil && size.kind == kindNumber && size.num > float64(count) {
		p.report("MCF_QUESTION_POOL_INVALID", file, size, id, "question_pool_size is %v, but the activity has %d question(s)", size.num, count)
	}
	return activity
}

// trimBlankLines removes the blank lines at both ends.
func trimBlankLines(text string) string {
	lines := strings.Split(text, "\n")
	blank := func(line string) bool { return strings.Trim(line, " \t") == "" }
	for len(lines) > 0 && blank(lines[0]) {
		lines = lines[1:]
	}
	for len(lines) > 0 && blank(lines[len(lines)-1]) {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}

// placeholder returns the content lines that stand for a question. The blank
// lines around it in MCF 1.0 packages match the established normalized model.
func (p *parser) placeholder(line string) []string {
	if p.edition.legacy {
		return []string{"", line, ""}
	}
	return []string{line}
}

// question validates one question mapping. seen holds the IDs used so far in
// the lesson or bank. scope is nil for bank questions.
func (p *parser) question(n *node, file string, seen map[string]bool, scope *lessonScope) *Question {
	const invalid = "MCF_QUESTION_FIELDS_INVALID"
	id := n.get("id").text()
	kind := n.get("type")
	// In MCF 1.2 a fault ends the checks that build on it (section 37.1).
	before := p.errors
	stop := func() bool { return p.edition.blocks && p.errors > before }
	if kind != nil && kind.kind == kindString && !slices.Contains(p.edition.questionTypes, kind.str) {
		p.report("MCF_QUESTION_TYPE_UNSUPPORTED", file, kind, id, "question type %q is not supported", clip(kind.str))
		if p.edition.blocks {
			seen[id] = true
		}
		return nil
	}
	unique := func() {
		if id != "" {
			if seen[id] {
				p.report("MCF_ID_DUPLICATE", file, n.get("id"), id, "question ID %q is already used", clip(id))
			}
			seen[id] = true
		}
	}
	if !p.edition.blocks {
		unique()
	}
	if n.kind != kindMap || kind.text() == "" {
		p.validateQuestion(p.edition.schema("question"), n, file, id)
		return nil
	}
	if p.edition.legacy {
		p.validate(p.edition.schema("question"), n, invalid, file, id)
	}
	p.validateQuestion(p.edition.questionSchema(kind.str), n, file, id)
	if p.extensions(n, file, id) {
		if scope != nil {
			scope.stopped = true
		}
		return nil
	}
	p.questionShape(n, kind.str, file, id)
	if p.edition.blocks {
		p.questionLimits(n, kind.str, file, id)
		if stop() {
			seen[id] = true
			return nil
		}
		unique()
	}
	p.questionReferences(n, kind.str, file, id)
	if scope != nil {
		p.checkRubricReference(n.get("rubric"), scope, id)
	}
	for _, name := range []string{"prompt", "hint", "explanation"} {
		p.richText(n.get(name), file, id)
	}
	for _, name := range []string{"options", "premises", "responses", "items"} {
		for _, item := range n.get(name).list() {
			p.richText(item.get("text"), file, id)
			p.richText(item.get("feedback"), file, id)
		}
	}
	if p.edition.blocks {
		for _, name := range []string{"feedback_cases", "checks", "columns", "tests"} {
			for _, item := range n.get(name).list() {
				p.richText(item.get("feedback"), file, id)
				p.richText(item.get("label"), file, id)
				p.richText(item.get("description"), file, id)
			}
		}
		for _, label := range slices.Concat(n.get("row_labels").list(), n.get("column_labels").list()) {
			p.richText(label, file, id)
		}
	}
	q := &Question{Points: 1, Required: true}
	p.decode(n, q, file)
	if !p.edition.legacy && q.Evaluation == "" {
		q.Evaluation = q.mode()
	}
	if p.edition.blocks {
		// What needs the figures of the lesson waits until all are known.
		faulty := stop()
		check := func() { p.questionMeaning(n, q, file, scope, faulty) }
		if scope == nil {
			check()
		} else {
			scope.later = append(scope.later, check)
		}
	}
	return q
}

// validateQuestion applies a schema. From MCF 1.2 on only the ID of the question
// itself has a code of its own (section 37.1).
func (p *parser) validateQuestion(s *schema, n *node, file, id string) {
	const invalid = "MCF_QUESTION_FIELDS_INVALID"
	var found []violation
	s.check(n, "", invalid, &found)
	for _, v := range found {
		if v.code == "MCF_ID_INVALID" && p.edition.blocks && !strings.HasPrefix(v.message, "id: ") {
			v.code = invalid
		}
		p.reportAt(v.code, file, v.line, v.column, id, "%s", v.message)
	}
}

// questionShape checks the relations between the fields of a question that the
// schema cannot express and that need no other object.
func (p *parser) questionShape(n *node, kind, file, id string) {
	const invalid = "MCF_QUESTION_FIELDS_INVALID"
	answer := n.get("answer")
	switch kind {
	case "multiple_choice":
		p.checkWeights(n.get("options").list(), answer, file, id)
	case "numeric":
		tolerance := n.get("tolerance")
		if answer != nil && answer.kind == kindNumber && answer.num == 0 && tolerance.has("relative") && !tolerance.has("absolute") {
			p.report(invalid, file, tolerance, id, "an answer of zero cannot use relative tolerance alone")
		}
	}
	if minimum, keywords := n.get("minimum_keywords"), n.get("keywords"); minimum != nil && keywords != nil && minimum.num > float64(len(keywords.items)) {
		p.report(invalid, file, minimum, id, "minimum_keywords is greater than the number of keywords")
	}
}

// questionReferences checks the uniqueness of IDs and the references between
// the fields of a question.
func (p *parser) questionReferences(n *node, kind, file, id string) {
	const unresolved = "MCF_QUESTION_ANSWER_REFERENCE_INVALID"
	answer := n.get("answer")
	switch kind {
	case "multiple_choice", "multiple_select":
		options := n.get("options").list()
		ids := p.uniqueIDs(options, "MCF_QUESTION_DUPLICATE_OPTION_ID", file, id, "option")
		answers := answer.list()
		if kind == "multiple_choice" && answer != nil {
			answers = []*node{answer}
		}
		for _, item := range answers {
			if !ids[item.text()] {
				p.report(unresolved, file, item, id, "the answer does not name an option")
			}
		}
	case "matching":
		premises := p.uniqueIDs(n.get("premises").list(), "MCF_QUESTION_DUPLICATE_ITEM_ID", file, id, "premise")
		responses := p.uniqueIDs(n.get("responses").list(), "MCF_QUESTION_DUPLICATE_ITEM_ID", file, id, "response")
		if answer == nil || answer.kind != kindMap {
			break
		}
		used, matched := map[string]bool{}, map[string]bool{}
		reuse := n.get("reuse_responses")
		for i, k := range answer.keys {
			response := answer.items[i]
			if !premises[k.name] {
				p.reportAt(unresolved, file, k.line, k.column, id, "%q is not a premise", clip(k.name))
			}
			if !responses[response.text()] {
				p.report(unresolved, file, response, id, "the match for %q does not name a response", clip(k.name))
			} else if used[response.str] && (reuse == nil || !reuse.bool) {
				p.report(unresolved, file, response, id, "response %q is used twice, but reuse_responses is not true", clip(response.str))
			}
			used[response.text()] = true
			matched[k.name] = true
		}
		for _, premise := range sortedKeys(premises) {
			if !matched[premise] {
				p.report(unresolved, file, answer, id, "premise %q has no match", clip(premise))
			}
		}
	case "ordering":
		items := p.uniqueIDs(n.get("items").list(), "MCF_QUESTION_DUPLICATE_ITEM_ID", file, id, "item")
		if answer == nil || answer.kind != kindList {
			break
		}
		named := map[string]bool{}
		for _, item := range answer.items {
			if !items[item.text()] {
				p.report(unresolved, file, item, id, "the answer names something that is not an item")
			}
			named[item.text()] = true
		}
		for _, item := range sortedKeys(items) {
			if !named[item] {
				p.report(unresolved, file, answer, id, "item %q is missing from the answer", clip(item))
			}
		}
	case "expression":
		p.uniqueIDs(n.get("variables").list(), "MCF_ID_DUPLICATE", file, id, "variable")
	case "observation":
		p.uniqueIDs(n.get("columns").list(), "MCF_ID_DUPLICATE", file, id, "column")
	}
}

func (p *parser) checkWeights(options []*node, answer *node, file, id string) {
	const invalid = "MCF_QUESTION_FIELDS_INVALID"
	weighted := 0
	for _, option := range options {
		if option.has("weight") {
			weighted++
		}
	}
	if weighted == 0 {
		return
	}
	if weighted < len(options) {
		p.report(invalid, file, options[0], id, "when one option has a weight, every option needs one")
	}
	for _, option := range options {
		if weight := option.get("weight"); weight != nil && option.get("id").text() == answer.text() && weight.num != 1 {
			p.report(invalid, file, weight, id, "the answer option must have weight 1")
		}
	}
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (c contextReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}
