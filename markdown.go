package mcf

import (
	"errors"
	"fmt"
	"html"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
)

// markdown is CommonMark with GitHub tables and strikethrough. Raw HTML passes
// through because every rendered fragment is sanitized afterwards.
var markdown = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Strikethrough),
	goldmark.WithRendererOptions(gmhtml.WithUnsafe()),
)

// mathSpan is one recognised math expression with its TeX unchanged.
type mathSpan struct {
	tex     string
	display bool
}

func (m mathSpan) source() string {
	if m.display {
		return "$$" + m.tex + "$$"
	}
	return "$" + m.tex + "$"
}

// protectedMath is rich text whose math was replaced by inert tokens, because
// math is identified before Markdown is parsed and its content is opaque
// (MCF 1.1 section 12).
type protectedMath struct {
	text  string
	spans []mathSpan
	token *regexp.Regexp
}

// mathToken matches the tokens of ordinary text, which has no private-use
// characters of its own.
var mathToken = regexp.MustCompile("\uE000(\\d+)\uE001")

// protectMath replaces $...$ and $$...$$ outside code. Inline math stays on one
// line, and a backslash before a dollar sign makes it literal.
func protectMath(source string) protectedMath {
	if !strings.Contains(source, "$") {
		return protectedMath{text: source}
	}
	open := '\uE000'
	for strings.ContainsRune(source, open) || strings.ContainsRune(source, open+1) {
		if open += 2; open == 0xF8FE {
			open = 0xF0000
		}
	}
	p := protectedMath{token: mathToken}
	if open != '\uE000' {
		p.token = regexp.MustCompile(string(open) + `(\d+)` + string(open+1))
	}
	var out strings.Builder
	lineStart := true
	noClosing := map[int]bool{} // backtick runs known to have no partner
	for i := 0; i < len(source); {
		if lineStart {
			lineStart = false
			if end := skipFence(source, i); end > i {
				out.WriteString(source[i:end])
				i = end
				lineStart = true
				continue
			}
		}
		switch c := source[i]; c {
		case '\n':
			lineStart = true
		case '\\':
			if i+1 < len(source) && source[i+1] != '\n' {
				out.WriteByte(c)
				i++
			}
		case '`':
			run := 1
			for i+run < len(source) && source[i+run] == '`' {
				run++
			}
			end := i + run
			if !noClosing[run] {
				if closing := closingBackticks(source, i+run, run); closing > 0 {
					end = closing
				} else {
					noClosing[run] = true
				}
			}
			out.WriteString(source[i:end])
			i = end
			continue
		case '$':
			if tex, size, display := mathAt(source[i:]); size > 0 {
				out.WriteRune(open)
				out.WriteString(strconv.Itoa(len(p.spans)))
				out.WriteRune(open + 1)
				p.spans = append(p.spans, mathSpan{tex, display})
				i += size
				continue
			}
		}
		out.WriteByte(source[i])
		i++
	}
	p.text = out.String()
	return p
}

// restore puts the original math source back into text taken from the parsed
// document, for places that cannot hold markup.
func (p protectedMath) restore(s string) string {
	if p.token == nil {
		return s
	}
	return p.token.ReplaceAllStringFunc(s, func(token string) string {
		return p.span(p.token.FindStringSubmatch(token)[1]).source()
	})
}

func (p protectedMath) span(index string) mathSpan {
	i, err := strconv.Atoi(index)
	if err != nil || i >= len(p.spans) {
		return mathSpan{}
	}
	return p.spans[i]
}

func mathAt(s string) (tex string, size int, display bool) {
	delimiter := "$"
	if strings.HasPrefix(s, "$$") {
		delimiter, display = "$$", true
	}
	for i := len(delimiter); i < len(s); i++ {
		switch {
		case s[i] == '\\':
			i++
		case s[i] == '\n' && !display:
			return "", 0, false
		case strings.HasPrefix(s[i:], delimiter):
			if i == len(delimiter) {
				return "", 0, false
			}
			return s[len(delimiter):i], i + len(delimiter), display
		}
	}
	return "", 0, false
}

