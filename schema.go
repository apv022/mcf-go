package mcf

import (
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// The published JSON Schemas are the source of truth for data shape, so they
// are embedded unchanged and evaluated directly over the parsed YAML tree. This
// file implements the JSON Schema 2020-12 keywords those schemas use; loading
// fails on any other keyword rather than ignoring it.

//go:embed schemas
var schemaFiles embed.FS

type schema struct {
	Ref                   string              `json:"$ref"`
	Defs                  map[string]*schema  `json:"$defs"`
	Type                  schemaTypes         `json:"type"`
	Const                 any                 `json:"const"`
	Enum                  []any               `json:"enum"`
	Pattern               string              `json:"pattern"`
	Format                string              `json:"format"`
	MinLength             int                 `json:"minLength"`
	Minimum               *float64            `json:"minimum"`
	Maximum               *float64            `json:"maximum"`
	ExclusiveMinimum      *float64            `json:"exclusiveMinimum"`
	Items                 *schema             `json:"items"`
	Contains              *schema             `json:"contains"`
	MinItems              int                 `json:"minItems"`
	MaxItems              *int                `json:"maxItems"`
	UniqueItems           bool                `json:"uniqueItems"`
	Required              []string            `json:"required"`
	Properties            map[string]*schema  `json:"properties"`
	PropertyNames         *schema             `json:"propertyNames"`
	AdditionalProperties  *schema             `json:"additionalProperties"`
	UnevaluatedProperties *schema             `json:"unevaluatedProperties"`
	MinProperties         int                 `json:"minProperties"`
	DependentRequired     map[string][]string `json:"dependentRequired"`
	AllOf                 []*schema           `json:"allOf"`
	AnyOf                 []*schema           `json:"anyOf"`
	OneOf                 []*schema           `json:"oneOf"`
	Not                   *schema             `json:"not"`
	If                    *schema             `json:"if"`
	Then                  *schema             `json:"then"`
	Else                  *schema             `json:"else"`

	never  bool // the boolean schema false
	target *schema
	match  func(string) bool
	code   string // diagnostic code for violations at or below this schema
}

// Annotations carry no validation meaning.
var schemaAnnotations = []string{"$schema", "$id", "$comment", "title", "description", "default"}

// schemaTypes is the value of "type": one name or a list of them.
type schemaTypes []string

func (t *schemaTypes) UnmarshalJSON(data []byte) error {
	var name string
	if json.Unmarshal(data, &name) == nil {
		*t = schemaTypes{name}
		return nil
	}
	return json.Unmarshal(data, (*[]string)(t))
}

func (t schemaTypes) match(n *node) bool {
	return t == nil || slices.ContainsFunc(t, func(name string) bool { return typeMatches(name, n) })
}

func (t schemaTypes) String() string {
	names := make([]string, len(t))
	for i, name := range t {
		names[i] = typeName(name)
	}
	return strings.Join(names, " or ")
}

func (s *schema) UnmarshalJSON(data []byte) error {
	var truth bool
	if json.Unmarshal(data, &truth) == nil {
		s.never = !truth
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	known := reflect.TypeFor[schema]()
	for name := range fields {
		found := slices.Contains(schemaAnnotations, name)
		for i := 0; i < known.NumField() && !found; i++ {
			found = known.Field(i).Tag.Get("json") == name
		}
		if !found {
			return fmt.Errorf("unsupported JSON Schema keyword %q", name)
		}
	}
	type plain schema
	return json.Unmarshal(data, (*plain)(s))
}

// loadSchemas parses every embedded schema and links references. A key has the
// form "1.1/question.schema.json".
var loadSchemas = sync.OnceValues(func() (map[string]*schema, error) {
	documents := map[string]*schema{}
	versions, err := schemaFiles.ReadDir("schemas")
	if err != nil {
		return nil, err
	}
	for _, version := range versions {
		files, err := schemaFiles.ReadDir("schemas/" + version.Name())
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			name := version.Name() + "/" + file.Name()
			data, err := schemaFiles.ReadFile("schemas/" + name)
			if err != nil {
				return nil, err
			}
			document := new(schema)
			if err := json.Unmarshal(data, document); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			documents[name] = document
		}
	}
	for name, document := range documents {
		if err := document.link(name, documents); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return documents, nil
})

// schemaCodes gives shared definitions their own diagnostic code wherever they
// are used.
var schemaCodes = map[string]string{
	"rubric":     "MCF_RUBRIC_INVALID",
	"completion": "MCF_COMPLETION_INVALID",
	"model":      "MCF_MODEL_INVALID",
	"dataset":    "MCF_DATASET_INVALID",
}

// extensionPattern is the form of the names of extensions.
const extensionPattern = `^[a-z0-9-]+(?:\.[a-z0-9-]+){2,}$`

// blockCodes are used for everything wrong with the shape of a figure or worked
// example, including its IDs (MCF 1.2-rc.1 section 37.1, stage 3).
var blockCodes = map[string]bool{"MCF_FIGURE_FIELDS_INVALID": true, "MCF_MODEL_INVALID": true, "MCF_DATASET_INVALID": true, "MCF_STEPS_INVALID": true}

func (s *schema) link(name string, documents map[string]*schema) error {
	if s == nil {
		return nil
	}
	if s.Pattern != "" {
		match, err := compilePattern(s.Pattern)
		if err != nil {
			return fmt.Errorf("pattern %q: %w", s.Pattern, err)
		}
		s.match = match
	}
	if s.Ref != "" {
		file, pointer, _ := strings.Cut(s.Ref, "#")
		if file == "" {
			file = name
		} else {
			file = path.Dir(name) + "/" + path.Base(file)
		}
		s.target = documents[file]
		if pointer != "" && s.target != nil {
			definition := strings.TrimPrefix(pointer, "/$defs/")
			s.target = s.target.Defs[definition]
			s.code = schemaCodes[definition]
		}
		if s.target == nil {
			return fmt.Errorf("unresolved reference %q", s.Ref)
		}
	}
	children := []*schema{s.Items, s.Contains, s.PropertyNames, s.AdditionalProperties, s.UnevaluatedProperties, s.Not, s.If, s.Then, s.Else}
	children = slices.Concat(children, s.AllOf, s.AnyOf, s.OneOf)
	for _, group := range []map[string]*schema{s.Defs, s.Properties} {
		for _, child := range group {
			children = append(children, child)
		}
	}
	for _, child := range children {
		if err := child.link(name, documents); err != nil {
			return err
		}
	}
	return nil
}

// schemaFor returns a document or one of its definitions, for example
// "1.1/common.schema.json#asset". The schemas are embedded, so a failure is a
// programming error that the tests catch.
func schemaFor(name string) *schema {
	documents, err := loadSchemas()
	if err != nil {
		panic(err)
	}
	file, definition, found := strings.Cut(name, "#")
	s := documents[file]
	if found && s != nil {
		s = &schema{target: s.Defs[definition], code: schemaCodes[definition]}
		if s.target == nil {
			s = nil
		}
	}
	if s == nil {
		panic("mcf: no schema " + name)
	}
	return s
}

const durationPattern = `^P(?=\d|T\d)(?:\d+(?:\.\d+)?Y)?(?:\d+(?:\.\d+)?M)?(?:\d+(?:\.\d+)?W)?(?:\d+(?:\.\d+)?D)?(?:T(?=\d)(?:\d+(?:\.\d+)?H)?(?:\d+(?:\.\d+)?M)?(?:\d+(?:\.\d+)?S)?)?$`

// compilePattern accepts the ECMA-262 patterns used by the schemas. Go's regexp
// has no lookahead, so a run of lookaheads after "^literal" is split into
// separate expressions that must (or must not) match.
func compilePattern(pattern string) (func(string) bool, error) {
	if pattern == durationPattern {
		shape := regexp.MustCompile(strings.NewReplacer(`(?=\d|T\d)`, "", `(?=\d)`, "").Replace(pattern))
		start := regexp.MustCompile(`^P(?:\d|T\d)[^T]*(?:T\d.*)?$`)
		return func(s string) bool { return shape.MatchString(s) && start.MatchString(s) }, nil
	}
	at := strings.Index(pattern, "(?!")
	if at < 0 {
		expression, err := regexp.Compile(pattern)
		if err != nil {
			return nil, err
		}
		return expression.MatchString, nil
	}
	prefix, rest := pattern[:at], pattern[at:]
	if !strings.HasPrefix(prefix, "^") || strings.ContainsAny(prefix, `\()[]{}|*+?`) {
		return nil, fmt.Errorf("lookahead is supported only after a literal prefix")
	}
	var forbidden []*regexp.Regexp
	for strings.HasPrefix(rest, "(?!") {
		end := closingParenthesis(rest)
		if end < 0 {
			return nil, fmt.Errorf("unbalanced lookahead")
		}
		expression, err := regexp.Compile(prefix + "(?:" + rest[3:end] + ")")
		if err != nil {
			return nil, err
		}
		forbidden = append(forbidden, expression)
		rest = rest[end+1:]
	}
	required, err := regexp.Compile(prefix + rest)
	if err != nil {
		return nil, err
	}
	return func(s string) bool {
		for _, expression := range forbidden {
			if expression.MatchString(s) {
				return false
			}
		}
		return required.MatchString(s)
	}, nil
}

func closingParenthesis(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// violation is one failed schema rule.
type violation struct {
	code         string
	message      string
	line, column int
	weight       int // how strongly this suggests the wrong oneOf branch
}

const idPattern = `^[a-z][a-z0-9._-]*$`

// check evaluates n and returns the property names that some subschema
// recognised, which unevaluatedProperties needs.
func (s *schema) check(n *node, at, code string, out *[]violation) []string {
	if s.code != "" {
		code = s.code
	}
	fail := func(line, column, weight int, code, format string, args ...any) {
		message := fmt.Sprintf(format, args...)
		if at != "" {
			message = at + ": " + message
		}
		*out = append(*out, violation{code: code, message: message, line: line, column: column, weight: weight})
	}
	bad := func(format string, args ...any) { fail(n.line, n.column, 1, code, format, args...) }

	if s.never {
		bad("is not allowed")
		return nil
	}
	var evaluated []string
	if s.target != nil {
		evaluated = s.target.check(n, at, code, out)
	}
	if !s.Type.match(n) {
		fail(n.line, n.column, 200, code, "expected %s, found %s", s.Type, n.kind)
		return evaluated
	}
	if s.Const != nil && scalar(n) != s.Const {
		fail(n.line, n.column, 100, code, "must be %v", s.Const)
	}
	if s.Enum != nil && !slices.Contains(s.Enum, scalar(n)) {
		bad("must be one of %s", joinValues(s.Enum))
	}
	switch n.kind {
	case kindString:
		s.checkString(n, code, fail)
	case kindNumber:
		if s.Minimum != nil && n.num < *s.Minimum {
			bad("must be at least %v", *s.Minimum)
		}
		if s.Maximum != nil && n.num > *s.Maximum {
			bad("must be at most %v", *s.Maximum)
		}
		if s.ExclusiveMinimum != nil && n.num <= *s.ExclusiveMinimum {
			bad("must be greater than %v", *s.ExclusiveMinimum)
		}
	case kindList:
		if len(n.items) < s.MinItems {
			bad("needs at least %d item(s)", s.MinItems)
		}
		if s.MaxItems != nil && len(n.items) > *s.MaxItems {
			bad("has more than %d items", *s.MaxItems)
		}
		if s.UniqueItems {
			for _, i := range duplicates(n.items) {
				fail(n.items[i].line, n.items[i].column, 1, code, "item %d repeats an earlier item", i+1)
			}
		}
		if s.Items != nil {
			for i, item := range n.items {
				s.Items.check(item, fmt.Sprintf("%s[%d]", at, i), code, out)
			}
		}
		if s.Contains != nil && !slices.ContainsFunc(n.items, func(item *node) bool { return s.Contains.accepts(item) }) {
			bad("must contain %v", s.Contains.Const)
		}
	case kindMap:
		evaluated = append(evaluated, s.checkMap(n, at, code, out, fail)...)
	}

	for _, part := range s.AllOf {
		evaluated = append(evaluated, part.check(n, at, code, out)...)
	}
	if s.AnyOf != nil && !slices.ContainsFunc(s.AnyOf, func(part *schema) bool { return part.accepts(n) }) {
		bad("matches none of the permitted forms")
	}
	if s.OneOf != nil {
		evaluated = append(evaluated, s.checkOneOf(n, at, code, out, bad)...)
	}
	if s.Not != nil && s.Not.accepts(n) {
		if n.kind == kindString && s.Not.Enum != nil {
			bad("%q is a reserved word", n.str)
			return evaluated
		}
		present := s.Not.presentFields(n)
		if len(present) == 0 {
			bad("has a combination of values that is not permitted")
		}
		for _, name := range present {
			k := n.keys[slices.IndexFunc(n.keys, func(k key) bool { return k.name == name })]
			fail(k.line, k.column, 1, code, "field %q is not allowed here", name)
		}
	}
	if s.If != nil {
		branch := s.Else
		if s.If.accepts(n) {
			branch = s.Then
		}
		if branch != nil {
			evaluated = append(evaluated, branch.check(n, at, code, out)...)
		}
	}
	if s.UnevaluatedProperties != nil && n.kind == kindMap {
		for i, k := range n.keys {
			if !slices.Contains(evaluated, k.name) {
				if s.UnevaluatedProperties.never {
					fail(k.line, k.column, 1, code, "field %q is not allowed here", k.name)
				} else {
					s.UnevaluatedProperties.check(n.items[i], join(at, k.name), code, out)
				}
			}
		}
	}
	return evaluated
}

type failer func(line, column, weight int, code, format string, args ...any)

func (s *schema) checkString(n *node, code string, fail failer) {
	if utf8.RuneCountInString(n.str) < s.MinLength {
		fail(n.line, n.column, 1, code, "must not be empty")
		return // a pattern would only repeat the same problem
	}
	if s.match != nil && !s.match(n.str) {
		switch {
		case s.Pattern == idPattern:
			if !blockCodes[code] {
				code = "MCF_ID_INVALID"
			}
			fail(n.line, n.column, 1, code, "%q is not a valid identifier", clip(n.str))
		case strings.Contains(s.Pattern, "(?!.*//)") || strings.HasPrefix(s.Pattern, "^chapters/") || strings.HasPrefix(s.Pattern, "^lessons/"):
			pathCode := pathProblem(n.str)
			if pathCode == "" {
				pathCode = "MCF_PATH_INVALID"
			}
			fail(n.line, n.column, 1, pathCode, "%q is not a permitted package path", clip(n.str))
		default:
			fail(n.line, n.column, 1, code, "%q does not have the required form", clip(n.str))
		}
	}
	if s.Format == "bcp47" && !validLanguage(n.str) {
		fail(n.line, n.column, 1, "MCF_LANGUAGE_INVALID", "%q is not a well-formed BCP 47 language tag", clip(n.str))
	}
	if s.Format == "uri" && !validURI(n.str) {
		fail(n.line, n.column, 1, code, "%q is not an absolute URI", clip(n.str))
	}
}

func (s *schema) checkMap(n *node, at, code string, out *[]violation, fail failer) (evaluated []string) {
	for _, name := range s.Required {
		if !n.has(name) {
			fail(n.line, n.column, 1, code, "required field %q is missing", name)
		}
	}
	for _, trigger := range sortedKeys(s.DependentRequired) {
		for _, name := range s.DependentRequired[trigger] {
			if n.has(trigger) && !n.has(name) {
				fail(n.line, n.column, 1, code, "field %q requires %q", trigger, name)
			}
		}
	}
	if len(n.items) < s.MinProperties {
		fail(n.line, n.column, 1, code, "needs at least %d entries", s.MinProperties)
	}
	for i, k := range n.keys {
		if s.PropertyNames != nil {
			name := &node{kind: kindString, str: k.name, line: k.line, column: k.column}
			if !s.PropertyNames.accepts(name) && s.PropertyNames.Pattern != extensionPattern {
				fail(k.line, k.column, 1, code, "%q is not a permitted name", clip(k.name))
			} else if !s.PropertyNames.accepts(name) {
				fail(k.line, k.column, 1, "MCF_EXTENSION_NAME_INVALID", "%q is not a lowercase reverse-domain name with three or more segments", clip(k.name))
			}
		}
		if property, ok := s.Properties[k.name]; ok {
			evaluated = append(evaluated, k.name)
			property.check(n.items[i], join(at, k.name), code, out)
		} else if s.AdditionalProperties != nil {
			evaluated = append(evaluated, k.name)
			if s.AdditionalProperties.never {
				fail(k.line, k.column, 60, code, "unknown field %q", clip(k.name))
			} else {
				s.AdditionalProperties.check(n.items[i], join(at, k.name), code, out)
			}
		}
	}
	return evaluated
}

// checkOneOf reports the problems of the closest branch when none matches.
func (s *schema) checkOneOf(n *node, at, code string, out *[]violation, bad func(string, ...any)) []string {
	var names []string
	for _, branch := range s.OneOf {
		if len(branch.Required) == 1 {
			names = append(names, branch.Required[0])
		}
	}
	matched, best, bestWeight := 0, []violation(nil), -1
	var evaluated, bestEvaluated []string
	for _, branch := range s.OneOf {
		var found []violation
		fields := branch.check(n, at, code, &found)
		if len(found) == 0 {
			matched++
			evaluated = fields
			continue
		}
		weight := 0
		for _, item := range found {
			weight += item.weight
		}
		if bestWeight < 0 || weight < bestWeight {
			best, bestWeight, bestEvaluated = found, weight, fields
		}
	}
	switch {
	case matched == 1:
		return evaluated
	case len(names) == len(s.OneOf):
		bad("exactly one of %s is required", strings.Join(names, ", "))
	case matched > 1:
		bad("matches more than one permitted form")
	default:
		*out = append(*out, best...)
		return bestEvaluated
	}
	return evaluated
}

func (s *schema) accepts(n *node) bool {
	var out []violation
	s.check(n, "", "", &out)
	return len(out) == 0
}

// presentFields lists the fields named by required keywords that n defines.
func (s *schema) presentFields(n *node) []string {
	var names []string
	for _, part := range append([]*schema{s}, s.AnyOf...) {
		for _, name := range part.Required {
			if n.has(name) {
				names = append(names, name)
			}
		}
	}
	return names
}

func typeMatches(name string, n *node) bool {
	switch name {
	case "object":
		return n.kind == kindMap
	case "array":
		return n.kind == kindList
	case "string":
		return n.kind == kindString
	case "boolean":
		return n.kind == kindBool
	case "null":
		return n.kind == kindNull
	case "integer":
		return n.kind == kindNumber && n.num == math.Trunc(n.num)
	}
	return n.kind == kindNumber
}

func typeName(name string) string {
	switch name {
	case "object":
		return "mapping"
	case "array":
		return "list"
	}
	return name
}

func scalar(n *node) any {
	if n.kind == kindList || n.kind == kindMap {
		return nil
	}
	return n.value()
}

func joinValues(values []any) string {
	parts := make([]string, len(values))
	for i, value := range values {
		parts[i] = fmt.Sprint(value)
	}
	return strings.Join(parts, ", ")
}

func join(at, name string) string {
	if at == "" {
		return name
	}
	return at + "." + name
}

// clip bounds source text quoted in a message.
func clip(s string) string {
	if len(s) <= 120 {
		return s
	}
	cut := 117
	for !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// duplicates returns the indexes of items equal to an earlier item.
func duplicates(items []*node) []int {
	var repeated []int
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		encoded, _ := json.Marshal(item.value())
		if seen[string(encoded)] {
			repeated = append(repeated, i)
		}
		seen[string(encoded)] = true
	}
	return repeated
}

func sortedKeys[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func validURI(s string) bool {
	if strings.ContainsAny(s, " \t\r\n<>\"{}|\\^`") {
		return false
	}
	parsed, err := url.Parse(s)
	return err == nil && parsed.Scheme != "" && (parsed.Host != "" || parsed.Opaque != "" || parsed.Path != "")
}
