package mcf

import (
	"bytes"
	"fmt"
	stdhtml "html"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// RenderOptions controls Render.
type RenderOptions struct {
	// Resolve maps the target of a link (media "") or of an image, audio or
	// video element (media "image", "audio" or "video") to the URL to use. It
	// receives every target except fragments. Return "" to leave the target
	// out: a link becomes plain text and media becomes its description.
	//
	// When Resolve is nil, http, https and mailto links are kept and everything
	// else is left out, so nothing is fetched when the page is displayed.
	Resolve func(target, media string) string
}

// Render converts one rich-content value to sanitized HTML. Math is emitted as
// <span class="math">TeX</span>, or class "math display", for a client-side TeX
// renderer. Raw HTML in the source is limited to a small set of passive
// elements without attributes that style, script or load anything.
func Render(source string, opt RenderOptions) string {
	return newRichText(source, opt.Resolve, nil).html
}

type richHTML struct {
	html      string
	sanitized bool // raw HTML was changed or removed
}

func linksOnly(target, media string) string {
	if s := scheme(target); media == "" && (isRemote(target) || s == "mailto") {
		return target
	}
	return ""
}

// newRichText renders source. extra, when set, returns trusted HTML to put
// inside and after an audio or video element.
func newRichText(source string, resolve func(target, media string) string, extra func(target string) (inside, after string)) richHTML {
	if resolve == nil {
		resolve = linksOnly
	}
	protected := protectMath(source)
	plain := richHTML{html: "<pre>" + stdhtml.EscapeString(source) + "</pre>"}
	if tooComplex(protected.text, DefaultLimits().RichTextBytes) != "" {
		return plain
	}
	data := []byte(protected.text)
	document := markdown.Parser().Parse(text.NewReader(data))

	// Give media directives and resolved targets to the sanitizer through the
	// tree: a media link loses its "@" and gets a marked destination.
	s := &sanitizer{protected: protected, resolve: resolve, extra: extra}
	_ = ast.Walk(document, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Link:
			target := stdhtml.UnescapeString(string(n.Destination))
			media := mediaKind(n, data)
			if media != "" {
				previous := n.PreviousSibling().(*ast.Text)
				previous.Segment = previous.Segment.WithStop(previous.Segment.Stop - 1)
			}
			n.Destination = s.keep(target, media, string(n.Title))
			n.Title = nil
		case *ast.Image:
			target := stdhtml.UnescapeString(string(n.Destination))
			n.Destination = s.keep(target, "image", string(n.Title))
			n.Title = nil
		}
		return ast.WalkContinue, nil
	})
	var rendered bytes.Buffer
	if err := markdown.Renderer().Render(&rendered, data, document); err != nil {
		return plain
	}
	nodes, err := html.ParseFragment(&rendered, &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil { // nested more deeply than any reader needs
		return plain
	}
	for _, n := range nodes {
		s.write(n, false)
	}
	return richHTML{s.out.String(), s.changed}
}

// sanitizer writes an HTML tree, keeping only what allowedElements names. It
// works on the output of the Markdown renderer, so a mistake in Markdown or raw
// HTML handling cannot get past it.
type sanitizer struct {
	out       strings.Builder
	protected protectedMath
	resolve   func(target, media string) string
	extra     func(target string) (inside, after string)
	targets   []keptTarget
	changed   bool
}

type keptTarget struct{ target, media, title string }

const targetPrefix = "mcf-target:"

// keep stores a target taken from the Markdown tree and returns the reference
// that stands for it. Raw HTML cannot use one: links and images written in raw
// HTML are not allowed at all, and a forged number only repeats a real target.
func (s *sanitizer) keep(target, media, title string) []byte {
	s.targets = append(s.targets, keptTarget{target, media, title})
	return fmt.Appendf(nil, "%s%d", targetPrefix, len(s.targets)-1)
}

func (s *sanitizer) kept(n *html.Node, attribute string) (keptTarget, bool) {
	number, ok := strings.CutPrefix(attributeOf(n, attribute), targetPrefix)
	index, err := strconv.Atoi(number)
	if !ok || err != nil || index < 0 || index >= len(s.targets) {
		return keptTarget{}, false
	}
	return s.targets[index], true
}