func skipFence(source string, start int) int {
	line := func(i int) (string, int) {
		if end := strings.IndexByte(source[i:], '\n'); end >= 0 {
			return source[i : i+end], i + end + 1
		}
		return source[i:], len(source)
	}
	first, next := line(start)
	fence := openFence(first)
	if fence == nil {
		return start
	}
	for next < len(source) {
		var current string
		current, next = line(next)
		if fence.closes(current) {
			break
		}
	}
	return next
}

func closingBackticks(source string, from, run int) int {
	for i := from; i < len(source); {
		if source[i] != '`' {
			i++
			continue
		}
		start := i
		for i < len(source) && source[i] == '`' {
			i++
		}
		if i-start == run {
			return i
		}
	}
	return -1
}

// reference is a link, image or media target in rich text.
type reference struct {
	target string
	media  bool // an image, audio or video rather than a link
}

// Bounds on work that Markdown lets a short text ask for.
const (
	// maxDelimiters bounds the bracket and emphasis characters in one run of
	// lines without a blank line. Parsing takes time quadratic in their number.
	maxDelimiters = 5000
	// maxTableCells bounds one table. Every row gets as many cells as the
	// header, however short its line is.
	maxTableCells = 500_000
	// minExpansion is what repeated link definitions may always expand to, as
	// in the CommonMark reference implementation.
	minExpansion = 100_000
)

// tooComplex says why rich text is refused before parsing, or returns "". The
// text has its math removed, so TeX does not count.
func tooComplex(text string, limit int) string {
	if len(text) > limit {
		return fmt.Sprintf("the text is longer than %d bytes", limit)
	}
	delimiters, lines, pipes, widest, blank := 0, 0, 0, 0, true
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '[', ']', '*', '_', '~':
			if delimiters++; delimiters > maxDelimiters {
				return fmt.Sprintf("one paragraph has more than %d Markdown delimiters", maxDelimiters)
			}
			blank = false
		case '|':
			pipes++
			blank = false
		case '\n':
			lines++
			widest = max(widest, pipes)
			pipes = 0
			if blank {
				delimiters, lines, widest = 0, 0, 0
			} else if widest*lines > maxTableCells {
				return fmt.Sprintf("one table has more than %d cells", maxTableCells)
			}
			blank = true
		case ' ', '\t':
		default:
			blank = false
		}
	}
	return ""
}

// parseMarkdown parses text returned by protectMath. The problem says why the
// text is refused, or is "".
func parseMarkdown(protected string, limit int) (document ast.Node, data []byte, problem string) {
	if problem := tooComplex(protected, limit); problem != "" {
		return nil, nil, problem
	}
	data = []byte(protected)
	document = markdown.Parser().Parse(text.NewReader(data))
	// Every use of a link definition repeats its target and title.
	expanded := 0
	_ = ast.Walk(document, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch n := n.(type) {
			case *ast.Image:
				expanded += len(n.Destination) + len(n.Title)
			case *ast.Link:
				expanded += len(n.Destination) + len(n.Title)
			}
		}
		return ast.WalkContinue, nil
	})
	if expanded > max(len(data), minExpansion) {
		return nil, nil, fmt.Sprintf("the link definitions expand to %d bytes", expanded)
	}
	return document, data, ""
}

// references lists the link and media targets in text returned by protectMath.
func references(protected string, limit int) (found []reference, problem string) {
	if !strings.Contains(protected, "[") {
		return nil, tooComplex(protected, limit)
	}
	document, data, problem := parseMarkdown(protected, limit)
	if problem != "" {
		return nil, problem
	}
	_ = ast.Walk(document, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Image:
			found = append(found, reference{html.UnescapeString(string(n.Destination)), true})
		case *ast.Link:
			found = append(found, reference{html.UnescapeString(string(n.Destination)), mediaKind(n, data) != ""})
		}
		return ast.WalkContinue, nil
	})
	return found, ""
}

// mediaKind recognises @[audio](...) and @[video](...), which CommonMark parses
// as "@" followed by a link. It returns "audio", "video" or "".
func mediaKind(link *ast.Link, source []byte) string {
	previous, ok := link.PreviousSibling().(*ast.Text)
	if !ok || !strings.HasSuffix(string(previous.Value(source)), "@") {
		return ""
	}
	label, ok := link.FirstChild().(*ast.Text)
	if !ok || label.NextSibling() != nil {
		return ""
	}
	if kind := string(label.Value(source)); kind == "audio" || kind == "video" {
		return kind
	}
	return ""
}

