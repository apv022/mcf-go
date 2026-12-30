package mcf

import (
	"bytes"
	"strings"

	"github.com/yuin/goldmark/ast"
	gmparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// This file splits a .mcf lesson into frontmatter, activities and fenced
// blocks (MCF 1.1 section 10). It knows nothing about field rules.

type lexedLesson struct {
	front      string // YAML text; begins on line 2
	end        int    // line of the closing ---
	activities []lexedActivity
}

type lexedActivity struct {
	line       int // line of the opening marker
	header     string
	headerLine int
	body       []string
	bodyLine   int
}

type lexProblem struct {
	code    string
	line    int
	message string
}

// lexLesson parses the container grammar. A nil lesson means nothing usable was
// found. In MCF 1.0, whose text defines no lexical grammar, marker lines may
// carry trailing whitespace.
func lexLesson(source string, edition *edition) (*lexedLesson, []lexProblem) {
	var problems []lexProblem
	report := func(code string, line int, message string) {
		problems = append(problems, lexProblem{code, line, message})
	}
	source = strings.ReplaceAll(source, "\r\n", "\n")
	if i := strings.IndexByte(source, '\r'); i >= 0 {
		report("MCF_LESSON_FRONTMATTER_INVALID", 1+strings.Count(source[:i], "\n"), "a carriage return without a line feed is not a valid line ending")
		return nil, problems
	}
	lines := strings.Split(source, "\n")
	is := func(i int, marker string) bool {
		if edition.legacy {
			return strings.TrimRight(lines[i], " \t") == marker
		}
		return lines[i] == marker
	}
	find := func(from int, marker string) int {
		for i := from; i < len(lines); i++ {
			if is(i, marker) {
				return i
			}
		}
		return -1
	}
	if strings.HasPrefix(source, "\ufeff") {
		report("MCF_LESSON_FRONTMATTER_INVALID", 1, "a UTF-8 byte-order mark is not allowed")
		return nil, problems
	}
	if !is(0, "---") {
		report("MCF_LESSON_FRONTMATTER_INVALID", 1, "the first line must be exactly ---")
		return nil, problems
	}
	end := find(1, "---")
	if end < 0 {
		report("MCF_LESSON_FRONTMATTER_INVALID", 1, "the frontmatter has no closing --- line")
		return nil, problems
	}
	lesson := &lexedLesson{front: strings.Join(lines[1:end], "\n"), end: end + 1}

	at := end + 1
	for at < len(lines) {
		if is(at, ":::mcf-activity") {
			open := at
			closing := find(at+1, ":::")
			if closing < 0 {
				report("MCF_ACTIVITY_HEADER_INVALID", open+1, "the activity header has no closing ::: line")
				return lesson, problems
			}
			activity := lexedActivity{
				line:       open + 1,
				header:     strings.Join(lines[open+1:closing], "\n"),
				headerLine: open + 2,
				bodyLine:   closing + 2,
			}
			var fence *fenceOpening
			fenceLine := 0
			opens := edition.newFences(lines)
			at = closing + 1
			for ; at < len(lines); at++ {
				if fence != nil {
					if fence.closes(lines[at]) {
						fence = nil
					}
					continue
				}
				if is(at, ":::mcf-end") {
					break
				}
				if is(at, ":::mcf-activity") {
					report("MCF_ACTIVITY_NESTED", at+1, "an activity cannot start inside another activity")
				}
				if fence = opens(at); fence != nil {
					fenceLine = at + 1
				}
			}
			if at >= len(lines) {
				if fence != nil {
					report("MCF_ACTIVITY_UNTERMINATED", fenceLine, "the code fence that starts here is not closed, so the activity has no end marker")
				} else {
					report("MCF_ACTIVITY_UNTERMINATED", open+1, "the activity has no :::mcf-end line")
				}
				return lesson, problems
			}
			activity.body = lines[closing+1 : at]
			lesson.activities = append(lesson.activities, activity)
			at++
			continue
		}
		rest := strings.TrimLeft(lines[at], " \t")
		if rest == "" {
			at++
			continue
		}
		if !strings.HasPrefix(rest, "<!--") {
			report("MCF_LESSON_CONTENT_OUTSIDE_ACTIVITY", at+1, "only blank lines and HTML comments may appear outside an activity")
			at++
			continue
		}
		// Skip complete comments, which may span lines and follow each other.
		start := at
		for strings.HasPrefix(rest, "<!--") {
			rest = rest[len("<!--"):]
			for {
				if i := strings.Index(rest, "-->"); i >= 0 {
					rest = strings.TrimLeft(rest[i+len("-->"):], " \t")
					break
				}
				if at++; at >= len(lines) {
					report("MCF_LESSON_CONTENT_OUTSIDE_ACTIVITY", start+1, "the HTML comment that starts here is not closed")
					return lesson, problems
				}
				rest = lines[at]
			}
		}
		if rest != "" {
			report("MCF_LESSON_CONTENT_OUTSIDE_ACTIVITY", at+1, "only blank lines and HTML comments may appear outside an activity")
		}
		at++
	}
	return lesson, problems
}

// fenceOpening is a CommonMark fenced-code opening line.
type fenceOpening struct {
	marker byte
	length int
	indent int
	info   string
}

func openFence(line string) *fenceOpening {
	f := &fenceOpening{}
	for f.indent < len(line) && line[f.indent] == ' ' {
		f.indent++
	}
	rest := line[f.indent:]
	if f.indent > 3 || rest == "" || rest[0] != '`' && rest[0] != '~' {
		return nil
	}
	f.marker = rest[0]
	for f.length < len(rest) && rest[f.length] == f.marker {
		f.length++
	}
	f.info = strings.TrimSpace(rest[f.length:])
	if f.length < 3 || f.marker == '`' && strings.Contains(f.info, "`") {
		return nil
	}
	return f
}

func (f *fenceOpening) closes(line string) bool {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 {
		return false
	}
	line = strings.TrimRight(line[indent:], " \t")
	return len(line) >= f.length && strings.Trim(line, string(f.marker)) == ""
}

// block is a run of Markdown lines, or one recognised MCF fence.
type block struct {
	fence string // info string, or "" for Markdown
	text  string
	line  int // first line of text in the file
	end   int // line of the closing fence
}

// splitBlocks separates the MCF fences in an activity body from the Markdown
// around them. Fences whose info string is not in names stay Markdown.
func splitBlocks(body []string, firstLine int, edition *edition) []block {
	var blocks []block
	opens := edition.newFences(body)
	start := 0
	flush := func(end int) {
		if end > start {
			blocks = append(blocks, block{text: strings.Join(body[start:end], "\n"), line: firstLine + start})
		}
	}
	for i := 0; i < len(body); i++ {
		fence := opens(i)
		if fence == nil {
			continue
		}
		end := i + 1
		for end < len(body) && !fence.closes(body[end]) {
			end++
		}
		if edition.fences[fence.info] && end < len(body) && (fence.marker == '`' || !edition.blocks && !edition.bodyFences) {
			flush(i)
			content := make([]string, end-i-1)
			for j, line := range body[i+1 : end] {
				// CommonMark removes up to the fence's own indentation.
				cut := 0
				for cut < fence.indent && cut < len(line) && line[cut] == ' ' {
					cut++
				}
				content[j] = line[cut:]
			}
			blocks = append(blocks, block{fence: fence.info, text: strings.Join(content, "\n"), line: firstLine + i + 1, end: firstLine + end})
			start = end + 1
		}
		i = end
	}
	flush(len(body))
	return blocks
}

// fenceFinder returns the fence that opens on line i, or nil. It is called with
// the lines of a body in order, except those inside a fence that it returned.
type fenceFinder func(i int) *fenceOpening

// newFences returns the finder for these lines.
func (e *edition) newFences(lines []string) fenceFinder {
	if e.blocks || e.bodyFences {
		return (&topFences{lines: lines, start: -1}).open
	}
	return func(i int) *fenceOpening { return openFence(lines[i]) }
}

// topFences finds the fences of a body itself. A line may look like a fence but
// belong to a list item or an HTML block (MCF 1.2-rc.1 section 10, rule 12).
// Where that is possible, a CommonMark parser decides.
type topFences struct {
	lines []string
	start int          // no block is open before this line; -1: the next line to come
	html  bool         // an HTML block may be open
	known map[int]bool // the fences found by the parser up to line until
	until int
}

func (t *topFences) open(i int) *fenceOpening {
	if t.start < 0 {
		t.start, t.html = i, false
	}
	line := t.lines[i]
	if fence := openFence(line); fence != nil {
		if (fence.indent > 0 || t.html) && !t.isTop(i) {
			return nil
		}
		t.start = -1
		return fence
	}
	if strings.HasPrefix(strings.TrimLeft(line, " "), "<") {
		t.html = true
	} else if !t.html && t.fresh(i) {
		t.start = i
	}
	return nil
}

// fresh reports a line that ends everything before it except an HTML block: one
// that has no indentation and follows a blank line.
func (t *topFences) fresh(i int) bool {
	return t.lines[i] != "" && t.lines[i][0] != ' ' && t.lines[i][0] != '\t' && i > 0 && strings.Trim(t.lines[i-1], " \t") == ""
}

func (t *topFences) isTop(i int) bool {
	if i >= t.until {
		end := i + 1
		for end < len(t.lines) && t.lines[end] != ":::mcf-end" && (t.html || !t.fresh(end)) {
			end++
		}
		t.known, t.until = map[int]bool{}, end
		source := []byte(strings.Join(t.lines[t.start:end], "\n"))
		at, line := 0, t.start
		for child := blockParser.Parse(text.NewReader(source)).FirstChild(); child != nil; child = child.NextSibling() {
			fence, ok := child.(*ast.FencedCodeBlock)
			if !ok {
				continue
			}
			offset := 0
			if fence.Info != nil {
				offset = fence.Info.Segment.Start
			} else if fence.Lines().Len() > 0 {
				offset = max(0, fence.Lines().At(0).Start-1)
				for offset > 0 && source[offset] != '\n' { // the indentation is not part of the line
					offset--
				}
			} else {
				continue // nothing is inside
			}
			line += bytes.Count(source[at:offset], []byte("\n"))
			at = offset
			t.known[line] = true
		}
	}
	return t.known[i]
}

// blockParser finds the block structure of Markdown and leaves its text alone.
var blockParser = gmparser.NewParser(gmparser.WithBlockParsers(gmparser.DefaultBlockParsers()...))
