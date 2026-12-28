package mcf

import (
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	yamlv3 "go.yaml.in/yaml/v3"
)

type kind uint8

const (
	kindNull kind = iota
	kindBool
	kindNumber
	kindString
	kindList
	kindMap
)

func (k kind) String() string {
	return [...]string{"null", "boolean", "number", "string", "list", "mapping"}[k]
}

// node is a decoded MCF YAML value. The tree holds only JSON-compatible values
// and keeps the source position of every value and key for diagnostics.
type node struct {
	kind   kind
	line   int
	column int
	str    string
	num    float64
	bool   bool
	items  []*node
	keys   []key // same length as items when kind is kindMap
}

type key struct {
	name         string
	line, column int
}

// get returns the value of a mapping key, or nil. It is safe on a nil or
// non-mapping node, so callers can chain lookups on unvalidated source.
func (n *node) get(name string) *node {
	if n == nil || n.kind != kindMap {
		return nil
	}
	for i := range n.keys {
		if n.keys[i].name == name {
			return n.items[i]
		}
	}
	return nil
}

func (n *node) has(name string) bool { return n.get(name) != nil }

// text returns the value of a string node, or "".
func (n *node) text() string {
	if n == nil || n.kind != kindString {
		return ""
	}
	return n.str
}

func (n *node) list() []*node {
	if n == nil || n.kind != kindList {
		return nil
	}
	return n.items
}

// value converts the tree to the types encoding/json uses.
func (n *node) value() any {
	if n == nil {
		return nil
	}
	switch n.kind {
	case kindBool:
		return n.bool
	case kindNumber:
		return n.num
	case kindString:
		return n.str
	case kindList:
		out := make([]any, len(n.items))
		for i, item := range n.items {
			out[i] = item.value()
		}
		return out
	case kindMap:
		out := make(map[string]any, len(n.items))
		for i, item := range n.items {
			out[n.keys[i].name] = item.value()
		}
		return out
	}
	return nil
}

// yamlError is a violation of the MCF YAML profile.
type yamlError struct {
	line, column int
	message      string
	duplicate    bool // a repeated mapping key
	limit        bool // valid YAML refused by a resource limit
	imprecise    bool // reported by the library, whose lines are approximate
}

func (e *yamlError) Error() string { return e.message }

type yamlProfile struct {
	maxDepth int
	maxNodes int
	// aliases permits anchors and aliases. MCF 1.0 asks only for valid YAML;
	// the restricted profile that forbids them arrived with MCF 1.1.
	aliases bool
	// plain reads unquoted scalars by section 4 of MCF 1.2, which names fewer
	// forms than the YAML 1.2 core schema: True, 0x1F and 0o17 are strings.
	plain bool
	// search, when set, is how many more bytes may be parsed again to find the
	// exact lines of errors.
	search *int
}

// maxLineSearch is the search budget of one package.
const maxLineSearch = 4 << 20

var yamlLine = regexp.MustCompile(`^(?:yaml: )?(?:line (\d+): )?`)

// parseYAML decodes one document under the YAML 1.2 core schema restricted to
// JSON-compatible values (MCF 1.1 section 4). Positions are reported as if the
// source began on line firstLine of its file.
func parseYAML(source string, firstLine int, profile yamlProfile) (*node, *yamlError) {
	value, err := decodeYAML(source, profile)
	if err != nil {
		err.line += firstLine - 1
		return nil, err
	}
	if firstLine > 1 {
		value.shift(firstLine - 1)
	}
	return value, nil
}

// shift moves every position down by a number of lines. Aliases expand to
// separate nodes, so no node is visited twice.
func (n *node) shift(lines int) {
	n.line += lines
	for i := range n.keys {
		n.keys[i].line += lines
	}
	for _, item := range n.items {
		item.shift(lines)
	}
}

func decodeYAML(source string, profile yamlProfile) (*node, *yamlError) {
	value, err := decodeDocument(source, profile)
	if err != nil && err.imprecise {
		if cost := len(source) * bits.Len(uint(strings.Count(source, "\n"))); profile.search == nil {
			err.line = failingLine(source, err)
		} else if cost <= *profile.search {
			*profile.search -= cost
			err.line = failingLine(source, err)
		}
	}
	return value, err
}