// allowedElements maps each permitted element to its permitted attributes. The
// Markdown renderer produces most of them; the rest are safe in raw HTML.
var allowedElements = map[string][]string{
	"p": nil, "h1": nil, "h2": nil, "h3": nil, "h4": nil, "h5": nil, "h6": nil,
	"blockquote": nil, "ul": nil, "ol": {"start"}, "li": nil, "hr": nil, "br": nil,
	"pre": nil, "code": {"class"}, "em": nil, "strong": nil, "del": nil,
	"table": nil, "thead": nil, "tbody": nil, "tfoot": nil, "tr": nil, "caption": nil,
	"th": {"style", "colspan", "rowspan", "scope"}, "td": {"style", "colspan", "rowspan"},
	"b": nil, "i": nil, "u": nil, "s": nil, "ins": nil, "sub": nil, "sup": nil,
	"small": nil, "mark": nil, "kbd": nil, "samp": nil, "var": nil, "abbr": {"title"},
	"cite": nil, "q": nil, "dfn": nil, "dl": nil, "dt": nil, "dd": nil,
	"details": nil, "summary": nil, "figure": nil, "figcaption": nil,
	"div": nil, "span": nil,
}

// removedElements lose their content too, because it is not text.
var removedElements = []string{"script", "style", "template", "iframe", "object", "embed", "noscript", "svg", "math", "title", "textarea", "select", "xmp", "noembed", "noframes", "plaintext", "head"}

var attributeValues = map[string]*regexp.Regexp{
	"start": regexp.MustCompile(`^[0-9]{1,9}$`), "colspan": regexp.MustCompile(`^[0-9]{1,3}$`), "rowspan": regexp.MustCompile(`^[0-9]{1,3}$`),
	"scope": regexp.MustCompile(`^(?:row|col)$`), "class": regexp.MustCompile(`^language-[A-Za-z0-9_+#.-]{1,40}$`),
	"style": regexp.MustCompile(`^text-align:(?:left|right|center)$`), "title": regexp.MustCompile(`(?s).*`),
}

var voidElements = []string{"br", "hr"}

func (s *sanitizer) write(n *html.Node, inCode bool) {
	switch n.Type {
	case html.TextNode:
		s.text(n.Data, inCode)
		return
	case html.CommentNode:
		return
	case html.ElementNode:
	default:
		s.changed = true
		return
	}
	children := func(inCode bool) {
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			s.write(child, inCode)
		}
	}
	switch {
	case n.Namespace != "" || slices.Contains(removedElements, n.Data):
		s.changed = true
		return
	case n.Data == "a":
		s.link(n, func() { children(inCode) })
		return
	case n.Data == "img":
		s.image(n)
		return
	}
	allowed, ok := allowedElements[n.Data]
	if !ok {
		s.changed = true
		children(inCode)
		return
	}
	if n.Data == "table" { // so a wide table scrolls instead of the page
		s.out.WriteString(`<div class="scroll">`)
		defer s.out.WriteString("</div>")
	}
	s.out.WriteString("<" + n.Data)
	for _, attribute := range n.Attr {
		value := attribute.Val
		if attribute.Key == "style" {
			value = strings.TrimSuffix(strings.ReplaceAll(value, " ", ""), ";")
		}
		if attribute.Namespace != "" || !slices.Contains(allowed, attribute.Key) || !attributeValues[attribute.Key].MatchString(value) {
			s.changed = true
			continue
		}
		s.out.WriteString(" " + attribute.Key + `="` + stdhtml.EscapeString(s.protected.restore(value)) + `"`)
	}
	s.out.WriteString(">")
	if slices.Contains(voidElements, n.Data) {
		return
	}
	children(inCode || n.Data == "code" || n.Data == "pre")
	s.out.WriteString("</" + n.Data + ">")
}

// text writes escaped text and turns math tokens into spans. Inside code the
// original source is restored instead.
func (s *sanitizer) text(value string, inCode bool) {
	if s.protected.token == nil || inCode {
		s.out.WriteString(stdhtml.EscapeString(s.protected.restore(value)))
		return
	}
	at := 0
	for _, match := range s.protected.token.FindAllStringSubmatchIndex(value, -1) {
		s.out.WriteString(stdhtml.EscapeString(value[at:match[0]]))
		math := s.protected.span(value[match[2]:match[3]])
		class := "math"
		if math.display {
			class = "math display"
		}
		s.out.WriteString(`<span class="` + class + `">` + stdhtml.EscapeString(math.tex) + "</span>")
		at = match[1]
	}
	s.out.WriteString(stdhtml.EscapeString(value[at:]))
}

