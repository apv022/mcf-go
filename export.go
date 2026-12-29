package mcf

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/apv022/mcf-go/expr"
)

//go:embed reader
var readerFiles embed.FS

// Export writes a validated package as one HTML file that works offline, with
// its images, media, scripts and fonts inside.
//
// Files must be the package's own files, from Source.FS. The diagnostics are
// warnings about what the page leaves out: raw HTML that was sanitized and
// remote media that is linked instead of loaded.
func Export(ctx context.Context, p *Package, files fs.FS, w io.Writer) ([]Diagnostic, error) {
	e := newExporter(ctx, p, files, true)
	page := e.page("overview", e.pkg.Title)
	page.Overview = true
	for i := range e.lessons {
		page.Lessons = append(page.Lessons, e.lesson(i))
	}
	page.Credits = e.credits()
	html, err := e.render(page)
	if err != nil {
		return nil, err
	}
	_, err = w.Write(html)
	return e.diags.list, err
}

// ExportSite writes a validated package as a folder of HTML pages that works
// offline without a server: index.html, one page per lesson, the reader's own
// files, and the packaged files that the content uses. The folder must not
// exist yet, and a failure leaves none behind. See Export for the arguments.
func ExportSite(ctx context.Context, p *Package, files fs.FS, dir string) ([]Diagnostic, error) {
	if _, err := os.Lstat(dir); err == nil {
		return nil, fmt.Errorf("mcf: %s already exists", dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	staging, err := os.MkdirTemp(filepath.Dir(dir), ".mcf-export-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(staging)
	e := newExporter(ctx, p, files, false)
	e.write = func(name string, data []byte) error {
		target := filepath.Join(staging, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	}
	index := e.page("overview", p.Title)
	index.Overview = true
	index.Credits = e.credits()
	pages := map[string]*exportPage{"index.html": index}
	for i := range e.lessons {
		page := e.page(e.lessons[i].Anchor, e.lessons[i].Title+" - "+p.Title)
		page.Lessons = []*lessonView{e.lesson(i)}
		pages[e.lessons[i].Href] = page
	}
	for _, name := range sortedKeys(pages) {
		html, err := e.render(pages[name])
		if err != nil {
			return nil, err
		}
		if err := e.write(name, html); err != nil {
			return nil, err
		}
	}
	err = fs.WalkDir(readerFiles, "reader", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || strings.HasSuffix(name, ".tmpl") || strings.Contains(name, "/katex/") && !e.math {
			return err
		}
		if strings.HasPrefix(path.Base(name), "figures.") && !e.mounts {
			return nil
		}
		data, err := readerFiles.ReadFile(name)
		if err != nil {
			return err
		}
		return e.write(name, data)
	})
	if err == nil {
		err = os.Chmod(staging, 0o755)
	}
	if err == nil {
		err = os.Rename(staging, dir)
	}
	return e.diags.list, err
}

type exporter struct {
	ctx    context.Context
	pkg    *Package
	files  *files
	single bool
	write  func(name string, data []byte) error // folder form
	diags  *collector
	err    error
	math   bool
	mounts bool // there are figures, and the runtime that makes them interactive

	contents []contentsGroup
	lessons  []*link
	sources  []*Lesson         // same order as lessons
	pages    map[string]string // lesson file to page address
	assets   map[string]*Asset
	urls     map[string]string // packaged file to address in the export
}

type link struct{ Title, Href, Anchor string }

type contentsGroup struct {
	Title string
	Metadata
	Lessons []*link
}

type exportPage struct {
	Package    *Package
	Title      string
	Dir        string
	Policy     string
	Single     bool
	Math       bool
	Figures    bool
	Home       string
	Current    string
	Contents   []contentsGroup
	Overview   bool
	Cover      template.URL
	Credits    []credit
	Lessons    []*lessonView
	KatexCSS   template.CSS
	ReaderCSS  template.CSS
	KatexJS    template.JS
	EvaluateJS template.JS
	ReaderJS   template.JS
	FiguresCSS template.CSS
	FiguresJS  template.JS
}

type lessonView struct {
	Lesson         *Lesson
	Anchor         string
	Completion     *completionView
	Activities     []activityView
	Previous, Next *link
}

type completionView struct {
	All, Any     []*completionView
	Title        string
	Href         string
	Requirement  string
	MinimumScore *float64
}

func describeCompletion(lesson *Lesson, anchor string, c Completion) *completionView {
	view := &completionView{Requirement: c.Requirement, MinimumScore: c.MinimumScore, Title: "a question", Href: "#" + anchor + "." + c.Question}
	for _, part := range c.All {
		view.All = append(view.All, describeCompletion(lesson, anchor, part))
	}
	for _, part := range c.Any {
		view.Any = append(view.Any, describeCompletion(lesson, anchor, part))
	}
	if c.Activity != "" {
		view.Title, view.Href = c.Activity, "#"+anchor+"."+c.Activity
		for _, a := range lesson.Activities {
			if a.ID == c.Activity {
				view.Title = firstText(a.Title, strings.ToUpper(a.Type[:1])+a.Type[1:])
			}
		}
	}
	return view
}

type activityView struct {
	Activity *Activity
	Anchor   string
	Body     template.HTML
	Rubric   template.HTML
	Scored   bool // submitted and scored as a whole
}

type questionView struct {
	Question    *Question
	Anchor      string
	Definition  definition
	Grouped     bool // several controls share the prompt
	Checkable   bool
	Scored      bool
	Answer      template.HTML
	Rubric      template.HTML
	FigureHref  string // of the figure that belongs to the question
	NeedsFigure bool   // it can be answered only with an interactive figure
	Interactive bool   // the page contains the runtime that makes figures interactive
}

type figureView struct {
	Anchor, ID           string
	Title, Text, Caption template.HTML
	Description          string
	Image                template.URL
	Columns              []template.HTML
	Rows                 [][]template.HTML
	Data, Context        string // JSON; Context only with the runtime
}

type stepsView struct {
	Anchor  string
	Example *WorkedExample
	Steps   []stepView
}

type stepView struct {
	Step       *Step
	Number     int
	Check      template.HTML
	FigureHref string
	FigureSet  string // JSON
}

type credit struct {
	Asset      *Asset
	Media      template.HTML
	Transcript template.HTML
}

func newExporter(ctx context.Context, p *Package, fsys fs.FS, single bool) *exporter {
	e := &exporter{
		ctx: ctx, pkg: p, files: &files{fsys: fsys}, single: single,
		diags:  &collector{limit: DefaultLimits().Diagnostics, list: []Diagnostic{}},
		assets: map[string]*Asset{}, urls: map[string]string{}, pages: map[string]string{},
	}
	for i := range p.Assets {
		e.assets[p.Assets[i].ID] = &p.Assets[i]
	}
	add := func(group *contentsGroup, lesson *Lesson) {
		l := &link{Title: lesson.Title, Anchor: "lesson-" + lesson.ID, Href: "lesson-" + lesson.ID + ".html"}
		if single {
			l.Href = "#" + l.Anchor
		}
		group.Lessons = append(group.Lessons, l)
		e.lessons = append(e.lessons, l)
		e.sources = append(e.sources, lesson)
		e.pages[lesson.Source] = l.Href
	}
	for i := range p.Chapters {
		group := contentsGroup{Title: p.Chapters[i].Title, Metadata: p.Chapters[i].Metadata}
		for j := range p.Chapters[i].Lessons {
			add(&group, &p.Chapters[i].Lessons[j])
		}
		e.contents = append(e.contents, group)
	}
	if p.Kind != KindCourse {
		var group contentsGroup
		for _, lesson := range p.AllLessons() {
			add(&group, lesson)
		}
		if p.Kind == KindQuestionBank {
			add(&group, bankLesson(p))
		}
		e.contents = append(e.contents, group)
	}
	return e
}

// bankLesson shows a question bank as one practice activity.
func bankLesson(p *Package) *Lesson {
	activity := Activity{ID: "questions", Type: "practice", Questions: p.Questions}
	for i := range p.Questions {
		activity.Content += questionPlaceholder(&p.Questions[i]) + "\n"
	}
	lesson := &Lesson{ID: "questions", Title: "Questions", Source: p.Entry, Activities: []Activity{activity}}
	if p.Bank != nil {
		lesson.Title, lesson.Description = p.Bank.Title, p.Bank.Description
	}
	return lesson
}

// questionPlaceholder is the content line that marks where q belongs.
func questionPlaceholder(q *Question) string {
	if q.SourceReference != nil {
		return referencePlaceholder(*q.SourceReference)
	}
	return `<div data-mcf-question="` + q.ID + `"></div>`
}

func referencePlaceholder(r Reference) string {
	return `<div data-mcf-question-ref="` + r.Bank + ":" + r.Question + `"></div>`
}

func (e *exporter) page(current, title string) *exportPage {
	home := "index.html"
	if e.single {
		home = "#overview"
	}
	page := &exportPage{Package: e.pkg, Title: title, Dir: "ltr", Single: e.single, Home: home, Current: current, Contents: e.contents}
	switch language, _, _ := strings.Cut(strings.ToLower(e.pkg.Language), "-"); language {
	case "ar", "arc", "ckb", "dv", "fa", "he", "ks", "ps", "sd", "ug", "ur", "yi":
		page.Dir = "rtl"
	}
	if e.pkg.Cover != "" && !isRemote(e.pkg.Cover) && current == "overview" {
		page.Cover = template.URL(e.address(path.Clean(e.pkg.Cover), "image"))
	}
	return page
}

func readerFile(name string) string {
	data, err := readerFiles.ReadFile("reader/" + name)
	if err != nil {
		panic(err) // embedded at build time
	}
	return string(data)
}

// figureScript returns the optional runtime for interactive figures, or "". It
// is one self-contained file that defines MCFFigures; reader.js calls it for
// every element <div class="mcf-figure" data-figure="JSON">, whose content is the
// static form of the figure. scripts/update-figures.sh copies it.
var figureScript = sync.OnceValue(func() string {
	data, _ := readerFiles.ReadFile("reader/figures.js")
	return string(data)
})

var fontSource = regexp.MustCompile(`url\(fonts/([A-Za-z0-9_-]+\.woff2)\) format\("woff2"\),url\([^)]*\) format\("woff"\),url\([^)]*\) format\("truetype"\)`)

// inlineKatexCSS puts the fonts into the stylesheet.
var inlineKatexCSS = sync.OnceValue(func() string {
	return fontSource.ReplaceAllStringFunc(readerFile("katex/katex.min.css"), func(source string) string {
		font := readerFile("katex/fonts/" + fontSource.FindStringSubmatch(source)[1])
		return "url(data:font/woff2;base64," + base64.StdEncoding.EncodeToString([]byte(font)) + `) format("woff2")`
	})
})

func (e *exporter) render(page *exportPage) ([]byte, error) {
	if e.err == nil {
		e.err = e.ctx.Err()
	}
	if e.err != nil {
		return nil, e.err
	}
	page.Math = e.math
	page.Figures = e.mounts
	if e.single {
		scripts := []string{readerFile("evaluate.js"), readerFile("reader.js")}
		page.ReaderCSS = template.CSS(readerFile("reader.css"))
		page.EvaluateJS, page.ReaderJS = template.JS(scripts[0]), template.JS(scripts[1])
		if page.Math {
			page.KatexCSS = template.CSS(inlineKatexCSS())
			page.KatexJS = template.JS(readerFile("katex/katex.min.js"))
			scripts = append(scripts, string(page.KatexJS))
		}
		if page.Figures {
			page.FiguresCSS, page.FiguresJS = template.CSS(readerFile("figures.css")), template.JS(figureScript())
			scripts = append(scripts, figureScript())
		}
		var hashes strings.Builder
		for _, script := range scripts {
			sum := sha256.Sum256([]byte(script))
			hashes.WriteString(" 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'")
		}
		page.Policy = "default-src 'none'; script-src" + hashes.String() + "; style-src 'unsafe-inline'; img-src data:; media-src data:; font-src data:; base-uri 'none'; form-action 'none'"
	} else {
		// file: is needed where a browser does not treat local files as 'self'.
		page.Policy = "default-src 'none'; script-src 'self' file:; style-src 'self' file: 'unsafe-inline'; img-src 'self' file:; media-src 'self' file: data:; font-src 'self' file:; base-uri 'none'; form-action 'none'"
	}
	r, err := e.richer(manifestFile)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := r.templates.ExecuteTemplate(&out, "page", page); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// exportTemplates parses the page templates. They are cloned before use, with
// "rich" replaced, because links in rich text are relative to the lesson file.
var exportTemplates = sync.OnceValues(func() (*template.Template, error) {
	return template.New("").Funcs(template.FuncMap{
		"rich":         func(string) template.HTML { return "" },
		"join":         func(list []string) string { return strings.Join(list, ", ") },
		"remote":       isRemote,
		"letter":       func(i int) string { return letter(i) },
		"number":       func(i int) int { return i + 1 },
		"percent":      func(value *float64) string { return strconv.FormatFloat(*value*100, 'f', -1, 64) + "%" },
		"level":        levelText,
		"duration":     durationText,
		"kind":         func(kind string) string { return strings.ToUpper(kind[:1]) + kind[1:] },
		"feedback":     newFeedbackView,
		"requirements": requirementsText,
		"requirement": func(name string) string {
			if name == "manually_marked_complete" {
				return "marked complete by you"
			}
			return name
		},
		"relationship": func(kind string) string {
			return map[string]string{
				"translation_of": "Translation of", "has_translation": "Translated in", "is_version_of": "Version of",
				"has_version": "Has the version", "derived_from": "Derived from", "requires": "Requires", "supplements": "Supplements",
			}[kind]
		},
	}).ParseFS(readerFiles, "reader/page.tmpl")
})

func letter(i int) string {
	if i < 26 {
		return string(rune('A' + i))
	}
	return letter(i/26-1) + letter(i%26)
}

func levelText(level any) string {
	if fields, ok := level.(map[string]any); ok {
		level = fields["label"]
	}
	return fmt.Sprint(level)
}

var durationPart = regexp.MustCompile(`([0-9.]+)([YMWDHS])`)

func durationText(duration string) string {
	date, clock, _ := strings.Cut(strings.TrimPrefix(duration, "P"), "T")
	var parts []string
	for i, half := range []string{date, clock} {
		units := map[string]string{"Y": "year", "M": "month", "W": "week", "D": "day"}
		if i == 1 {
			units = map[string]string{"H": "hour", "M": "minute", "S": "second"}
		}
		for _, match := range durationPart.FindAllStringSubmatch(half, -1) {
			text := match[1] + " " + units[match[2]]
			if match[1] != "1" {
				text += "s"
			}
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, " ")
}

type feedbackView struct{ Name, Text string }

func newFeedbackView(kind string, entry any) feedbackView {
	switch entry := entry.(type) {
	case Option:
		return feedbackView{kind + "/" + entry.ID, entry.Feedback}
	case Item:
		return feedbackView{kind + "/" + entry.ID, entry.Feedback}
	}
	return feedbackView{}
}

func plural(n int, word string) string {
	if n != 1 {
		word += "s"
	}
	return fmt.Sprintf("%d %s", n, word)
}

func requirementsText(q *Question) string {
	var parts []string
	if q.MinimumWords > 0 {
		parts = append(parts, "at least "+plural(q.MinimumWords, "word"))
	}
	if q.MinimumSentences > 0 {
		parts = append(parts, "at least "+plural(q.MinimumSentences, "sentence"))
	}
	if len(q.Keywords) > 0 {
		text := "these keywords: "
		if q.MinimumKeywords > 0 && q.MinimumKeywords < len(q.Keywords) {
			text = fmt.Sprintf("at least %d of these keywords: ", q.MinimumKeywords)
		}
		parts = append(parts, text+strings.Join(q.Keywords, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return "Write " + strings.Join(parts, "; ") + "."
}

// richer renders rich text of one source file.
type richer struct {
	e         *exporter
	file      string
	templates *template.Template
}

func (e *exporter) richer(file string) (*richer, error) {
	base, err := exportTemplates()
	if err != nil {
		return nil, err
	}
	templates, err := base.Clone()
	if err != nil {
		return nil, err
	}
	r := &richer{e: e, file: file}
	r.templates = templates.Funcs(template.FuncMap{"rich": r.rich})
	return r, nil
}

func (r *richer) rich(source string) template.HTML {
	rendered := newRichText(source, r.resolve, r.mediaExtras)
	if rendered.sanitized {
		r.e.diags.add(Diagnostic{Code: "MCF_RAW_HTML_SANITIZED", File: r.file, Message: "raw HTML was removed or reduced"})
	}
	if strings.Contains(rendered.html, `<span class="math`) {
		r.e.math = true
	}
	return template.HTML(rendered.html)
}

func (r *richer) execute(name string, data any) template.HTML {
	var out bytes.Buffer
	if err := r.templates.ExecuteTemplate(&out, name, data); err != nil && r.e.err == nil {
		r.e.err = err
	}
	return template.HTML(out.String())
}

// resolve maps a target in rich text to an address in the export.
func (r *richer) resolve(target, media string) string {
	switch s := scheme(target); {
	case s == "asset":
		if asset := r.e.assets[target[len("asset:"):]]; asset != nil {
			return r.e.address(path.Clean(asset.Source), media)
		}
		return ""
	case s == "youtube":
		if media != "" {
			r.remote(target)
		}
		return "https://www.youtube.com/watch?v=" + url.QueryEscape(target[len("youtube:"):])
	case s == "http" || s == "https":
		if media != "" {
			r.remote(target)
		}
		return target
	case s == "mailto" && media == "":
		return target
	case s != "":
		return ""
	}
	literal, decoded := localTarget(r.file, target)
	for _, candidate := range []string{literal, decoded} {
		if page, ok := r.e.pages[candidate]; ok && media == "" {
			return page
		}
		if directory, found, err := r.e.files.stat(candidate); err == nil && found && !directory {
			return r.e.address(candidate, media)
		}
	}
	return ""
}

func (r *richer) remote(target string) {
	r.e.diags.add(Diagnostic{Code: "MCF_REMOTE_RESOURCE_UNAVAILABLE", File: r.file, Message: "remote media is linked, not loaded: " + clip(target)})
}

// mediaTypes lists the file types a page may show. Everything else that content
// links to is offered only if browsers do not run it.
var mediaTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".avif": "image/avif", ".svg": "image/svg+xml", ".bmp": "image/bmp",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".oga": "audio/ogg", ".ogg": "audio/ogg",
	".opus": "audio/ogg", ".wav": "audio/wav", ".flac": "audio/flac",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm", ".ogv": "video/ogg", ".mov": "video/quicktime",
}

var linkedTypes = map[string]bool{
	".pdf": true, ".txt": true, ".csv": true, ".tsv": true, ".vtt": true, ".srt": true, ".json": true, ".yaml": true, ".zip": true,
	".docx": true, ".xlsx": true, ".pptx": true, ".odt": true, ".ods": true, ".odp": true, ".epub": true, ".py": true, ".m": true, ".ipynb": true, ".ggb": true, ".md": true,
}

// address makes a packaged file available and returns its URL, or "" when the
// export cannot offer it.
func (e *exporter) address(file, media string) string {
	extension := strings.ToLower(path.Ext(file))
	mediaType := mediaTypes[extension]
	if media != "" && !strings.HasPrefix(mediaType, media+"/") && !(media == "video" && extension == ".ogg") {
		return ""
	}
	if media == "" && (e.single || extension == ".svg" || mediaType == "" && !linkedTypes[extension]) {
		// Browsers refuse to open data URLs as pages, and SVG opened as a page
		// could run scripts.
		return ""
	}
	if known, ok := e.urls[file]; ok {
		return known
	}
	if e.err != nil {
		return ""
	}
	if e.err = e.ctx.Err(); e.err != nil {
		return ""
	}
	data, err := e.files.read(file, DefaultLimits().EntryBytes)
	if err != nil {
		e.err = fmt.Errorf("mcf: %s: %w", file, err)
		return ""
	}
	if e.single {
		e.urls[file] = "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data)
	} else {
		if err := e.write("files/"+file, data); err != nil {
			e.err = err
			return ""
		}
		segments := strings.Split(file, "/")
		for i := range segments {
			segments[i] = url.PathEscape(segments[i])
		}
		e.urls[file] = "files/" + strings.Join(segments, "/")
	}
	return e.urls[file]
}

// mediaExtras adds caption tracks and a link to the transcript of a declared
// asset.
func (r *richer) mediaExtras(target string) (inside, after string) {
	id, ok := strings.CutPrefix(target, "asset:")
	asset := r.e.assets[id]
	if !ok || asset == nil {
		return "", ""
	}
	for _, caption := range asset.Captions {
		if !strings.EqualFold(path.Ext(caption.Source), ".vtt") {
			continue
		}
		data, err := r.e.files.read(path.Clean(caption.Source), DefaultLimits().SourceBytes)
		if err != nil {
			continue
		}
		// Browsers refuse caption files next to a local page, so inline them.
		inside += fmt.Sprintf(`<track kind="%s" srclang="%s" label="%s" src="data:text/vtt;base64,%s">`,
			template.HTMLEscapeString(caption.Kind), template.HTMLEscapeString(caption.Language), template.HTMLEscapeString(caption.Language), base64.StdEncoding.EncodeToString(data))
	}
	home := "index.html"
	if r.e.single {
		home = ""
	}
	return inside, ` <a class="caption" href="` + home + "#asset-" + id + `">Credits and alternatives</a>`
}

func (e *exporter) credits() []credit {
	r, err := e.richer(manifestFile)
	if err != nil {
		e.err = err
		return nil
	}
	var list []credit
	for i := range e.pkg.Assets {
		asset := &e.pkg.Assets[i]
		item := credit{Asset: asset}
		show := func(source, label string) {
			file := path.Clean(source)
			kind, _, _ := strings.Cut(mediaTypes[strings.ToLower(path.Ext(file))], "/")
			address, text := e.address(file, kind), template.HTMLEscapeString(label)
			switch {
			case address == "":
				item.Media += template.HTML(`<p class="unavailable">` + text + ": " + template.HTMLEscapeString(source) + "</p>")
			case kind == "image":
				item.Media += template.HTML(`<figure><img src="` + address + `" alt="` + text + `"></figure>`)
			case kind != "":
				item.Media += template.HTML(`<figure><` + kind + ` controls preload="metadata" src="` + address + `" aria-label="` + text + `"></` + kind + `><figcaption class="caption">` + text + "</figcaption></figure>")
			default:
				item.Media += template.HTML(`<p><a href="` + address + `">` + text + "</a></p>")
			}
		}
		if e.pkg.Kind == KindAssetCollection {
			show(asset.Source, firstText(asset.Title, asset.ID))
		}
		if asset.AudioDescription != nil {
			show(asset.AudioDescription.Source, "Audio description")
		}
		for _, alternate := range asset.Alternates {
			show(alternate.Source, firstText(alternate.Description, strings.ReplaceAll(alternate.Purpose, "_", " ")))
		}
		if asset.Transcript != nil {
			file := path.Clean(asset.Transcript.Source)
			if data, err := e.files.read(file, DefaultLimits().SourceBytes); err == nil {
				if strings.EqualFold(path.Ext(file), ".md") {
					item.Transcript = (&richer{e: e, file: file, templates: r.templates}).rich(string(data))
				} else {
					item.Transcript = template.HTML("<pre>" + template.HTMLEscapeString(string(data)) + "</pre>")
				}
			}
		}
		list = append(list, item)
	}
	return list
}

func firstText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func (e *exporter) lesson(i int) *lessonView {
	lesson := e.sources[i]
	view := &lessonView{Lesson: lesson, Anchor: e.lessons[i].Anchor}
	if lesson.Completion != nil {
		view.Completion = describeCompletion(lesson, view.Anchor, *lesson.Completion)
	}
	if i > 0 {
		view.Previous = e.lessons[i-1]
	}
	if i+1 < len(e.lessons) {
		view.Next = e.lessons[i+1]
	}
	r, err := e.richer(lesson.Source)
	if err != nil {
		e.err = err
		return view
	}
	if e.pkg.MCF == Candidate {
		here := CandidateCapabilities()
		for _, id := range lesson.Fallbacks(here.QuestionTypes, here.Features) {
			e.diags.add(Diagnostic{Code: "MCF_FEATURE_FALLBACK", File: lesson.Source, ObjectID: id, Message: "the page shows the static form"})
		}
	}
	rubric := func(id string) template.HTML {
		for _, list := range [][]Rubric{lesson.Rubrics, e.pkg.Rubrics} {
			for i := range list {
				if id != "" && list[i].ID == id {
					return r.execute("rubric", &list[i])
				}
			}
		}
		return ""
	}
	for i := range lesson.Activities {
		a := &lesson.Activities[i]
		item := activityView{Activity: a, Anchor: view.Anchor + "." + a.ID, Rubric: rubric(a.Rubric), Scored: a.Type == "assessment" && len(a.Questions) > 0}
		question := func(q *Question, scored bool) template.HTML {
			data := questionView{
				Question:    q,
				Anchor:      view.Anchor + "." + strings.ReplaceAll(q.Key(), ":", "."),
				Definition:  define(q),
				Grouped:     slices.Contains([]string{"multiple_choice", "multiple_select", "true_false", "matching", "ordering", "matrix", "observation"}, q.Type),
				Checkable:   q.mode() == EvaluationAutomatic || q.mode() == EvaluationCompletion,
				Scored:      scored,
				Answer:      r.answer(q),
				Rubric:      rubric(q.Rubric),
				NeedsFigure: q.needsFigure(),
				Interactive: figureScript() != "",
			}
			if q.Figure != "" {
				data.FigureHref = "#" + figureAnchor(view.Anchor, q.Figure)
			}
			return r.execute("question", data)
		}
		item.Body = r.activityBody(a, func(q *Question) template.HTML { return question(q, item.Scored) }, func(b *Block) template.HTML {
			if b.Kind == BlockFigure {
				return r.figure(b, view.Anchor)
			}
			return r.workedExample(b, view.Anchor, question)
		})
		view.Activities = append(view.Activities, item)
	}
	return view
}

// activityBody renders the content as one document, so that link definitions
// and lists work across questions, and puts the questions in afterwards.
func (r *richer) activityBody(a *Activity, question func(*Question) template.HTML, block func(*Block) template.HTML) template.HTML {
	inserts := map[string]template.HTML{} // placeholder line to HTML
	for i := range a.Questions {
		inserts[questionPlaceholder(&a.Questions[i])] = question(&a.Questions[i])
	}
	for _, reference := range a.QuestionReferences {
		if line := referencePlaceholder(reference); inserts[line] == "" {
			inserts[line] = template.HTML(`<p class="unavailable">Question ` + template.HTMLEscapeString(reference.Question) + ` of the question bank ` + template.HTMLEscapeString(reference.Bank) + ` is not included.</p>`)
		}
	}
	for i := range a.Blocks {
		if b := &a.Blocks[i]; b.Kind == BlockFigure || b.Kind == BlockSteps {
			id := blockID(b)
			inserts[blockPlaceholder(b.Kind, id)] = block(b)
		}
	}
	// The marker has no meaning in Markdown or HTML and is not in the content.
	marker := '\uF000'
	for strings.ContainsRune(a.Content, marker) {
		marker++
	}
	lines := strings.Split(a.Content, "\n")
	var placed []template.HTML
	for i, line := range lines {
		if insert, ok := inserts[line]; ok {
			delete(inserts, line)
			lines[i] = "\n" + string(marker) + strconv.Itoa(len(placed)) + string(marker) + "\n"
			placed = append(placed, insert)
		}
	}
	body := string(r.rich(strings.Join(lines, "\n")))
	for i, insert := range placed {
		before, after, found := strings.Cut(body, "<p>"+string(marker)+strconv.Itoa(i)+string(marker)+"</p>")
		if !found { // the text was too complex to render, so it has no paragraphs
			before, after = body, ""
		}
		body = before + string(insert) + after
	}
	return template.HTML(body)
}

// blockID returns the ID in the source of a figure or worked example.
func blockID(b *Block) string {
	var block struct {
		ID string `json:"id"`
	}
	source := b.Figure
	if b.Kind == BlockSteps {
		source = b.Steps
	}
	json.Unmarshal(source, &block) // the model comes from Parse
	return block.ID
}

func figureAnchor(lesson, id string) string { return lesson + ".figure." + id }

// figure shows a figure as Section 33.2 of MCF 1.2-rc.1 orders it. An author's
// image comes first; without one the figure is drawn.
func (r *richer) figure(b *Block, lesson string) template.HTML {
	n, err := blockNode(b.Figure)
	if err != nil {
		r.e.err = err
		return ""
	}
	id, fallback := n.get("id").text(), n.get("fallback")
	view := figureView{Anchor: figureAnchor(lesson, id), ID: id, Description: n.get("description").text(), Data: string(b.Figure)}
	text := func(n *node) template.HTML {
		if n == nil || n.text() == "" {
			return ""
		}
		return r.rich(n.text())
	}
	view.Title, view.Text, view.Caption = text(n.get("title")), text(fallback.get("text")), text(n.get("caption"))
	cell := func(n *node) template.HTML {
		if n.kind == kindNumber {
			return template.HTML(scriptNumber(n.num))
		}
		return r.rich(n.text())
	}
	for _, column := range fallback.get("table").get("columns").list() {
		view.Columns = append(view.Columns, cell(column))
	}
	for _, row := range fallback.get("table").get("rows").list() {
		var cells []template.HTML
		for _, entry := range row.list() {
			cells = append(cells, cell(entry))
		}
		view.Rows = append(view.Rows, cells)
	}
	packaged := func(source string) string {
		if asset := r.e.assets[strings.TrimPrefix(source, "asset:")]; strings.HasPrefix(source, "asset:") && asset != nil {
			source = asset.Source
		}
		return r.e.address(path.Clean(source), "image")
	}
	if image := fallback.get("image").text(); image != "" {
		view.Image = template.URL(packaged(image))
	}
	if view.Image == "" {
		view.Image = template.URL(r.e.drawing(b, view.Anchor))
	}
	if figureScript() != "" {
		r.e.mounts = true
		context := struct {
			Rich     map[string]template.HTML `json:"rich"`
			Assets   map[string]string        `json:"assets"`
			Datasets map[string][][]*float64  `json:"datasets,omitempty"`
		}{map[string]template.HTML{}, map[string]string{}, b.Datasets}
		for _, source := range figureRichText(n) {
			if source.text() != "" {
				context.Rich[source.text()] = r.rich(source.text())
			}
		}
		for _, v := range n.get("views").list() {
			for _, m := range v.get("marks").list() {
				if source := m.get("source").text(); m.get("type").text() == "image" {
					context.Assets[source] = packaged(source)
				}
			}
		}
		data, err := json.Marshal(context)
		if err != nil {
			r.e.err = err
		}
		view.Context = string(data)
	}
	return r.execute("figure", view)
}

// drawing returns the address of a static drawing of a figure, or "" when it
// cannot be drawn within bounds.
func (e *exporter) drawing(b *Block, name string) string {
	f, err := NewFigure(b)
	if err != nil {
		e.err = fmt.Errorf("mcf: %s: %w", name, err)
		return ""
	}
	svg := f.draw(func(source string) string {
		if asset := e.assets[strings.TrimPrefix(source, "asset:")]; strings.HasPrefix(source, "asset:") && asset != nil {
			source = asset.Source
		}
		mediaType := mediaTypes[strings.ToLower(path.Ext(source))]
		data, err := e.files.read(path.Clean(source), DefaultLimits().EntryBytes)
		if err != nil || !strings.HasPrefix(mediaType, "image/") {
			return ""
		}
		return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data)
	})
	switch {
	case svg == nil:
		return ""
	case e.single:
		return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(svg)
	}
	address := "figures/" + name + ".svg"
	if err := e.write(address, svg); err != nil {
		e.err = err
	}
	return address
}

func (r *richer) workedExample(b *Block, lesson string, question func(*Question, bool) template.HTML) template.HTML {
	example, err := b.WorkedExample()
	if err != nil {
		r.e.err = err
		return ""
	}
	view := stepsView{Anchor: lesson + ".steps." + example.ID, Example: example}
	for i := range example.Steps {
		step := &example.Steps[i]
		item := stepView{Step: step, Number: i + 1}
		if step.Check != nil {
			item.Check = question(step.Check, false)
		}
		if step.Figure != nil {
			values, _ := json.Marshal(step.Figure.Set)
			item.FigureHref, item.FigureSet = "#"+figureAnchor(lesson, step.Figure.ID), string(values)
		}
		view.Steps = append(view.Steps, item)
	}
	return r.execute("steps", view)
}

// needsFigure reports whether q cannot be answered without its figure (section
// 33.2, rule 5).
func (q *Question) needsFigure() bool {
	return q.Type == "manipulative" || slices.ContainsFunc(q.Columns, func(c ObservationColumn) bool { return c.Expression != nil })
}

// answer describes the authored answer for the solution box.
func (r *richer) answer(q *Question) template.HTML {
	text := func(s string) template.HTML { return template.HTML("<p>" + template.HTMLEscapeString(s) + "</p>") }
	itemText := func(items []Item, id string) template.HTML {
		for _, item := range items {
			if item.ID == id {
				return r.rich(item.Text)
			}
		}
		return ""
	}
	var out template.HTML
	switch q.Type {
	case "multiple_choice", "multiple_select":
		answer := stringList(q.Answer)
		if id, ok := q.Answer.(string); ok {
			answer = []string{id}
		}
		for _, option := range q.Options {
			for _, id := range answer {
				if id == option.ID {
					out += r.rich(option.Text)
				}
			}
		}
	case "true_false":
		if q.Answer == true {
			return text("True")
		}
		return text("False")
	case "numeric":
		value, _ := q.Answer.(float64)
		return text(strings.TrimSpace(strconv.FormatFloat(value, 'g', -1, 64) + " " + q.Unit))
	case "short_answer":
		if answer, ok := q.Answer.(string); ok {
			return text(answer)
		}
		return text(strings.Join(q.Answers, ", or "))
	case "matching":
		answer := stringMap(q.Answer)
		for _, premise := range q.Premises {
			out += `<div class="pair"><div>` + r.rich(premise.Text) + "</div><div>" + itemText(q.Responses, answer[premise.ID]) + "</div></div>"
		}
	case "ordering":
		out = "<ol>"
		for _, id := range stringList(q.Answer) {
			out += "<li>" + itemText(q.Items, id) + "</li>"
		}
		out += "</ol>"
	case "expression", "matrix", "manipulative":
		n, err := fieldsOf(q)
		if err != nil {
			r.e.err = err
			return ""
		}
		return r.rich(answerText(n, q.figure))
	case "code":
		if q.Solution != "" {
			return template.HTML("<pre><code>" + template.HTMLEscapeString(q.Solution) + "</code></pre>")
		}
	}
	return out
}

// definition is the part of a question that evaluate.js needs.
type definition struct {
	Type             string         `json:"type"`
	Options          []Option       `json:"options,omitempty"`
	Answer           any            `json:"answer,omitempty"`
	Answers          []string       `json:"answers,omitempty"`
	Tolerance        any            `json:"tolerance,omitempty"`
	Unit             string         `json:"unit,omitempty"`
	Normalization    *Normalization `json:"normalization,omitempty"`
	Scoring          string         `json:"scoring,omitempty"`
	ReuseResponses   *bool          `json:"reuse_responses,omitempty"`
	MinimumWords     int            `json:"minimum_words,omitempty"`
	MinimumSentences int            `json:"minimum_sentences,omitempty"`
	Keywords         []string       `json:"keywords,omitempty"`
	MinimumKeywords  int            `json:"minimum_keywords,omitempty"`
	Points           float64        `json:"points"`
	Evaluation       string         `json:"evaluation"`

	// MCF 1.2-rc.1. The answers of expression and matrix questions are computed
	// here, so that the page only has to compute what the learner types: Answer
	// holds the values at the points PointsAt, or the entries of the matrix.
	Equivalence string              `json:"equivalence,omitempty"`
	Variables   []Variable          `json:"variables,omitempty"`
	PointsAt    [][]float64         `json:"points_at,omitempty"`
	Cases       []definitionCase    `json:"cases,omitempty"`
	Figure      string              `json:"figure,omitempty"`
	Checks      []Check             `json:"checks,omitempty"`
	Columns     []ObservationColumn `json:"columns,omitempty"`
	MinimumRows int                 `json:"minimum_rows,omitempty"`
	Starter     string              `json:"starter,omitempty"`
}

type definitionCase struct {
	Answer    any `json:"answer"`
	Tolerance any `json:"tolerance,omitempty"`
}

// defined turns values into JSON, with null for one that is undefined.
func defined(values []float64) []*float64 {
	list := make([]*float64, len(values))
	for i, v := range values {
		if v == v {
			list[i] = &v
		}
	}
	return list
}

func define(q *Question) definition {
	d := definition{
		Type: q.Type, Answer: q.Answer, Answers: q.Answers, Tolerance: q.Tolerance, Unit: q.Unit, Normalization: q.Normalization,
		Scoring: q.Scoring, ReuseResponses: q.ReuseResponses, MinimumWords: q.MinimumWords, MinimumSentences: q.MinimumSentences,
		Keywords: q.Keywords, MinimumKeywords: q.MinimumKeywords, Points: q.Points, Evaluation: q.mode(),
	}
	for _, option := range q.Options {
		d.Options = append(d.Options, Option{ID: option.ID, Weight: option.Weight})
	}
	for _, item := range q.FeedbackCases {
		d.Cases = append(d.Cases, definitionCase{item.Answer, item.Tolerance})
	}
	switch q.Type {
	case "expression", "matrix":
		source, err := fieldsOf(q)
		if err != nil {
			break
		}
		c, faults := compileQuestion(source, q, nil)
		if len(faults) > 0 {
			break
		}
		values := func(grid [][]*expr.Expression) any {
			if q.Type == "expression" {
				return defined(c.authored(grid[0][0]))
			}
			var rows [][]*float64
			for _, row := range c.evaluateGrid(grid) {
				rows = append(rows, defined(row))
			}
			return rows
		}
		d.Answer = values(c.answer)
		for i := range d.Cases {
			d.Cases[i].Answer = values(c.cases[i])
		}
		if q.Type == "expression" {
			d.Equivalence, d.Variables, d.PointsAt = q.Equivalence, q.Variables, samplePoints(q.Variables)
		}
	case "manipulative":
		d.Figure, d.Answer = q.Figure, nil // the page shows the answer in words
		for _, check := range q.Checks {
			d.Checks = append(d.Checks, Check{Expression: check.Expression, Weight: check.Weight})
		}
	case "observation":
		d.Figure, d.MinimumRows = q.Figure, q.MinimumRows
		for _, column := range q.Columns {
			d.Columns = append(d.Columns, ObservationColumn{ID: column.ID, Type: column.Type, Expression: column.Expression})
		}
	case "code":
		d.Starter = q.Starter
	}
	return d
}