// failingLine finds where the library gave up. The line it reports is often the
// start of the surrounding mapping, or nothing. The first lines of the source
// up to and including the bad one fail in the same way as the whole, so the bad
// line is found by halving.
func failingLine(source string, err *yamlError) int {
	lines := strings.SplitAfter(source, "\n")
	good, bad := 0, len(lines)
	for good+1 < bad {
		middle := (good + bad) / 2
		_, found := decodeDocument(strings.Join(lines[:middle], ""), yamlProfile{maxDepth: 1, maxNodes: len(source) + 2})
		if found != nil && found.imprecise && found.message == err.message {
			bad = middle
		} else {
			good = middle
		}
	}
	return bad
}

func decodeDocument(source string, profile yamlProfile) (*node, *yamlError) {
	if strings.HasPrefix(source, "\ufeff") {
		return nil, &yamlError{line: 1, column: 1, message: "a UTF-8 byte-order mark is not allowed"}
	}
	if !utf8.ValidString(source) {
		return nil, &yamlError{line: invalidUTF8Line(source), message: "source is not valid UTF-8"}
	}
	if separators(source) > 2*profile.maxNodes {
		return nil, &yamlError{line: 1, limit: true, message: fmt.Sprintf("YAML has far more separators than %d values need", profile.maxNodes)}
	}
	source, restore := hideLegacyBreaks(blankTabs(source))
	decoder := yamlv3.NewDecoder(strings.NewReader(source))
	var document yamlv3.Node
	if err := decoder.Decode(&document); errors.Is(err, io.EOF) {
		return &node{kind: kindNull, line: 1, column: 1}, nil
	} else if err != nil {
		return nil, libraryError(err)
	}
	var second yamlv3.Node
	if err := decoder.Decode(&second); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, libraryError(err)
		}
		return nil, &yamlError{line: second.Line, column: second.Column, message: "source must contain exactly one YAML document"}
	}
	if len(document.Content) != 1 {
		return &node{kind: kindNull, line: 1, column: 1}, nil
	}
	c := converter{profile: profile, restore: restore, lines: 1 + strings.Count(source, "\n") + strings.Count(source, "\r")}
	return c.convert(document.Content[0], 1)
}

// separators counts the characters that can start another YAML value. The
// library builds the whole tree, at well over a hundred bytes for every value,
// before the converter can count it, so a source that could hold far too many
// is refused first. Separators inside strings count as well, which is why the
// caller allows more of them than values.
func separators(source string) int {
	count := 0
	for i := 0; i < len(source); i++ {
		switch source[i] {
		case ',', ':', '[', '{', '?', '-':
			count++
		}
	}
	return count
}

// yamlHints explains the library's messages for the mistakes authors make.
var yamlHints = map[string]string{
	"mapping values are not allowed in this context":        `check the indentation, and quote text that contains ": "`,
	"found unknown escape character":                        "a backslash in double quotes starts an escape; put TeX in single quotes",
	"did not find expected hexdecimal number":               "a backslash in double quotes starts an escape; put TeX in single quotes",
	"found character that cannot start any token":           "quote text that starts with `, @ or %, and indent with spaces instead of tabs",
	"found a tab character that violates indentation":       "indent with spaces instead of tabs",
	"did not find expected alphabetic or numeric character": "quote text that starts with * or &",
	"could not find expected ':'":                           "a field needs the form \"name: value\"",
	"did not find expected key":                             "check the indentation, and that quoted text ends where the value ends",
	"did not find expected '-' indicator":                   "check the indentation of this list",
	"did not find expected ',' or ']'":                      "a list in square brackets is not closed or lacks a comma",
	"did not find expected ',' or '}'":                      "a mapping in braces is not closed or lacks a comma",
	"found unexpected end of stream":                        "a quoted text is not closed",
	"did not find expected <document start>":                "only one YAML document is allowed",
}

func libraryError(err error) *yamlError {
	message := err.Error()
	match := yamlLine.FindStringSubmatch(message)
	line := 1
	if match[1] != "" {
		line, _ = strconv.Atoi(match[1])
	}
	message = message[len(match[0]):]
	if hint := yamlHints[message]; hint != "" {
		message += ": " + hint
	}
	tooDeep := strings.HasPrefix(message, "exceeded max depth")
	return &yamlError{line: line, message: message, limit: tooDeep, imprecise: !tooDeep}
}

