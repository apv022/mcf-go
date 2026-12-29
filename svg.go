package mcf

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/apv022/mcf-go/expr"
)

// This file draws figures as static SVG, for readers without scripting, for
// print and for MCF 1.1. A drawing is 360 units wide, so its text is readable on
// a phone. Series differ in colour and in the shape of their markers, and every
// label is text. graph.go draws the views that have no coordinates.

const (
	drawingWidth = 360.0
	textSize     = 12.0
	ink          = "#1d1f22"
	quietInk     = "#555b64"
	gridInk      = "#dfe2e6"
	mutedInk     = "#80868f"
	paper        = "#ffffff"

	// Bounds of one drawing.
	maxDrawingOperations = 50_000_000
	maxDrawingPoints     = 150_000
)

// seriesInk was checked for all kinds of colour vision and has a contrast of at
// least 3:1 on white.
var seriesInk = [...]string{"#1f6fd0", "#d4500a", "#008a6e", "#8f2d8c", "#a07800", "#6a4ce2"}

// SVG draws all views of the figure one below the other, on a light background,
// with the authored parameter values. A run whose cursor stands at the start
// shows its whole path, because the initial state would be an empty graph. It
// returns nil when the drawing would need too much work. An image mark is drawn
// as an empty frame, because the figure does not hold the files.
func (f *Figure) SVG() []byte { return f.draw(nil) }

// draw is SVG with a function that returns the data URL of an image, or "".
func (f *Figure) draw(image func(source string) string) []byte {
	d := &drawing{s: f.newScene(maxDrawingOperations), image: image, prefix: f.id}
	d.s.reset(nil)
	if d.s.run != nil && (d.s.run.Status == RunLimit || d.s.run.limited) {
		return nil
	}
	for i, v := range f.views {
		if i > 0 {
			d.height += 14
		}
		if title := v.source.get("title").text(); title != "" {
			d.paragraph(0, 0, drawingWidth, richRuns(title), "font-weight=\"600\"", ink)
		}
		switch v.kind {
		case "plot", "diagram":
			d.plane(v)
		case "space":
			d.space(v)
		case "flow":
			d.flow(v)
		case "timeline":
			d.timeline(v)
		case "circuit":
			d.circuit(v)
		case "table":
			d.table(v)
		}
	}
	d.readouts(f)
	if d.s.e.Operations > maxDrawingOperations || d.points > maxDrawingPoints {
		return nil
	}
	height := math.Ceil(d.height + 6)
	return fmt.Appendf(nil, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%s" viewBox="0 0 %d %s" font-family="system-ui, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif" font-size="%s"><rect width="100%%" height="100%%" fill="%s"/>%s</svg>`+"\n",
		int(2*drawingWidth), short(2*height), int(drawingWidth), short(height), short(textSize), paper, d.out.String())
}

type drawing struct {
	out    strings.Builder
	s      *scene
	image  func(source string) string
	prefix string
	height float64 // used so far
	points int
	clips  int
	taken  []box // text inside the current plane
}

type box struct{ left, top, right, bottom float64 }

// textBox is the space of a line of text as d.text writes it.
func textBox(x, y float64, anchor string, runs []LabelRun) box {
	width := runsWidth(runs, textSize)
	switch anchor {
	case "middle":
		x -= width / 2
	case "end":
		x -= width
	}
	return box{x, y - 0.8*textSize, x + width, y + 0.2*textSize}
}

func (d *drawing) free(b box) bool {
	return !slices.ContainsFunc(d.taken, func(o box) bool {
		return b.left < o.right && o.left < b.right && b.top < o.bottom && o.top < b.bottom
	})
}

func (d *drawing) print(format string, args ...any) { fmt.Fprintf(&d.out, format, args...) }

// short writes a coordinate with at most one decimal.
func short(v float64) string {
	if v != v || math.Abs(v) > 1e7 {
		v = 0
	}
	text := strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64)
	if text == "-0" {
		return "0"
	}
	return text
}

var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

// xmlText escapes text and leaves out characters that XML forbids.
func xmlText(s string) string {
	return xmlEscaper.Replace(strings.Map(func(r rune) rune {
		if r < ' ' && r != '\t' && r != '\n' || r == 0xfffe || r == 0xffff || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, s))
}

// runeWidth estimates the width of a character relative to the text size.
func runeWidth(r rune) float64 {
	switch {
	case strings.ContainsRune("iljI.,:;'|!()[] ft", r):
		return 0.33
	case strings.ContainsRune("mwMW@%", r):
		return 0.9
	case unicode.IsUpper(r):
		return 0.68
	case r >= 0x1100 && r < 0xfb00:
		return 1
	}
	return 0.56
}

func runsWidth(runs []LabelRun, size float64) float64 {
	width := 0.0
	for _, run := range runs {
		scale := size
		if run.Script != "base" {
			scale *= 0.72
		}
		for _, r := range run.Text {
			width += runeWidth(r) * scale
		}
	}
	return width
}

func plainRuns(s string) []LabelRun { return []LabelRun{{s, "base"}} }

// text writes one line of runs. Anchor is start, middle or end. With halo the
// text stays readable on top of marks.
func (d *drawing) text(x, y, size float64, anchor string, runs []LabelRun, color, attributes string, halo bool) {
	width := runsWidth(runs, size)
	low, high := 2.0, drawingWidth-2
	switch anchor {
	case "middle":
		low, high = low+width/2, high-width/2
	case "end":
		low += width
	default:
		high -= width
	}
	if low < high { // keep it inside the drawing
		x = min(max(x, low), high)
	}
	if halo {
		attributes += ` paint-order="stroke" stroke="` + paper + `" stroke-width="3" stroke-linejoin="round"`
	}
	if attributes != "" {
		attributes = " " + strings.TrimSpace(attributes)
	}
	d.print(`<text x="%s" y="%s" text-anchor="%s" fill="%s" font-size="%s"%s>`, short(x), short(y), anchor, color, short(size), attributes)
	shift := 0.0
	for _, run := range runs {
		want, scale := 0.0, size
		switch run.Script {
		case "sub":
			want, scale = size*0.22, size*0.72
		case "sup":
			want, scale = -size*0.38, size*0.72
		}
		if want == shift && run.Script == "base" {
			d.out.WriteString(xmlText(run.Text))
			continue
		}
		d.print(`<tspan dy="%s" font-size="%s">%s</tspan>`, short(want-shift), short(scale), xmlText(run.Text))
		shift = want
	}
	d.out.WriteString("</text>")
}

// wrap breaks runs into lines at spaces.
func wrap(runs []LabelRun, size, width float64) [][]LabelRun {
	var lines [][]LabelRun
	var line []LabelRun
	used := 0.0
	add := func(piece LabelRun) {
		if last := len(line) - 1; last >= 0 && line[last].Script == piece.Script && piece.Script == "base" {
			line[last].Text += piece.Text
		} else {
			line = append(line, piece)
		}
	}
	for _, run := range runs {
		pieces := []string{run.Text}
		if run.Script == "base" {
			pieces = strings.SplitAfter(run.Text, " ")
		}
		for _, piece := range pieces {
			w := runsWidth([]LabelRun{{strings.TrimRight(piece, " "), run.Script}}, size)
			if used > 0 && used+w > width && run.Script == "base" {
				lines, line, used = append(lines, line), nil, 0
			}
			for w > width && run.Script == "base" { // a very long word
				cut, taken := 0, 0.0
				for i, r := range piece {
					if taken += runeWidth(r) * size; taken > width && i > 0 {
						cut = i
						break
					}
				}
				if cut == 0 {
					break
				}
				lines, piece = append(lines, []LabelRun{{piece[:cut], "base"}}), piece[cut:]
				w = runsWidth(plainRuns(strings.TrimRight(piece, " ")), size)
			}
			add(LabelRun{piece, run.Script})
			used += runsWidth([]LabelRun{{piece, run.Script}}, size)
		}
	}
	if len(line) > 0 {
		lines = append(lines, line)
	}
	return lines
}

// paragraph writes wrapped text below what is there.
func (d *drawing) paragraph(x, indent, width float64, runs []LabelRun, attributes, color string) {
	for i, line := range wrap(runs, textSize, width-indent) {
		d.height += 16
		at := x + 2
		if i > 0 {
			at += indent
		}
		d.text(at, d.height-4, textSize, "start", line, color, attributes, false)
	}
}

// formatValue writes a computed number for people, as label runs.
func formatValue(v float64) []LabelRun {
	if v != v {
		return plainRuns("undefined")
	}
	if size := math.Abs(v); size != 0 && (size < 1e-3 || size >= 1e6) {
		mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(v, 'e', 2, 64), "e")
		n, _ := strconv.Atoi(exponent)
		return []LabelRun{{minus(trimZeros(mantissa)) + " · 10", "base"}, {minus(strconv.Itoa(n)), "sup"}}
	}
	digits := 3
	if v != 0 {
		digits = max(0, 3-int(math.Floor(math.Log10(math.Abs(v)))))
	}
	return plainRuns(minus(trimZeros(strconv.FormatFloat(v, 'f', digits, 64))))
}

