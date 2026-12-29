package mcf

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

// checkExport writes both forms and looks for what must never be there.
func checkExport(t testing.TB, p *Package, src Source) string {
	t.Helper()
	ctx := context.Background()
	files, err := src.FS(ctx, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	var page, again bytes.Buffer
	if _, err := Export(ctx, p, files, &page); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(ctx, p, files, &again); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(page.Bytes(), again.Bytes()) {
		t.Error("two exports differ")
	}
	dir := filepath.Join(t.TempDir(), "site")
	if _, err := ExportSite(ctx, p, files, dir); err != nil {
		t.Fatal(err)
	}
	pages, _ := filepath.Glob(filepath.Join(dir, "*.html"))
	html := []string{page.String()}
	for _, name := range pages {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		html = append(html, string(data))
		for _, match := range localAddress.FindAllStringSubmatch(string(data), -1) {
			if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(match[1]))); err != nil {
				t.Errorf("%s refers to %s, which is not in the export", filepath.Base(name), match[1])
			}
		}
	}
	for _, text := range html {
		for _, bad := range []string{"ZgotmplZ", "mcf-target:", "javascript:", " onerror", " onclick", "<no value>", "{{"} {
			if at := strings.Index(withoutScripts(text), bad); at >= 0 {
				t.Errorf("the page contains %q", bad)
			}
		}
		if fetched := remoteLoad.FindString(withoutScripts(text)); fetched != "" {
			t.Errorf("the page loads %s", fetched)
		}
	}
	return page.String()
}

var (
	localAddress = regexp.MustCompile(`(?:src|href)="((?:files|reader|lesson-|index)[^"#%]*)`)
	remoteLoad   = regexp.MustCompile(`<(?:img|video|audio|source|script|link|iframe)[^>]*(?:src|href)="(?:https?:)?//[^>]*>`)
	scriptBlock  = regexp.MustCompile(`(?s)<script.*?</script>|<style.*?</style>`)
)

func withoutScripts(html string) string { return scriptBlock.ReplaceAllString(html, "") }

