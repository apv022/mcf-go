package mcf

import (
	"strings"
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
// found. In lenient mode, used for MCF 1.0 whose text defines no lexical
// grammar, marker lines may carry trailing whitespace.
func lexLesson(source string, lenient bool) (*lexedLesson, []lexProblem) {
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
		if lenient {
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
				if fence = openFence(lines[at]); fence != nil {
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
}

// splitBlocks separates the MCF fences in an activity body from the Markdown
// around them. Fences whose info string is not in names stay Markdown.
func splitBlocks(body []string, firstLine int, names map[string]bool) []block {
	var blocks []block
	start := 0
	flush := func(end int) {
		if end > start {
			blocks = append(blocks, block{text: strings.Join(body[start:end], "\n"), line: firstLine + start})
		}
	}
	for i := 0; i < len(body); i++ {
		fence := openFence(body[i])
		if fence == nil {
			continue
		}
		end := i + 1
		for end < len(body) && !fence.closes(body[end]) {
			end++
		}
		if names[fence.info] && end < len(body) {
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
			blocks = append(blocks, block{fence: fence.info, text: strings.Join(content, "\n"), line: firstLine + i + 1})
			start = end + 1
		}
		i = end
	}
	flush(len(body))
	return blocks
}