func (s *sanitizer) link(n *html.Node, children func()) {
	target, ok := s.kept(n, "href")
	if !ok { // an autolink, or raw HTML
		target.target = attributeOf(n, "href")
		if !isRemote(target.target) && scheme(target.target) != "mailto" {
			s.changed = true
			children()
			return
		}
	}
	title := s.protected.restore(stdhtml.UnescapeString(target.title))
	url := target.target
	if !strings.HasPrefix(url, "#") {
		url = s.resolve(target.target, target.media)
	}
	url = safeURL(url)
	if target.media != "" {
		s.media(target, url, title)
		return
	}
	if url == "" || scheme(url) == "data" {
		children()
		return
	}
	s.out.WriteString(`<a href="` + stdhtml.EscapeString(url) + `"`)
	if title != "" {
		s.out.WriteString(` title="` + stdhtml.EscapeString(title) + `"`)
	}
	if isRemote(url) {
		s.out.WriteString(` rel="noopener noreferrer"`)
	}
	s.out.WriteString(">")
	children()
	s.out.WriteString("</a>")
}

func (s *sanitizer) media(target keptTarget, url, title string) {
	label := title
	if label == "" {
		label = strings.ToUpper(target.media[:1]) + target.media[1:]
	}
	if url == "" {
		s.out.WriteString(`<span class="unavailable">` + stdhtml.EscapeString(label) + "</span>")
		return
	}
	if isRemote(url) || scheme(url) == "youtube" {
		// Embedding would contact another server without being asked.
		s.out.WriteString(`<a class="remote" rel="noopener noreferrer" href="` + stdhtml.EscapeString(url) + `">` + stdhtml.EscapeString(label) + "</a>")
		return
	}
	inside, after := "", ""
	if s.extra != nil {
		inside, after = s.extra(target.target)
	}
	s.out.WriteString("<" + target.media + ` controls preload="metadata" src="` + stdhtml.EscapeString(url) + `" aria-label="` + stdhtml.EscapeString(label) + `">` + inside + "</" + target.media + ">")
	if title != "" {
		s.out.WriteString(`<span class="caption">` + stdhtml.EscapeString(title) + "</span>")
	}
	s.out.WriteString(after)
}

func (s *sanitizer) image(n *html.Node) {
	target, ok := s.kept(n, "src")
	alt := s.protected.restore(attributeOf(n, "alt"))
	if !ok { // raw HTML
		s.changed = true
		s.out.WriteString(stdhtml.EscapeString(alt))
		return
	}
	url := safeURL(s.resolve(target.target, target.media))
	switch {
	case url == "":
		s.out.WriteString(`<span class="unavailable">` + stdhtml.EscapeString(alt) + "</span>")
		return
	case isRemote(url):
		if alt == "" {
			alt = url
		}
		s.out.WriteString(`<a class="remote" rel="noopener noreferrer" href="` + stdhtml.EscapeString(url) + `">` + stdhtml.EscapeString(alt) + "</a>")
		return
	}
	s.out.WriteString(`<img src="` + stdhtml.EscapeString(url) + `" alt="` + stdhtml.EscapeString(alt) + `"`)
	if title := s.protected.restore(stdhtml.UnescapeString(target.title)); title != "" {
		s.out.WriteString(` title="` + stdhtml.EscapeString(title) + `"`)
	}
	s.out.WriteString(">")
}

func attributeOf(n *html.Node, name string) string {
	for _, attribute := range n.Attr {
		if attribute.Key == name && attribute.Namespace == "" {
			return attribute.Val
		}
	}
	return ""
}

// passiveData matches the data URLs that Export makes for packaged media. SVG
// is safe here because an <img> element does not run its scripts.
var passiveData = regexp.MustCompile(`^data:(?:image|audio|video)/[a-z0-9.+-]+;base64,[A-Za-z0-9+/=]*$`)

// safeURL is the last check on every URL, including those from Resolve.
func safeURL(url string) string {
	url = strings.ReplaceAll(strings.TrimSpace(url), " ", "%20")
	if strings.ContainsFunc(url, func(r rune) bool { return r < ' ' || r == '\\' || r == 0x7f }) || strings.HasPrefix(url, "//") {
		return ""
	}
	switch scheme(url) {
	case "", "http", "https", "mailto":
		return url
	case "data":
		if passiveData.MatchString(url) {
			return url
		}
	}
	return ""
}