func trimZeros(s string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}

func minus(s string) string { return strings.Replace(s, "-", "−", 1) }

// valueRuns is "label = value unit".
func valueRuns(label []LabelRun, value []LabelRun, unit string) []LabelRun {
	runs := slices.Clone(label)
	if value != nil {
		if last := len(runs) - 1; last >= 0 {
			sign := " = "
			if text := strings.TrimRight(runs[last].Text, " "); strings.HasSuffix(text, "=") || strings.HasSuffix(text, ":") {
				sign = " "
			}
			runs = append(runs, LabelRun{sign, "base"})
		}
		runs = append(runs, value...)
		if unit != "" {
			runs = append(runs, LabelRun{" " + unit, "base"})
		}
	}
	merged := runs[:0]
	for _, run := range runs {
		if last := len(merged) - 1; last >= 0 && run.Script == "base" && merged[last].Script == "base" {
			merged[last].Text += run.Text
		} else {
			merged = append(merged, run)
		}
	}
	return merged
}

// readouts lists the values that the drawing shows: the parameters, the time
// and the observations.
func (d *drawing) readouts(f *Figure) {
	line := func(label string, value []LabelRun, unit string) {
		d.paragraph(0, 12, drawingWidth, valueRuns(richRuns(label), value, unit), "", quietInk)
	}
	if len(f.parameters)+len(f.observations) > 0 {
		d.height += 6
	}
	for _, p := range f.parameters {
		value := formatValue(p.value)
		switch p.kind {
		case "boolean":
			value = plainRuns(map[bool]string{true: "✓", false: "✗"}[p.value == 1])
		case "choice":
			for _, choice := range f.source.get("parameters").list() {
				if choice.get("id").text() != p.name {
					continue
				}
				for _, c := range choice.get("choices").list() {
					if c.get("value").num == p.value {
						value = richRuns(c.get("label").text())
					}
				}
			}
		}
		line(p.label, value, p.unit)
	}
	for _, o := range f.observations {
		if o.source.kind == kindString && f.parameter(o.source.str) != nil {
			continue // shown as a parameter
		}
		line(o.label, formatValue(d.number(o.expression)), o.unit)
	}
}

var (
	markdownMarks = regexp.MustCompile("[*`]+|!?\\[([^\\]]*)\\]\\([^)]*\\)|<[^>]*>")
	texFraction   = regexp.MustCompile(`\\[dt]?frac\s*\{([^{}]*)\}\s*\{([^{}]*)\}`)
	texRoot       = regexp.MustCompile(`\\sqrt\s*\{([^{}]*)\}`)
	texWrapper    = regexp.MustCompile(`\\(?:mathrm|mathbf|mathit|mathsf|text|textbf|textit|operatorname|vec|hat|bar|boldsymbol)\s*\{([^{}]*)\}`)
	texCommand    = regexp.MustCompile(`\\([A-Za-z]+|.)\s*`)
	plainScript   = regexp.MustCompile(`[_^]\{([^{}]*)\}`)
)

var texSymbols = map[string]string{
	"alpha": "α", "beta": "β", "gamma": "γ", "delta": "δ", "epsilon": "ε", "varepsilon": "ε", "zeta": "ζ", "eta": "η", "theta": "θ",
	"iota": "ι", "kappa": "κ", "lambda": "λ", "mu": "μ", "nu": "ν", "xi": "ξ", "pi": "π", "rho": "ρ", "sigma": "σ", "tau": "τ",
	"phi": "φ", "varphi": "φ", "chi": "χ", "psi": "ψ", "omega": "ω", "Gamma": "Γ", "Delta": "Δ", "Theta": "Θ", "Lambda": "Λ",
	"Pi": "Π", "Sigma": "Σ", "Phi": "Φ", "Psi": "Ψ", "Omega": "Ω", "cdot": "·", "times": "×", "div": "÷", "pm": "±", "le": "≤",
	"leq": "≤", "ge": "≥", "geq": "≥", "ne": "≠", "neq": "≠", "approx": "≈", "infty": "∞", "to": "→", "rightarrow": "→", "int": "∫",
	"sum": "∑", "partial": "∂", "nabla": "∇", "circ": "°", "degree": "°", "ell": "ℓ", "hbar": "ℏ", "prime": "′", "ldots": "…", "dots": "…",
	",": " ", ";": " ", ":": " ", "!": "", " ": " ", "quad": " ", "qquad": " ", "left": "", "right": "", "%": "%", "$": "$", "#": "#", "&": "&", "|": "‖", "in": "∈",
}

