package mcf

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// LabelRun is a piece of label text (MCF 1.2-rc.1 section 28.8).
type LabelRun struct {
	Text   string `json:"text"`
	Script string `json:"script"` // base, sub or sup
}

// ParseLabel splits the text drawn inside a figure into its runs. Every string
// is valid label text.
func ParseLabel(source string) []LabelRun {
	runs := []LabelRun{}
	add := func(script, text string) {
		if last := len(runs) - 1; script == "base" && last >= 0 && runs[last].Script == "base" {
			runs[last].Text += text
		} else if text != "" {
			runs = append(runs, LabelRun{text, script})
		}
	}
	for i := 0; i < len(source); {
		switch c := source[i]; c {
		case '\\':
			if i+1 < len(source) && strings.IndexByte(`_^{}\`, source[i+1]) >= 0 {
				add("base", source[i+1:i+2])
				i += 2
				continue
			}
		case '_', '^':
			if text, size := labelScript(source[i+1:]); size > 0 {
				add(map[byte]string{'_': "sub", '^': "sup"}[c], text)
				i += 1 + size
				continue
			}
		}
		_, size := utf8.DecodeRuneInString(source[i:])
		add("base", source[i:i+size])
		i += size
	}
	return runs
}

// labelScript reads what follows _ or ^. A size of 0 means that it is no script.
func labelScript(source string) (text string, size int) {
	if !strings.HasPrefix(source, "{") {
		r, size := utf8.DecodeRuneInString(source)
		if size == 0 || strings.ContainsRune(`{}_^\`, r) || unicode.IsSpace(r) {
			return "", 0
		}
		return source[:size], size
	}
	var out strings.Builder
	for i := 1; i < len(source); i++ {
		switch source[i] {
		case '}':
			return out.String(), i + 1
		case '\\':
			if i++; i == len(source) || strings.IndexByte(`_^{}\`, source[i]) < 0 {
				return "", 0
			}
		}
		out.WriteByte(source[i])
	}
	return "", 0
}
