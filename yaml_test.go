package mcf

import (
	"strings"
	"testing"
)

// TestYAMLErrorLines holds the mistakes that authors make. The line is the one
// to look at, which is not always the one that the YAML library reports.
func TestYAMLErrorLines(t *testing.T) {
	for _, test := range []struct {
		line   int
		source string
	}{
		{3, "id: a\ntitle: T\nprompt: Foo: bar\npoints: 1\n"},
		{3, "id: a\ntitle: T\nprompt: \"a \\d\"\npoints: 1\n"},
		{3, "id: a\ntitle: T\nprompt: \"abc\npoints: 1\nx: y\n"},
		{3, "id: a\ntitle: T\nprompt: 'it's'\npoints: 1\nx: y\n"},
		{3, "id: a\ntitle: T\nprompt: \"abc\" def\npoints: 1\nx: y\n"},
		{4, "id: a\ntitle: T\nprompt: b\n points: 1\nx: y\n"},
		{4, "id: a\nitems:\n  - a\n - b\nx: y\n"},
		{3, "id: a\nitems:\n\t- a\n"},
		{3, "id: a\ntitle: T\nprompt: `x`\npoints: 1\n"},
		{3, "id: a\ntitle: T\nprompt: @x\npoints: 1\n"},
		{3, "id: a\ntitle: T\nprompt: %x\npoints: 1\n"},
		{3, "id: a\ntitle: T\nprompt: *x*\npoints: 1\n"},
		{3, "id: a\ntitle: T\nitems: [a, b\npoints: 1\nx: y\n"},
		{3, "id: a\ntitle: T\nitems: {a: b\npoints: 1\nx: y\n"},
		{3, "id: a\ntitle: T\njust text\npoints: 1\n"},
		{4, "id: a\ntitle: T\nprompt: |\nabc\npoints: 1\n"},
		{5, "id: a\noptions:\n  - id: a\n    text: b\n   feedback: c\n"},
		{5, "id: a\noptions:\n  - id: a\n    text: b\n     feedback: c\n"},
		{2, "id: a\n  title: T\n"},
		{1, "id: a: b\ntitle: T\n"},
		{1, "\"id: a\ntitle: T\n"},
		{3, "id: a\ntitle: T\nprompt: &x\npoints: 1\n"},
		{3, "id: a\ntitle: T\nprompt: !x y\npoints: 1\n"},
		{2, "id: a\n]\n"},
		{3, "id: a\ntitle: T\nprompt: \"a\x01b\"\npoints: 1\n"},
		{3, "id: a\ntitle: T\nprompt: \"\\uZZZZ\"\npoints: 1\n"},
		{4, "id: a\ntitle: T\n...\npoints: 1\n"},
		{2, "id: a\ntitle: |2x\n  a\n"},
		{4, "id: a\nitems:\n  a: b\n  - c\n"},
	} {
		_, err := parseYAML(test.source, 1, yamlProfile{maxDepth: 64, maxNodes: 1000})
		if err == nil || err.line != test.line {
			t.Errorf("want line %d, got %+v\n%s", test.line, err, test.source)
		}
	}
}

func TestYAMLTabs(t *testing.T) {
	for source, want := range map[string]string{
		"a: 1\n\t\nb: 2\n":                    `{"a":1,"b":2}`,
		"a: 1\n  \t\n\t# note\nb: 2\t\n":      `{"a":1,"b":2}`,
		"a:\tx\nb:\n  - 1\n \t\n  - 2\n":      `{"a":"x","b":[1,2]}`,
		"a: |\n  x\n  \t\n  y\n":              `{"a":"x\n\t\ny\n"}`, // content of the scalar
		"a:\n  - |-\n    x\n    \t\n\t\nb: 1": `{"a":["x\n\t"],"b":1}`,
		"a: \"x\n\t\n  y\"\n":                 `{"a":"x\ny"}`,
		"a: x |\n\t\nb: 1\n":                  `{"a":"x |","b":1}`,
	} {
		n, err := parseYAML(source, 1, yamlProfile{maxDepth: 64, maxNodes: 1000})
		if err != nil {
			t.Errorf("%q: line %d: %s", source, err.line, err.message)
		} else if got := toJSON(t, n.value()); got != want {
			t.Errorf("%q: got %s", source, got)
		}
	}
}

// TestYAMLLineSearch checks that exact lines cannot be made to cost too much.
func TestYAMLLineSearch(t *testing.T) {
	budget := 2000
	source := "a: 1\nb: 'it's'\n" + strings.Repeat("c: 1\n", 50)
	profile := yamlProfile{maxDepth: 64, maxNodes: 1000, search: &budget}
	first, second := 0, 0
	if _, err := parseYAML(source, 1, profile); err != nil {
		first = err.line
	}
	if _, err := parseYAML(source, 1, profile); err != nil {
		second = err.line
	}
	if first != 2 || second == 0 || budget < 0 {
		t.Errorf("lines %d and %d, %d left", first, second, budget)
	}
}