func TestRender(t *testing.T) {
	for name, test := range map[string]struct{ in, want string }{
		"emphasis":          {"*a* **b** ~~c~~", "<p><em>a</em> <strong>b</strong> <del>c</del></p>\n"},
		"math":              {`$a_1*b*c < d$`, `<p><span class="math">a_1*b*c &lt; d</span></p>` + "\n"},
		"math backslash":    {`$37\%=0.37$ and $\{x\}$`, `<p><span class="math">37\%=0.37</span> and <span class="math">\{x\}</span></p>` + "\n"},
		"display math":      {"$$\n- a\n\n# b\n$$", `<p><span class="math display">` + "\n- a\n\n# b\n" + `</span></p>` + "\n"},
		"math in table":     {"|a|\n|-|\n|$|x|$|", `<div class="scroll"><table>` + "\n<thead>\n<tr>\n<th>a</th>\n</tr>\n</thead>\n<tbody>\n<tr>\n<td><span class=\"math\">|x|</span></td>\n</tr>\n</tbody>\n</table></div>\n"},
		"escaped dollar":    {`\$5 and \$6`, "<p>$5 and $6</p>\n"},
		"one dollar":        {"costs $5", "<p>costs $5</p>\n"},
		"dollar in code":    {"`$x$` $y$", `<p><code>$x$</code> <span class="math">y</span></p>` + "\n"},
		"dollar in block":   {"    $x$", "<pre><code>$x$\n</code></pre>\n"},
		"token lookalike":   {"\ue0000\ue001 $x$", "<p>\ue0000\ue001 <span class=\"math\">x</span></p>\n"},
		"remote link":       {"[a](https://example.org/?a=1&b=2)", `<p><a href="https://example.org/?a=1&amp;b=2" rel="noopener noreferrer">a</a></p>` + "\n"},
		"script link":       {"[a](javascript:alert(1))", "<p>a</p>\n"},
		"spaced script":     {"[a](<\tjavascript:alert(1)>)", "<p>a</p>\n"},
		"encoded script":    {"[a](java&#x73;cript&colon;alert(1))", "<p>a</p>\n"},
		"data link":         {"[a](data:text/html,<script>alert(1)</script>)", "<p>a</p>\n"},
		"remote image":      {"![alt](https://example.org/x.png)", `<p><span class="unavailable">alt</span></p>` + "\n"},
		"script":            {"a<script>alert(1)</script>b", "<p>ab</p>\n"},
		"script block":      {"<script>\nalert(1)\n</script>", ""},
		"handler":           {`<b onclick="x()">b</b>`, "<p><b>b</b></p>\n"},
		"raw image":         {`<img src=x onerror=alert(1) alt=pic>`, "pic"},
		"style":             {`<p style="position:fixed">x</p>`, "<p>x</p>"},
		"svg":               {`<svg><script>alert(1)</script></svg>x`, "<p>x</p>\n"},
		"iframe":            {`<iframe src="https://example.org"></iframe>`, ""},
		"unclosed":          {"<details><summary>s", "<details><summary>s</summary></details>"},
		"stray close":       {"a</div></section></main>b", "<p>ab</p>\n"},
		"comment":           {"a<!-- x -->b", "<p>ab</p>\n"},
		"unknown element":   {"<blink>x</blink>", "<p>x</p>\n"},
		"sub":               {"H<sub>2</sub>O", "<p>H<sub>2</sub>O</p>\n"},
		"forged target":     {`<a href="mcf-target:0">x</a> [y](https://example.org)`, `<p><a href="https://example.org" rel="noopener noreferrer">x</a> <a href="https://example.org" rel="noopener noreferrer">y</a></p>` + "\n"},
		"alt with math":     {`![$x_1$ "q"](https://example.org/x.png)`, `<p><span class="unavailable">$x_1$ &#34;q&#34;</span></p>` + "\n"},
		"nested too deeply": {strings.Repeat(">", 2000) + "a", "<pre>" + strings.Repeat("&gt;", 2000) + "a</pre>"},
	} {
		if got := Render(test.in, RenderOptions{}); got != test.want {
			t.Errorf("%s:\n got %q\nwant %q", name, got, test.want)
		}
	}
	resolve := func(target, media string) string {
		return map[string]string{"asset:v": "files/v.mp4", "x.png": "files/x.png", "bad": "javascript:x", "slashes": "//example.org/x"}[target]
	}
	for in, want := range map[string]string{
		`@[video](asset:v "A title")`: `<p><video controls preload="metadata" src="files/v.mp4" aria-label="A title"></video><span class="caption">A title</span></p>` + "\n",
		`![a](x.png "t")`:             `<p><img src="files/x.png" alt="a" title="t"></p>` + "\n",
		`![a](bad)`:                   `<p><span class="unavailable">a</span></p>` + "\n",
		`[a](slashes)`:                "<p>a</p>\n",
		`mail@[video](none)`:          `<p>mail<span class="unavailable">Video</span></p>` + "\n",
	} {
		if got := Render(in, RenderOptions{Resolve: resolve}); got != want {
			t.Errorf("%s:\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestExportEverything(t *testing.T) {
	files, _ := loadCase(t, "testdata/export.txt")
	src := OpenFS(files, "x")
	result := mustParse(t, src, Options{})
	if !result.Valid {
		t.Fatal(result.Diagnostics)
	}
	page := withoutScripts(checkExport(t, result.Package, src))
	for _, want := range []string{
		// Every authored field has to reach the reader.
		"Package description", "Author One", "CC-BY-4.0", "undergraduate", "2 hours 30 minutes", "Subject one", "Keyword one",
		"Know algebra", "Outcome one", "Framework one", "Translation of", "Chapter description", "Lesson description", "Activity description",
		"To complete this lesson", "with at least 70%", "Passing score: 70%", "Asset description", "Creator one", "Transcript text", "Low bandwidth version",
		"Prompt choice", "Feedback <em>a</em>", "Hint one", "Explanation one", "kg", "Premise one", "Response one", "Item one",
		"at least 5 words", "Rubric one", "Level one", "2 points", "accepted/type", "up to 1000 bytes", `kind="captions"`, `data-pool="2"`, `data-randomize="true"`,
		`href="#lesson-two"`, `src="data:image/svg+xml;base64,`, `lang="fr-CA"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

func TestExportRefusesOverwrite(t *testing.T) {
	src := OpenFS(fstest.MapFS{"manifest.yaml": {Data: []byte(caseManifest)}, "lesson.mcf": {Data: []byte(lessonEntries[1].data)}}, "x")
	result := mustParse(t, src, Options{})
	dir := t.TempDir()
	if _, err := ExportSite(context.Background(), result.Package, src.fsys, dir); err == nil {
		t.Error("an existing directory was replaced")
	}
}

// TestExportNewBlocks exports figures, worked examples and the question types of
// MCF 1.2 without looking at the runtime, which a build may lack.
func TestExportNewBlocks(t *testing.T) {
	files, _ := loadCase(t, "testdata/export-1.2.txt")
	src := OpenFS(files, "test")
	defer src.Close()
	page := checkExport(t, mustParse(t, src, Options{}).Package, src)
	for _, want := range []string{
		`<div class="mcf-figure" id="lesson-new.figure.line"`, `data-figure="{&#34;id&#34;:&#34;line&#34;`,
		`<img src="data:image/svg&#43;xml;base64,`, `alt="A straight line through the origin with slope a."`,
		`id="lesson-new.steps.solve.divide"`, `data-set="{&#34;a&#34;:2}"`, `id="lesson-new.double"`,
		`data-feedback="case/0"`, `data-feedback="check/0"`, `class="matrix"`, `<p>a = 2</p>`, `return a + b`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page has no %s", want)
		}
	}
	showcase, err := OpenDir(candidateCorpus + "/courses/interactive-showcase")
	if err != nil {
		t.Fatal(err)
	}
	defer showcase.Close()
	page = checkExport(t, mustParse(t, showcase, Options{}).Package, showcase)
	if strings.Contains(page, "data-mcf-") {
		t.Error("a block of the showcase is not shown")
	}
}