var blockHeader = regexp.MustCompile(`[|>][-+0-9]*[ \t]*(?:#.*)?$`)

// blankTabs removes tabs from lines that hold nothing else, or only a comment.
// YAML 1.2 allows them there, but the library takes them for indentation. Lines
// that may belong to a block scalar are left alone, because there a tab can be
// content.
func blankTabs(source string) string {
	if !strings.Contains(source, "\t") {
		return source
	}
	lines := strings.Split(source, "\n")
	scalar := -1 // indentation of the line that began a block scalar
	for i, line := range lines {
		indent := len(line) - len(strings.TrimLeft(line, " "))
		rest := strings.TrimLeft(line, " \t")
		blank := rest == "" || rest == "\r"
		if scalar >= 0 && (indent > scalar || blank && indent == len(line)) {
			continue
		}
		if blank || rest[0] == '#' {
			lines[i] = strings.Repeat(" ", len(line)-len(rest)) + rest
		} else {
			scalar = -1
		}
		if !blank && blockHeader.MatchString(line) {
			scalar = indent
		}
	}
	return strings.Join(lines, "\n")
}

func invalidUTF8Line(source string) int {
	line := 1
	for i, r := range source {
		if r == '\n' {
			line++
		}
		if r == utf8.RuneError {
			if _, size := utf8.DecodeRuneInString(source[i:]); size == 1 {
				break
			}
		}
	}
	return line
}

// hideLegacyBreaks works around the YAML library following YAML 1.1 in treating
// U+0085, U+2028 and U+2029 as line breaks. YAML 1.2 made them ordinary
// characters. They are swapped for unused private-use characters while parsing.
func hideLegacyBreaks(source string) (string, *strings.Replacer) {
	if !strings.ContainsAny(source, "\u0085\u2028\u2029") {
		return source, nil
	}
	var hide, restore []string
	stand := rune(0xE000)
	for _, r := range []string{"\u0085", "\u2028", "\u2029"} {
		for stand < 0xF8FF && strings.ContainsRune(source, stand) {
			stand++
		}
		hide = append(hide, r, string(stand))
		restore = append(restore, string(stand), r)
		stand++
	}
	return strings.NewReplacer(hide...).Replace(source), strings.NewReplacer(restore...)
}

type converter struct {
	profile yamlProfile
	restore *strings.Replacer
	nodes   int
	lines   int // an empty value at the end is placed after the last one
}