var (
	schemePattern  = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):`)
	youtubePattern = regexp.MustCompile(`^(?i:youtube):[A-Za-z0-9_-]+$`)
)

func scheme(target string) string {
	if match := schemePattern.FindStringSubmatch(target); match != nil {
		return strings.ToLower(match[1])
	}
	return ""
}

func isRemote(target string) bool {
	s := scheme(target)
	return s == "http" || s == "https"
}

// activeSchemes can run code or read local files when followed.
var activeSchemes = map[string]bool{"javascript": true, "vbscript": true, "data": true, "file": true, "blob": true, "filesystem": true, "view-source": true}

// localTarget resolves a relative reference in file to a package path. The
// second form is the target with URL escapes and any query or fragment removed.
func localTarget(file, target string) (literal, decoded string) {
	base := path.Dir(file)
	decoded = target
	if i := strings.IndexAny(decoded, "?#"); i >= 0 {
		decoded = decoded[:i]
	}
	if unescaped, err := url.PathUnescape(decoded); err == nil {
		decoded = unescaped
	}
	return path.Join(base, target), path.Join(base, decoded)
}

func escapesRoot(target string) bool {
	return target == ".." || strings.HasPrefix(target, "../") || strings.HasPrefix(target, "/")
}

func (p *parser) richText(n *node, file, object string) {
	if n.text() != "" {
		p.richReferences(n.str, file, object, n.line, n.column)
	}
}

// richReferences checks every link, image and media target of a rich-text
// value. With column 0, line is the first line of the text and the target is
// searched for to give a more exact one.
func (p *parser) richReferences(source, file, object string, line, column int) {
	if err := p.ctx.Err(); err != nil {
		p.fail(err)
		return
	}
	protected := protectMath(source).text
	found, problem := references(protected, p.limits.RichTextBytes)
	if problem != "" {
		p.reportAt("MCF_SECURITY_POLICY_REJECTED", file, line, column, object, "%s", problem)
		return
	}
	for _, r := range found {
		code, problem := p.checkReference(r, file)
		if code == "" {
			continue
		}
		at := line
		if column == 0 {
			if i := strings.Index(source, r.target); i >= 0 {
				at += strings.Count(source[:i], "\n")
			}
		}
		p.reportAt(code, file, at, column, object, "%s: %q", problem, clip(r.target))
	}
}

func (p *parser) checkReference(r reference, file string) (code, problem string) {
	target := r.target
	if target == "" || target[0] == '#' || target[0] == '?' {
		return "", ""
	}
	if strings.ContainsAny(target, "\\\x00") || target[0] == '/' || hasDrive(target) {
		return "MCF_PATH_INVALID", "not a permitted relative path"
	}
	switch s := scheme(target); {
	case s == "":
	case s == "asset" && !p.edition.legacy:
		if !p.assets[target[len("asset:"):]] {
			return "MCF_ASSET_REFERENCE_UNRESOLVED", "no asset with this ID is declared"
		}
		return "", ""
	case s == "youtube":
		if !youtubePattern.MatchString(target) {
			return "MCF_PATH_INVALID", "malformed YouTube reference"
		}
		return "", ""
	case activeSchemes[s]:
		return "MCF_SECURITY_POLICY_REJECTED", "this URI scheme can run code or read local files"
	case s == "http" || s == "https":
		if parsed, err := url.Parse(target); err != nil || parsed.Host == "" {
			return "MCF_PATH_INVALID", "malformed URL"
		}
		return "", ""
	case r.media:
		return "MCF_FILE_MISSING", "unknown media provider"
	default:
		return "", ""
	}
	literal, decoded := localTarget(file, target)
	if escapesRoot(literal) || escapesRoot(decoded) {
		return "MCF_PATH_TRAVERSAL", "the reference leaves the package"
	}
	for _, candidate := range []string{literal, decoded} {
		directory, found, err := p.files.stat(candidate)
		if errors.Is(err, errEscapes) {
			return "MCF_PATH_TRAVERSAL", err.Error()
		}
		if err != nil {
			p.fail(err)
			return "", ""
		}
		if found && !directory {
			return "", ""
		}
	}
	return "MCF_FILE_MISSING", "the referenced file does not exist"
}