// richRuns approximates rich content in one line of text: Markdown marks are
// removed, and simple TeX becomes text with subscripts and superscripts.
func richRuns(source string) []LabelRun {
	protected := protectMath(source)
	var runs []LabelRun
	add := func(more []LabelRun) { runs = valueRuns(append(runs, more...), nil, "") }
	plain := func(s string) {
		s = strings.ReplaceAll(markdownMarks.ReplaceAllString(s, "$1"), `\`, "")
		if s = whitespaceRun.ReplaceAllString(s, " "); s != "" {
			add(plainRuns(s))
		}
	}
	rest := protected.text
	for protected.token != nil {
		at := protected.token.FindStringSubmatchIndex(rest)
		if at == nil {
			break
		}
		plain(rest[:at[0]])
		add(ParseLabel(texLabel(protected.span(rest[at[2]:at[3]]).tex)))
		rest = rest[at[1]:]
	}
	plain(rest)
	return runs
}

// texLabel turns simple TeX into label text.
func texLabel(tex string) string {
	for range 4 { // from the inside out
		tex = texWrapper.ReplaceAllString(tex, "$1")
		tex = texRoot.ReplaceAllString(tex, "√($1)")
		tex = texFraction.ReplaceAllStringFunc(tex, func(s string) string {
			part := texFraction.FindStringSubmatch(s)
			for i := 1; i < 3; i++ {
				if len([]rune(part[i])) > 1 && strings.ContainsAny(part[i], "+-*/ ") {
					part[i] = "(" + part[i] + ")"
				}
			}
			return part[1] + "/" + part[2]
		})
	}
	tex = texCommand.ReplaceAllStringFunc(tex, func(s string) string {
		name := texCommand.FindStringSubmatch(s)[1]
		if symbol, ok := texSymbols[name]; ok {
			return symbol
		}
		return name
	})
	tex = strings.ReplaceAll(tex, "'", "′")
	// Scripts keep their braces; other braces only group.
	kept := plainScript.ReplaceAllStringFunc(tex, func(s string) string { return s[:1] + "\uE000" + s[2:len(s)-1] + "\uE001" })
	return strings.NewReplacer("\uE000", "{", "\uE001", "}").Replace(strings.NewReplacer("{", "", "}", "").Replace(kept))
}

type style struct {
	color string
	width float64
	dash  string
	shape int // marker shape, by series
}

func markStyle(n *node) style {
	series := 1
	if v, ok := n.get("series").number(); ok {
		series = int(v)
	}
	s := style{color: seriesInk[series-1], width: 2, shape: series}
	switch n.get("emphasis").text() {
	case "strong":
		s.width = 3.2
	case "muted":
		s.color, s.width = mutedInk, 1.4
	}
	switch n.get("line").text() {
	case "dashed":
		s.dash = ` stroke-dasharray="7 4"`
	case "dotted":
		s.dash = ` stroke-dasharray="1.5 4" stroke-linecap="round"`
	}
	return s
}

func (s style) stroke() string {
	return fmt.Sprintf(`fill="none" stroke="%s" stroke-width="%s" stroke-linejoin="round"%s`, s.color, short(s.width), s.dash)
}

func (s style) area(filled bool) string {
	if !filled {
		return s.stroke()
	}
	return fmt.Sprintf(`fill="%s" fill-opacity="0.18" stroke="%s" stroke-width="%s" stroke-linejoin="round"%s`, s.color, s.color, short(s.width*0.75), s.dash)
}

// marker draws a point. The shape depends on the series.
func (d *drawing) marker(x, y, r float64, s style) {
	d.points++
	var path string
	switch s.shape {
	case 2:
		path = fmt.Sprintf(`<rect x="%s" y="%s" width="%s" height="%s"`, short(x-r*0.9), short(y-r*0.9), short(r*1.8), short(r*1.8))
	case 3:
		path = fmt.Sprintf(`<path d="M%s %sL%s %sL%s %sZ"`, short(x), short(y-r*1.2), short(x+r*1.1), short(y+r*0.8), short(x-r*1.1), short(y+r*0.8))
	case 4:
		path = fmt.Sprintf(`<path d="M%s %sL%s %sL%s %sL%s %sZ"`, short(x), short(y-r*1.3), short(x+r*1.3), short(y), short(x), short(y+r*1.3), short(x-r*1.3), short(y))
	case 5:
		path = fmt.Sprintf(`<path d="M%s %sL%s %sL%s %sZ"`, short(x), short(y+r*1.2), short(x+r*1.1), short(y-r*0.8), short(x-r*1.1), short(y-r*0.8))
	default:
		path = fmt.Sprintf(`<circle cx="%s" cy="%s" r="%s"`, short(x), short(y), short(r))
	}
	fill := s.color
	if s.shape == 6 {
		fill = paper
		d.print(`%s fill="%s" stroke="%s" stroke-width="2"/>`, path, fill, s.color)
		return
	}
	d.print(`%s fill="%s" stroke="%s"/>`, path, fill, paper)
}

type point struct{ x, y float64 }

func (p point) defined() bool { return p.x-p.x == 0 && p.y-p.y == 0 }

// line writes a polyline or polygon. It returns false when a point is missing.
func (d *drawing) line(points []point, closed bool, attributes string) bool {
	if len(points) == 0 {
		return false
	}
	for _, p := range points {
		if !p.defined() {
			return false
		}
	}
	if d.points += len(points); d.points > maxDrawingPoints {
		return true
	}
	var path strings.Builder
	last := point{math.Inf(1), 0}
	for i, p := range points {
		// Far outside the picture the exact place does not matter.
		p.x, p.y = min(max(p.x, -9999), 9999), min(max(p.y, -9999), 9999)
		if i > 0 && i < len(points)-1 && math.Hypot(p.x-last.x, p.y-last.y) < 0.4 {
			continue
		}
		path.WriteString(map[bool]string{true: "M", false: "L"}[i == 0] + short(p.x) + " " + short(p.y))
		last = p
	}
	if closed {
		path.WriteString("Z")
	}
	d.print(`<path d="%s" %s/>`, path.String(), attributes)
	return true
}

// arrow draws a shaft with a filled head at its end.
func (d *drawing) arrow(from, to point, s style) bool {
	if !from.defined() || !to.defined() {
		return false
	}
	length := math.Hypot(to.x-from.x, to.y-from.y)
	if length < 0.5 {
		return true
	}
	ux, uy := (to.x-from.x)/length, (to.y-from.y)/length
	head := min(3.5+2.5*s.width, length*0.6)
	base := point{to.x - ux*head, to.y - uy*head}
	d.line([]point{from, {base.x + ux, base.y + uy}}, false, s.stroke())
	half := head * 0.42
	d.line([]point{to, {base.x - uy*half, base.y + ux*half}, {base.x + uy*half, base.y - ux*half}}, true, `fill="`+s.color+`"`)
	return true
}

type legendEntry struct {
	runs []LabelRun
	draw func(x, y float64)
}

// legend lists entries in rows below the picture.
func (d *drawing) legend(entries []legendEntry) {
	x := 4.0
	if len(entries) > 0 {
		d.height += 18
	}
	for _, entry := range entries {
		width := 30 + runsWidth(entry.runs, textSize)
		if x > 4 && x+width > drawingWidth-4 {
			x = 4
			d.height += 18
		}
		entry.draw(x, d.height-8)
		d.text(x+26, d.height-4, textSize, "start", entry.runs, ink, "", false)
		x += width + 14
	}
}

// ticks chooses round values between two limits, at most the given number of
// intervals.
func niceTicks(low, high float64, intervals int) []float64 {
	raw := (high - low) / float64(intervals)
	power := math.Pow(10, math.Floor(math.Log10(raw)))
	step := 10 * power
	for _, factor := range []float64{1, 2, 5} {
		if factor*power >= raw*0.999 {
			step = factor * power
			break
		}
	}
	return multiples(low, high, step)
}

func multiples(low, high, step float64) []float64 {
	var list []float64
	first := math.Ceil(low/step - 1e-9)
	for i := first; i*step <= high+step*1e-9 && len(list) < 200; i++ {
		list = append(list, i*step)
	}
	return list
}

func logTicks(low, high float64) []float64 {
	var list []float64
	first, last := int(math.Floor(math.Log10(low))), int(math.Ceil(math.Log10(high)))
	factors := []float64{1}
	if last-first <= 2 {
		factors = []float64{1, 2, 5}
	}
	every := (last-first)/6 + 1
	for exponent := first; exponent <= last; exponent += every {
		for _, factor := range factors {
			if v := factor * math.Pow(10, float64(exponent)); v >= low*(1-1e-9) && v <= high*(1+1e-9) {
				list = append(list, v)
			}
		}
	}
	return list
}

// plane maps the coordinates of a plot or diagram to the picture.
type plane struct {
	x, y                     axis
	left, top, right, bottom float64
}

func fractionOf(a axis, v float64) float64 {
	if a.log {
		if v <= 0 {
			return math.NaN()
		}
		return math.Log(v/a.minimum) / math.Log(a.maximum/a.minimum)
	}
	return (v - a.minimum) / (a.maximum - a.minimum)
}

func (p *plane) at(x, y float64) point {
	return point{p.left + fractionOf(p.x, x)*(p.right-p.left), p.bottom - fractionOf(p.y, y)*(p.bottom-p.top)}
}

func (p *plane) flat() bool { return !p.x.log && !p.y.log }

func axisTitle(n *node) []LabelRun {
	runs := ParseLabel(n.get("label").text())
	if unit := n.get("unit").text(); unit != "" {
		if len(runs) > 0 {
			return valueRuns(append(runs, LabelRun{" (" + unit + ")", "base"}), nil, "")
		}
		return plainRuns(unit)
	}
	return runs
}

type tick struct {
	value float64
	runs  []LabelRun
}

func axisTicks(n *node, a axis, intervals int) []tick {
	var list []tick
	if labelled := n.get("ticks").list(); labelled != nil {
		for _, item := range labelled {
			if v := item.get("value").num; v >= a.minimum && v <= a.maximum {
				list = append(list, tick{v, ParseLabel(item.get("label").text())})
			}
		}
		return list
	}
	var values []float64
	if spacing, ok := n.get("ticks").number(); ok && (a.maximum-a.minimum)/spacing <= 50 {
		values = multiples(a.minimum, a.maximum, spacing)
	} else if a.log {
		values = logTicks(a.minimum, a.maximum)
	} else {
		values = niceTicks(a.minimum, a.maximum, intervals)
	}
	for _, v := range values {
		if math.Abs(v) < (a.maximum-a.minimum)*1e-9 {
			v = 0
		}
		list = append(list, tick{v, formatValue(v)})
	}
	return list
}

func (d *drawing) plane(v *view) {
	p := &plane{x: v.x, y: v.y, left: 6, right: drawingWidth - 6, top: d.height + 6}
	var xTicks, yTicks []tick
	n := v.source
	isPlot := v.kind == "plot"
	if isPlot {
		xTicks, yTicks = axisTicks(n.get("x"), v.x, 6), axisTicks(n.get("y"), v.y, 6)
		if title := axisTitle(n.get("y")); len(title) > 0 {
			d.height += 16
			d.text(2, d.height-3, textSize, "start", title, quietInk, "", false)
		}
		widest := 0.0
		for _, t := range yTicks {
			widest = max(widest, runsWidth(t.runs, 11))
		}
		p.left, p.right, p.top = min(widest+10, 110), drawingWidth-12, d.height+8
	}
	height := 230.0
	if !isPlot || n.get("aspect").text() == "equal" {
		width := p.right - p.left
		if ratio := (v.y.maximum - v.y.minimum) / (v.x.maximum - v.x.minimum); p.flat() && ratio*width <= 340 {
			height = max(ratio*width, 24)
		} else if p.flat() {
			height = 340
			used := max(height/ratio, 24)
			p.left += (width - used) / 2
			p.right = p.left + used
		}
	}
	p.bottom = p.top + height
	grid := func(axis string) bool { g := n.get(axis).get("grid"); return g == nil || g.bool }
	if isPlot {
		used := -math.MaxFloat64
		for _, t := range xTicks {
			at := p.at(t.value, v.y.minimum)
			if grid("x") {
				d.line([]point{{at.x, p.top}, {at.x, p.bottom}}, false, `stroke="`+gridInk+`"`)
			}
			d.line([]point{{at.x, p.bottom}, {at.x, p.bottom + 4}}, false, `stroke="`+quietInk+`"`)
			if width := runsWidth(t.runs, 11); at.x-width/2 > used+4 {
				d.text(at.x, p.bottom+15, 11, "middle", t.runs, quietInk, "", false)
				used = at.x + width/2
			}
		}
		lowest := math.MaxFloat64
		for _, t := range yTicks {
			at := p.at(v.x.minimum, t.value)
			if grid("y") {
				d.line([]point{{p.left, at.y}, {p.right, at.y}}, false, `stroke="`+gridInk+`"`)
			}
			d.line([]point{{p.left - 4, at.y}, {p.left, at.y}}, false, `stroke="`+quietInk+`"`)
			if at.y+13 <= lowest || t.value == v.y.minimum && lowest == math.MaxFloat64 {
				d.text(p.left-6, at.y+4, 11, "end", t.runs, quietInk, "", false)
				lowest = at.y
			}
		}
		for _, zero := range [][]point{{p.at(0, v.y.minimum), p.at(0, v.y.maximum)}, {p.at(v.x.minimum, 0), p.at(v.x.maximum, 0)}} {
			if inside := zero[0].x >= p.left && zero[0].x <= p.right && zero[0].y <= p.bottom && zero[1].y >= p.top; inside && p.flat() {
				d.line(zero, false, `stroke="`+mutedInk+`"`)
			}
		}
		d.line([]point{{p.left, p.top}, {p.left, p.bottom}, {p.right, p.bottom}}, false, `fill="none" stroke="`+quietInk+`"`)
	} else {
		d.line([]point{{p.left, p.top}, {p.right, p.top}, {p.right, p.bottom}, {p.left, p.bottom}}, true, `fill="none" stroke="`+gridInk+`"`)
	}
	d.clips++
	clip := fmt.Sprintf("clip-%s-%d", d.prefix, d.clips)
	d.print(`<clipPath id="%s"><rect x="%s" y="%s" width="%s" height="%s"/></clipPath><g clip-path="url(#%s)">`,
		clip, short(p.left-1), short(p.top-1), short(p.right-p.left+2), short(p.bottom-p.top+2), clip)
	d.taken = nil
	var labels []func()
	var entries []legendEntry
	for _, m := range v.marks {
		for i, c := range d.s.copies(m) {
			place, visible := d.planeMark(p, c)
			label := d.markLabel(c)
			if len(label) == 0 || !visible {
				continue
			}
			if place != nil {
				labels = append(labels, func() { d.placeLabel(p, *place, label) })
			} else if i == 0 {
				entries = append(entries, d.legendFor(m, label))
			}
		}
	}
	d.out.WriteString("</g>")
	for _, label := range labels {
		label()
	}
	d.height = p.bottom
	if isPlot {
		d.height += 18
		if title := axisTitle(n.get("x")); len(title) > 0 {
			d.height += 14
			d.text((p.left+p.right)/2, d.height-3, textSize, "middle", title, quietInk, "", false)
		}
	}
	d.legend(entries)
}

func (d *drawing) markLabel(c markCopy) []LabelRun {
	n := c.m.source
	if c.m.kind == "text" {
		return nil
	}
	var value []LabelRun
	if n.has("value") {
		value = formatValue(c.value("value", math.NaN()))
	}
	return valueRuns(ParseLabel(n.get("label").text()), value, n.get("unit").text())
}

// placeLabel writes the name of a mark next to a point of it.
func (d *drawing) placeLabel(p *plane, at point, runs []LabelRun) {
	if at.x < p.left-2 || at.x > p.right+2 || at.y < p.top-2 || at.y > p.bottom+2 {
		return // the mark is outside the picture
	}
	// The first place that lies in the picture and covers no other text, or the
	// first that lies in the picture.
	type spot struct {
		anchor string
		x, y   float64
	}
	var fallback, chosen *spot
	for _, y := range []float64{at.y - 6, at.y + 15, at.y + 4, at.y - 20, at.y + 29} {
		for _, s := range []spot{{"start", at.x + 7, y}, {"end", at.x - 7, y}} {
			b := textBox(s.x, s.y, s.anchor, runs)
			if b.left < p.left || b.right > p.right || b.top < p.top-2 || b.bottom > p.bottom+2 {
				continue
			}
			if fallback == nil {
				fallback = &s
			}
			if chosen == nil && d.free(b) {
				chosen = &s
			}
		}
	}
	if chosen == nil {
		chosen = fallback
	}
	if chosen == nil {
		chosen = &spot{"start", at.x + 7, at.y - 6}
	}
	d.taken = append(d.taken, textBox(chosen.x, chosen.y, chosen.anchor, runs))
	d.text(chosen.x, chosen.y, textSize, chosen.anchor, runs, ink, "", true)
}

func (d *drawing) legendFor(m *mark, runs []LabelRun) legendEntry {
	s := markStyle(m.source)
	return legendEntry{runs, func(x, y float64) {
		switch as := m.source.get("as").text(); {
		case m.kind == "data" && as != "line" && as != "bars":
			d.marker(x+10, y, 4, s)
		case m.kind == "area" || as == "bars" || m.source.get("fill") != nil && m.source.get("fill").bool:
			d.line([]point{{x, y - 5}, {x + 20, y - 5}, {x + 20, y + 5}, {x, y + 5}}, true, s.area(true))
		case m.kind == "vector_field":
			d.arrow(point{x, y}, point{x + 20, y}, s)
		default:
			d.line([]point{{x, y}, {x + 20, y}}, false, s.stroke())
		}
	}}
}

// sample evaluates a curve between two parameter values and calls emit for each
// connected piece. It refines where the curve bends or ends, and breaks it where
// a jump is larger than the picture.
func (d *drawing) sample(from, to, jump float64, at func(v float64) point, emit func([]point)) {
	if from != from || to != to {
		return
	}
	const steps = 200
	var piece []point
	flush := func() {
		if len(piece) > 1 {
			emit(piece)
		}
		piece = nil
	}
	distance := func(a, b point) float64 { return math.Hypot(a.x-b.x, a.y-b.y) }
	var between func(a, b float64, pa, pb point, depth int)
	between = func(a, b float64, pa, pb point, depth int) {
		if depth > 0 && (pa.defined() != pb.defined() || pa.defined() && distance(pa, pb) > 6) && d.points+len(piece) < maxDrawingPoints {
			middle := a + (b-a)/2
			pm := at(middle)
			between(a, middle, pa, pm, depth-1)
			between(middle, b, pm, pb, depth-1)
			return
		}
		switch {
		case !pb.defined():
			flush()
		case !pa.defined() || distance(pa, pb) > jump && distance(pa, pb) > 6:
			flush()
			piece = []point{pb}
		default:
			piece = append(piece, pb)
		}
	}
	previous, v := at(from), from
	if previous.defined() {
		piece = []point{previous}
	}
	for i := 1; i <= steps; i++ {
		next := from + (to-from)*float64(i)/steps
		p := at(next)
		between(v, next, previous, p, 7)
		previous, v = p, next
	}
	flush()
}

func pairs(values []float64) [][2]float64 {
	var out [][2]float64
	for i := 0; i+1 < len(values); i += 2 {
		out = append(out, [2]float64{values[i], values[i+1]})
	}
	return out
}

// planeMark draws one copy of a mark. It returns the place for its label, or
// nil when the mark belongs in the legend, and whether anything was drawn.
func (d *drawing) planeMark(p *plane, c markCopy) (place *point, visible bool) {
	n, s := c.m.source, markStyle(c.m.source)
	jump := (p.bottom - p.top) * 0.98
	filled := n.get("fill") != nil && n.get("fill").bool
	number := func(name string) float64 { return c.value(name, math.NaN()) }
	mapped := func(name string) []point {
		var out []point
		for _, pair := range pairs(c.values(name)) {
			out = append(out, p.at(pair[0], pair[1]))
		}
		return out
	}
	// around returns points of an ellipse in the plane's units.
	around := func(center []float64, rx, ry, rotation, start, sweep float64) []point {
		if !(rx >= 0) || !(ry >= 0) || len(center) < 2 {
			return nil
		}
		count := max(2, int(math.Ceil(math.Abs(sweep)/(math.Pi/36))))
		var out []point
		for i := 0; i <= count; i++ {
			sin, cos := math.Sincos(start + sweep*float64(i)/float64(count))
			sr, cr := math.Sincos(rotation)
			out = append(out, p.at(center[0]+rx*cos*cr-ry*sin*sr, center[1]+rx*cos*sr+ry*sin*cr))
		}
		return out
	}
	shape := func(points []point, closed bool) (*point, bool) {
		attributes := s.stroke()
		if closed {
			attributes = s.area(filled)
		}
		if !d.line(points, closed, attributes) {
			return nil, false
		}
		best := points[0]
		for _, q := range points {
			if q.y < best.y {
				best = q
			}
		}
		best.y = max(best.y, p.top+1)
		return &best, true
	}
	switch c.m.kind {
	case "function", "area", "parametric":
		domain := c.values("domain")
		if domain == nil {
			domain = []float64{p.x.minimum, p.x.maximum}
		}
		if c.m.kind == "function" {
			from, to := max(min(domain[0], domain[1]), p.x.minimum), min(max(domain[0], domain[1]), p.x.maximum)
			if from < to {
				d.sample(from, to, jump, func(v float64) point { return p.at(v, c.value("expression", 0, v)) }, func(piece []point) {
					visible = d.line(piece, false, s.stroke()) || visible
				})
			}
			return nil, true
		}
		if c.m.kind == "parametric" {
			d.sample(domain[0], domain[1], jump*1.5, func(v float64) point { return p.at(c.value("x", 0, v), c.value("y", 0, v)) }, func(piece []point) {
				d.line(piece, false, s.stroke())
			})
			return nil, true
		}
		from, to := max(min(domain[0], domain[1]), p.x.minimum), min(max(domain[0], domain[1]), p.x.maximum)
		var upper, lower []point
		flush := func() {
			slices.Reverse(lower)
			d.line(append(upper, lower...), true, s.area(true))
			upper, lower = nil, nil
		}
		for i := 0; i <= 240 && from < to; i++ {
			v := from + (to-from)*float64(i)/240
			a, b := p.at(v, c.value("expression", 0, v)), p.at(v, c.value("to", 0, v))
			if p.y.log && !b.defined() {
				b = point{a.x, p.bottom}
			}
			if !a.defined() || !b.defined() {
				flush()
				continue
			}
			upper, lower = append(upper, a), append(lower, b)
		}
		flush()
		return nil, true

	case "contour":
		d.contour(p, c, s)
		return nil, true
	case "vector_field":
		d.field(p, c, s)
		return nil, true

	case "data", "trajectory":
		if c.m.kind == "trajectory" && c.s.cursor == 0 {
			// The whole run: see SVG.
			c.s.place(math.MaxInt)
			defer c.s.place(0)
		}
		var points []point
		for _, row := range c.rows("x", "y") {
			points = append(points, p.at(row[0], row[1]))
		}
		as := n.get("as").text()
		if c.m.kind == "trajectory" || as == "line" {
			var piece []point
			for _, q := range append(points, point{math.NaN(), 0}) {
				if q.defined() {
					piece = append(piece, q)
					continue
				}
				if len(piece) > 1 {
					d.line(piece, false, s.stroke())
				} else if len(piece) == 1 {
					d.marker(piece[0].x, piece[0].y, 3, s)
				}
				piece = nil
			}
			return nil, true
		}
		if as == "bars" {
			base := p.bottom
			if zero := p.at(p.x.minimum, 0); !p.y.log && zero.y < p.bottom {
				base = max(zero.y, p.top)
			}
			var xs []float64
			for _, q := range points {
				if q.defined() {
					xs = append(xs, q.x)
				}
			}
			slices.Sort(xs)
			width := 24.0
			for i := 1; i < len(xs); i++ {
				if gap := xs[i] - xs[i-1]; gap > 0.5 {
					width = min(width, gap*0.75)
				}
			}
			for _, q := range points {
				if q.defined() {
					d.line([]point{{q.x - width/2, base}, {q.x - width/2, q.y}, {q.x + width/2, q.y}, {q.x + width/2, base}}, true, s.area(true))
				}
			}
			return nil, true
		}
		for _, q := range points {
			if q.defined() {
				d.marker(q.x, q.y, 4, s)
			}
		}
		return nil, true

	case "point":
		at := p.at(number("x"), number("y"))
		if !at.defined() {
			return nil, false
		}
		radius := 4.5
		if s.width > 3 {
			radius = 6
		}
		d.marker(at.x, at.y, radius, s)
		return &at, true

	case "segment", "arrow":
		ends := append(mapped("from"), mapped("to")...)
		if c.m.kind == "segment" {
			if !d.line(ends, false, s.stroke()) {
				return nil, false
			}
		} else if !d.arrow(ends[0], ends[1], s) {
			return nil, false
		}
		middle := point{(ends[0].x + ends[1].x) / 2, (ends[0].y + ends[1].y) / 2}
		if c.m.kind == "arrow" {
			middle = point{ends[0].x + 0.7*(ends[1].x-ends[0].x), ends[0].y + 0.7*(ends[1].y-ends[0].y)}
		}
		return &middle, true

	case "line":
		switch through := c.values("through"); {
		case through != nil:
			slope := number("slope")
			at := func(v float64) point { return p.at(v, through[1]+slope*(v-through[0])) }
			if p.flat() {
				if d.line([]point{at(p.x.minimum), at(p.x.maximum)}, false, s.stroke()) {
					return nil, true
				}
				return nil, false
			}
			d.sample(p.x.minimum, p.x.maximum, jump, at, func(piece []point) { d.line(piece, false, s.stroke()) })
			return nil, true
		case n.has("x"):
			x := p.at(number("x"), p.y.minimum).x
			return nil, d.line([]point{{x, p.top}, {x, p.bottom}}, false, s.stroke())
		}
		y := p.at(p.x.minimum, number("y")).y
		return nil, d.line([]point{{p.left, y}, {p.right, y}}, false, s.stroke())

	case "polyline":
		return shape(mapped("points"), false)
	case "polygon":
		return shape(mapped("points"), true)
	case "circle":
		r := number("radius")
		return shape(around(c.values("center"), r, r, 0, 0, 2*math.Pi), true)
	case "ellipse":
		return shape(around(c.values("center"), number("rx"), number("ry"), c.value("rotation", 0), 0, 2*math.Pi), true)
	case "arc":
		r, start, end := number("radius"), number("start"), number("end")
		if start != start || end != end {
			return nil, false
		}
		sweep := min(max(end-start, -2*math.Pi), 2*math.Pi)
		return shape(around(c.values("center"), r, r, 0, start, sweep), false)
	case "rectangle", "image":
		a, b := c.values("from"), c.values("to")
		corners := []point{p.at(a[0], a[1]), p.at(b[0], a[1]), p.at(b[0], b[1]), p.at(a[0], b[1])}
		if c.m.kind == "image" && corners[0].defined() && corners[2].defined() {
			left, top := min(corners[0].x, corners[2].x), min(corners[0].y, corners[2].y)
			if d.image != nil {
				if address := d.image(n.get("source").text()); address != "" {
					d.print(`<image x="%s" y="%s" width="%s" height="%s" preserveAspectRatio="none" href="%s"/>`, short(left), short(top),
						short(math.Abs(corners[2].x-corners[0].x)), short(math.Abs(corners[2].y-corners[0].y)), xmlText(address))
					return &point{left, top}, true
				}
			}
		}
		return shape(corners, true)

	case "angle":
		vertex, from, to := c.values("vertex"), c.values("from"), c.values("to")
		corner, first, second := p.at(vertex[0], vertex[1]), p.at(from[0], from[1]), p.at(to[0], to[1])
		if !corner.defined() || !first.defined() || !second.defined() {
			return nil, false
		}
		start := math.Atan2(from[1]-vertex[1], from[0]-vertex[0])
		sweep := math.Mod(math.Atan2(to[1]-vertex[1], to[0]-vertex[0])-start+4*math.Pi, 2*math.Pi)
		sx, sy := 1.0, 1.0
		if p.flat() {
			sx, sy = (p.right-p.left)/(p.x.maximum-p.x.minimum), (p.bottom-p.top)/(p.y.maximum-p.y.minimum)
		}
		radius := min(24, 0.6*math.Hypot(first.x-corner.x, first.y-corner.y), 0.6*math.Hypot(second.x-corner.x, second.y-corner.y))
		at := func(angle, r float64) point {
			x, y := math.Cos(angle)*sx, -math.Sin(angle)*sy
			length := math.Hypot(x, y)
			return point{corner.x + r*x/length, corner.y + r*y/length}
		}
		var points []point
		if math.Abs(sweep-math.Pi/2) < 1e-6 && sx == sy {
			points = []point{at(start, radius*0.6), at(start+sweep/2, radius*0.6*math.Sqrt2), at(start+sweep, radius*0.6)}
		} else {
			for i := 0; i <= 40; i++ {
				points = append(points, at(start+sweep*float64(i)/40, radius))
			}
		}
		d.line(points, false, s.stroke())
		label := at(start+sweep/2, radius+10)
		if runs := d.markLabel(c); len(runs) > 0 {
			d.taken = append(d.taken, textBox(label.x, label.y+4, "middle", runs))
			d.text(label.x, label.y+4, textSize, "middle", runs, ink, "", true)
		}
		return &label, false // the label is written here

	case "text":
		at := mapped("at")[0]
		if !at.defined() {
			return nil, false
		}
		var value []LabelRun
		if n.has("value") {
			value = formatValue(number("value"))
		}
		attributes := ""
		if n.get("emphasis").text() == "strong" {
			attributes = `font-weight="600"`
		}
		anchor, runs := firstText(n.get("align").text(), "middle"), valueRuns(ParseLabel(n.get("text").text()), value, n.get("unit").text())
		if attributes == "" { // not rotated
			d.taken = append(d.taken, textBox(at.x, at.y+4, anchor, runs))
		}
		d.text(at.x, at.y+4, textSize, anchor, runs, ink, attributes, true)
		return nil, true
	}
	return nil, false
}

// contour draws level curves by marching over a grid.
func (d *drawing) contour(p *plane, c markCopy, s style) {
	const columns, rows = 72, 60
	var values [rows + 1][columns + 1]float64
	x := func(i float64) float64 { return p.x.minimum + (p.x.maximum-p.x.minimum)*i/columns }
	y := func(j float64) float64 { return p.y.minimum + (p.y.maximum-p.y.minimum)*j/rows }
	for j := range values {
		for i := range values[j] {
			values[j][i] = c.value("expression", 0, x(float64(i)), y(float64(j)))
		}
	}
	for _, item := range c.m.source.get("levels").list() {
		level := item.num
		var path strings.Builder
		for j := range rows {
			for i := range columns {
				// The corners counterclockwise from the lower left.
				corner := [4]float64{values[j][i], values[j][i+1], values[j+1][i+1], values[j+1][i]}
				places := [4][2]float64{{float64(i), float64(j)}, {float64(i + 1), float64(j)}, {float64(i + 1), float64(j + 1)}, {float64(i), float64(j + 1)}}
				if sum := corner[0] + corner[1] + corner[2] + corner[3]; sum != sum {
					continue
				}
				var cuts []point
				for k := range 4 {
					a, b := corner[k], corner[(k+1)%4]
					if (a >= level) == (b >= level) {
						continue
					}
					share := (level - a) / (b - a)
					from, to := places[k], places[(k+1)%4]
					cuts = append(cuts, p.at(x(from[0]+share*(to[0]-from[0])), y(from[1]+share*(to[1]-from[1]))))
				}
				for k := 0; k+1 < len(cuts); k += 2 {
					d.points += 2
					fmt.Fprintf(&path, "M%s %sL%s %s", short(cuts[k].x), short(cuts[k].y), short(cuts[k+1].x), short(cuts[k+1].y))
				}
			}
		}
		if path.Len() > 0 {
			d.print(`<path d="%s" %s/>`, path.String(), s.stroke())
		}
	}
}

// field draws the arrows of a vector field at the centres of equal cells.
func (d *drawing) field(p *plane, c markCopy, s style) {
	columns, rows := 15, 11
	if v, ok := c.m.source.get("columns").number(); ok {
		columns = int(v)
	}
	if v, ok := c.m.source.get("rows").number(); ok {
		rows = int(v)
	}
	sx, sy := (p.right-p.left)/(p.x.maximum-p.x.minimum), (p.bottom-p.top)/(p.y.maximum-p.y.minimum)
	type arrow struct{ at, by point }
	var arrows []arrow
	longest := 0.0
	for j := range rows {
		for i := range columns {
			x := p.x.minimum + (float64(i)+0.5)*(p.x.maximum-p.x.minimum)/float64(columns)
			y := p.y.minimum + (float64(j)+0.5)*(p.y.maximum-p.y.minimum)/float64(rows)
			by := point{c.value("x", 0, x, y) * sx, -c.value("y", 0, x, y) * sy}
			if length := math.Hypot(by.x, by.y); by.defined() && length > 0 && length-length == 0 {
				arrows = append(arrows, arrow{p.at(x, y), by})
				longest = max(longest, length)
			}
		}
	}
	cell := 0.92 * min((p.right-p.left)/float64(columns), (p.bottom-p.top)/float64(rows))
	s.width = min(s.width, 1.3)
	for _, a := range arrows {
		length := math.Hypot(a.by.x, a.by.y)
		scale := cell / longest
		if c.m.source.get("length").text() == "uniform" {
			scale = cell * 0.8 / length
		}
		if length*scale < 1.2 { // too short for an arrow
			d.print(`<circle cx="%s" cy="%s" r="0.8" fill="%s"/>`, short(a.at.x), short(a.at.y), s.color)
			d.points++
			continue
		}
		half := point{a.by.x * scale / 2, a.by.y * scale / 2}
		d.arrow(point{a.at.x - half.x, a.at.y - half.y}, point{a.at.x + half.x, a.at.y + half.y}, s)
	}
}

// space draws a three-dimensional view from its first camera position. Every
// axis is scaled to the same length.
func (d *drawing) space(v *view) {
	azimuth, elevation := -60.0, 30.0
	if a, ok := v.source.get("camera").get("azimuth").number(); ok {
		azimuth = a
	}
	if a, ok := v.source.get("camera").get("elevation").number(); ok {
		elevation = a
	}
	sa, ca := math.Sincos(azimuth * math.Pi / 180)
	sh, ch := math.Sincos(elevation * math.Pi / 180)
	// project returns the place in units of half an axis, and the depth, which
	// is larger for what is nearer.
	project := func(x, y, z float64) (point, float64) {
		x, y, z = 2*fractionOf(v.x, x)-1, 2*fractionOf(v.y, y)-1, 2*fractionOf(v.z, z)-1
		return point{-x*sa + y*ca, -x*sh*ca - y*sh*sa + z*ch}, x*ch*ca + y*ch*sa + z*sh
	}
	corner := func(i int) (x, y, z float64) {
		pick := func(a axis, high bool) float64 {
			if high {
				return a.maximum
			}
			return a.minimum
		}
		return pick(v.x, i&1 != 0), pick(v.y, i&2 != 0), pick(v.z, i&4 != 0)
	}
	low, high := point{math.Inf(1), math.Inf(1)}, point{math.Inf(-1), math.Inf(-1)}
	for i := range 8 {
		q, _ := project(corner(i))
		low, high = point{min(low.x, q.x), min(low.y, q.y)}, point{max(high.x, q.x), max(high.y, q.y)}
	}
	const margin = 34.0
	scale := min((drawingWidth-2*margin)/max(high.x-low.x, 0.1), 270/max(high.y-low.y, 0.1))
	top := d.height + margin/2
	place := func(x, y, z float64) (point, float64) {
		q, depth := project(x, y, z)
		return point{drawingWidth/2 + (q.x-(low.x+high.x)/2)*scale, top + (high.y-q.y)*scale}, depth
	}
	edge := func(a, b int, attributes string) {
		from, _ := place(corner(a))
		to, _ := place(corner(b))
		d.line([]point{from, to}, false, attributes)
	}
	for _, e := range [][2]int{{0, 1}, {0, 2}, {1, 3}, {2, 3}, {0, 4}, {1, 5}, {2, 6}, {3, 7}, {4, 5}, {4, 6}, {5, 7}, {6, 7}} {
		edge(e[0], e[1], `stroke="`+gridInk+`"`)
	}
	// The axes run along the edges at the minimum of the other two.
	center := point{drawingWidth / 2, top + (high.y-low.y)*scale/2}
	for i, name := range []string{"x", "y", "z"} {
		a := []axis{v.x, v.y, v.z}[i]
		edge(0, 1<<i, `stroke="`+quietInk+`" stroke-width="1.4"`)
		from, _ := place(corner(0))
		to, _ := place(corner(1 << i))
		out := func(q point, by float64) point {
			length := max(math.Hypot(q.x-center.x, q.y-center.y), 1)
			return point{q.x + (q.x-center.x)/length*by, q.y + (q.y-center.y)/length*by}
		}
		title := axisTitle(v.source.get(name))
		if len(title) == 0 {
			title = plainRuns(name)
		}
		middle := out(point{(from.x + to.x) / 2, (from.y + to.y) / 2}, 16)
		d.text(middle.x, middle.y+4, textSize, "middle", title, quietInk, "", true)
		end := out(to, 10)
		d.text(end.x, end.y+4, 11, "middle", formatValue(a.maximum), quietInk, "", true)
	}
	origin, _ := place(corner(0))
	d.text(origin.x, origin.y+15, 11, "middle", valueRuns(append(append(append(append(formatValue(v.x.minimum), LabelRun{", ", "base"}), formatValue(v.y.minimum)...), LabelRun{", ", "base"}), formatValue(v.z.minimum)...), nil, ""), quietInk, "", true)

	type face struct {
		depth float64
		draw  func()
	}
	var faces []face
	var labels []func()
	var entries []legendEntry
	for _, m := range v.marks {
		s := markStyle(m.source)
		for i, c := range d.s.copies(m) {
			corners := func(name string) (points []point, depth float64, ok bool) {
				values := c.values(name)
				for i := 0; i+2 < len(values); i += 3 {
					q, z := place(values[i], values[i+1], values[i+2])
					points, depth = append(points, q), depth+z
				}
				for _, q := range points {
					if !q.defined() {
						return nil, 0, false
					}
				}
				return points, depth / float64(max(len(points), 1)), len(points) > 0
			}
			add := func(depth float64, draw func()) { faces = append(faces, face{depth, draw}) }
			var name *point
			switch m.kind {
			case "surface":
				domain := c.values("domain")
				if domain == nil {
					domain = []float64{v.x.minimum, v.x.maximum, v.y.minimum, v.y.maximum}
				}
				const cells = 28
				type sample struct {
					at       point
					z, depth float64
				}
				var grid [cells + 1][cells + 1]sample
				for j := range grid {
					for k := range grid[j] {
						x := domain[0] + (domain[1]-domain[0])*float64(k)/cells
						y := domain[2] + (domain[3]-domain[2])*float64(j)/cells
						z := c.value("expression", 0, x, y)
						if z < v.z.minimum || z > v.z.maximum {
							z = math.NaN() // outside the box
						}
						at, depth := place(x, y, z)
						grid[j][k] = sample{at, fractionOf(v.z, z), depth}
					}
				}
				for j := range cells {
					for k := range cells {
						q := []sample{grid[j][k], grid[j][k+1], grid[j+1][k+1], grid[j+1][k]}
						z := (q[0].z + q[1].z + q[2].z + q[3].z) / 4
						points := []point{q[0].at, q[1].at, q[2].at, q[3].at}
						if z != z {
							continue
						}
						color := shade(s.color, z)
						add((q[0].depth+q[1].depth+q[2].depth+q[3].depth)/4, func() {
							d.line(points, true, `fill="`+color+`" stroke="`+s.color+`" stroke-width="0.4" stroke-linejoin="round"`)
						})
					}
				}
			case "curve", "trajectory":
				var points []point
				var depths []float64
				if m.kind == "curve" {
					domain := c.values("domain")
					for k := 0; k <= 300; k++ {
						at := domain[0] + (domain[1]-domain[0])*float64(k)/300
						q, z := place(c.value("x", 0, at), c.value("y", 0, at), c.value("z", 0, at))
						points, depths = append(points, q), append(depths, z)
					}
				} else {
					whole := c.s.cursor == 0
					if whole {
						c.s.place(math.MaxInt)
					}
					for _, row := range c.rows("x", "y", "z") {
						q, z := place(row[0], row[1], row[2])
						points, depths = append(points, q), append(depths, z)
					}
					if whole {
						c.s.place(0)
					}
				}
				// Short pieces, so that a surface can hide a part.
				size := max(1, len(points)/60)
				for k := 0; k+1 < len(points); k += size {
					piece := points[k:min(k+size+1, len(points))]
					add(depths[k]+0.05, func() { d.line(piece, false, s.stroke()) })
				}
			case "point":
				at, depth := place(c.value("x", 0), c.value("y", 0), c.value("z", 0))
				if !at.defined() {
					continue
				}
				add(depth+0.1, func() { d.marker(at.x, at.y, 4.5, s) })
				name = &at
			case "segment", "arrow":
				a, near, ok := corners("from")
				b, far, also := corners("to")
				if !ok || !also {
					continue
				}
				add((near+far)/2+0.1, func() {
					if m.kind == "arrow" {
						d.arrow(a[0], b[0], s)
					} else {
						d.line([]point{a[0], b[0]}, false, s.stroke())
					}
				})
				name = &point{a[0].x + 0.7*(b[0].x-a[0].x), a[0].y + 0.7*(b[0].y-a[0].y)}
			case "polygon":
				points, depth, ok := corners("points")
				if !ok {
					continue
				}
				filled := m.source.get("fill") != nil && m.source.get("fill").bool
				add(depth, func() { d.line(points, true, s.area(filled)) })
				name = &points[0]
			case "text":
				if points, _, ok := corners("at"); ok {
					labels = append(labels, func() {
						d.text(points[0].x, points[0].y+4, textSize, "middle", valueRuns(ParseLabel(m.source.get("text").text()), nil, ""), ink, "", true)
					})
				}
				continue
			}
			if label := d.markLabel(c); len(label) > 0 && name != nil {
				at := *name
				labels = append(labels, func() { d.text(at.x+7, at.y-6, textSize, "start", label, ink, "", true) })
			} else if len(label) > 0 && i == 0 {
				entries = append(entries, d.legendFor(m, label))
			}
		}
	}
	slices.SortStableFunc(faces, func(a, b face) int {
		switch {
		case a.depth < b.depth:
			return -1
		case a.depth > b.depth:
			return 1
		}
		return 0
	})
	for _, f := range faces {
		f.draw()
	}
	for _, label := range labels {
		label()
	}
	d.height = top + (high.y-low.y)*scale + margin/2 + 6
	d.legend(entries)
}

// shade mixes a colour with white, less so for higher places.
func shade(color string, height float64) string {
	v, _ := strconv.ParseUint(color[1:], 16, 32)
	share := 0.85 - 0.6*min(max(height, 0), 1)
	mix := func(shift uint) int {
		c := float64(v >> shift & 0xff)
		return int(math.Round(c + (255-c)*share))
	}
	return fmt.Sprintf("#%02x%02x%02x", mix(16), mix(8), mix(0))
}

// table draws the computed rows.
func (d *drawing) table(v *view) {
	var rows [][][]LabelRun
	header := make([][]LabelRun, len(v.columns))
	for i, column := range v.columns {
		header[i] = richRuns(column.label)
		if column.unit != "" {
			header[i] = valueRuns(append(header[i], LabelRun{" (" + column.unit + ")", "base"}), nil, "")
		}
	}
	for _, index := range d.s.indexes(v.repeat) {
		var row [][]LabelRun
		for _, column := range v.columns {
			row = append(row, formatValue(d.number(column.expression, index)))
		}
		rows = append(rows, row)
	}
	width := (drawingWidth - 4) / float64(len(v.columns))
	size := textSize
	if len(v.columns) > 6 {
		size = 11
	}
	lines, tallest := make([][][]LabelRun, len(header)), 1
	for i := range header {
		lines[i] = wrap(header[i], size, width-6)
		tallest = max(tallest, len(lines[i]))
	}
	for k := range tallest {
		d.height += 15
		for i := range lines {
			if k < len(lines[i]) {
				d.text(2+width*float64(i+1)-4, d.height-3, size, "end", lines[i][k], ink, `font-weight="600"`, false)
			}
		}
	}
	d.height += 3
	d.line([]point{{2, d.height}, {drawingWidth - 2, d.height}}, false, `stroke="`+quietInk+`"`)
	for _, row := range rows {
		d.height += 17
		for i, cell := range row {
			d.text(2+width*float64(i+1)-4, d.height-4, size, "end", cell, ink, "", false)
		}
		d.points += len(row)
		d.line([]point{{2, d.height}, {drawingWidth - 2, d.height}}, false, `stroke="`+gridInk+`"`)
	}
}

// number evaluates an expression within the budget of the drawing.
func (d *drawing) number(x *expr.Expression, locals ...float64) float64 {
	if d.s.e.Operations > d.s.budget {
		return math.NaN()
	}
	return d.s.e.Number(x, locals...)
}