func (c *converter) convert(in *yamlv3.Node, depth int) (*node, *yamlError) {
	fail := func(format string, args ...any) (*node, *yamlError) {
		return nil, &yamlError{line: in.Line, column: in.Column, message: fmt.Sprintf(format, args...)}
	}
	if c.nodes++; c.nodes > c.profile.maxNodes {
		return nil, &yamlError{line: in.Line, column: in.Column, limit: true, message: fmt.Sprintf("YAML has more than %d values", c.profile.maxNodes)}
	}
	if depth > c.profile.maxDepth {
		return nil, &yamlError{line: in.Line, column: in.Column, limit: true, message: fmt.Sprintf("YAML nesting exceeds %d levels", c.profile.maxDepth)}
	}
	if in.Kind == yamlv3.AliasNode {
		if !c.profile.aliases {
			return fail("aliases are not permitted (*%s)", in.Value)
		}
		return c.convert(in.Alias, depth+1)
	}
	if in.Anchor != "" && !c.profile.aliases {
		return fail("anchors are not permitted (&%s)", in.Anchor)
	}
	out := &node{line: min(in.Line, c.lines), column: in.Column}
	tagged := in.Style&yamlv3.TaggedStyle != 0
	switch in.Kind {
	case yamlv3.SequenceNode:
		if in.Tag != "!!seq" {
			return fail("tag %s is not permitted", in.Tag)
		}
		out.kind = kindList
		out.items = make([]*node, 0, len(in.Content))
		for _, child := range in.Content {
			item, err := c.convert(child, depth+1)
			if err != nil {
				return nil, err
			}
			out.items = append(out.items, item)
		}
	case yamlv3.MappingNode:
		if in.Tag != "!!map" {
			return fail("tag %s is not permitted", in.Tag)
		}
		out.kind = kindMap
		seen := make(map[string]bool, len(in.Content)/2)
		for i := 0; i+1 < len(in.Content); i += 2 {
			source := in.Content[i]
			if source.Tag == "!!merge" {
				return nil, &yamlError{line: source.Line, column: source.Column, message: "merge keys are not permitted"}
			}
			name, err := c.convert(source, depth+1)
			if err != nil {
				return nil, err
			}
			if name.kind != kindString {
				return nil, &yamlError{line: source.Line, column: source.Column, message: "mapping keys must be strings, found " + name.kind.String()}
			}
			if seen[name.str] {
				return nil, &yamlError{line: source.Line, column: source.Column, duplicate: true, message: fmt.Sprintf("duplicate key %q", name.str)}
			}
			seen[name.str] = true
			value, err := c.convert(in.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			out.keys = append(out.keys, key{name.str, name.line, name.column})
			out.items = append(out.items, value)
		}
	case yamlv3.ScalarNode:
		text := in.Value
		if c.restore != nil {
			text = c.restore.Replace(text)
		}
		quoted := in.Style&(yamlv3.DoubleQuotedStyle|yamlv3.SingleQuotedStyle|yamlv3.LiteralStyle|yamlv3.FoldedStyle) != 0
		if tagged {
			switch in.Tag {
			case "!!str":
				out.kind, out.str = kindString, text
				return out, nil
			case "!!int", "!!float", "!!bool", "!!null":
				quoted = false
			default:
				return fail("tag %s is not permitted", in.Tag)
			}
		}
		if quoted {
			out.kind, out.str = kindString, text
			return out, nil
		}
		if c.profile.plain && !plainScalar.MatchString(text) {
			out.kind, out.str = kindString, text
			return out, nil
		}
		if !resolveScalar(text, out) {
			return fail("number %q is not finite", text)
		}
		if tagged && map[string]kind{"!!int": kindNumber, "!!float": kindNumber, "!!bool": kindBool, "!!null": kindNull}[in.Tag] != out.kind {
			return fail("%q is not a valid %s value", text, in.Tag)
		}
	default:
		return fail("unsupported YAML node")
	}
	return out, nil
}

var (
	yamlInteger = regexp.MustCompile(`^(?:[-+]?[0-9]+|0o[0-7]+|0x[0-9a-fA-F]+)$`)
	yamlFloat   = regexp.MustCompile(`^[-+]?(?:\.[0-9]+|[0-9]+(?:\.[0-9]*)?)(?:[eE][-+]?[0-9]+)?$`)
	plainScalar = regexp.MustCompile(`^(?:|~|null|true|false|[-+]?(?:\.[0-9]+|[0-9]+(?:\.[0-9]*)?)(?:[eE][-+]?[0-9]+)?|[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN))$`)
	yamlSpecial = regexp.MustCompile(`^(?:[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN))$`)
)

// resolveScalar types a plain scalar by the YAML 1.2 core schema. It returns
// false for a non-finite number.
func resolveScalar(text string, out *node) bool {
	switch text {
	case "", "~", "null", "Null", "NULL":
		out.kind = kindNull
		return true
	case "true", "True", "TRUE", "false", "False", "FALSE":
		out.kind, out.bool = kindBool, text[0] == 't' || text[0] == 'T'
		return true
	}
	if yamlSpecial.MatchString(text) {
		return false
	}
	isInteger := yamlInteger.MatchString(text)
	if !isInteger && !yamlFloat.MatchString(text) {
		out.kind, out.str = kindString, text
		return true
	}
	out.kind = kindNumber
	if len(text) > 2 && (text[1] == 'o' || text[1] == 'x') {
		base := 16.0
		if text[1] == 'o' {
			base = 8
		}
		for _, r := range text[2:] {
			digit, _ := strconv.ParseUint(string(r), 16, 8)
			out.num = out.num*base + float64(digit)
		}
	} else {
		out.num, _ = strconv.ParseFloat(text, 64)
	}
	if out.num == 0 {
		out.num = 0 // JSON has no negative zero worth keeping
	}
	return !math.IsInf(out.num, 0)
}
