package mcf

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// This file draws the views without a coordinate system: flow, timeline and
// circuit.

type flowNode struct {
	source        *node
	lines         [][]LabelRun
	rank          int
	x, y          float64 // centre
	width, height float64
}

// flow draws the graph from top to bottom. The position of nodes is the
// reader's choice, and 360 units have no room for many columns.
func (d *drawing) flow(v *view) {
	index := map[string]int{}
	var nodes []*flowNode
	for i, n := range v.source.get("nodes").list() {
		index[n.get("id").str] = i
		nodes = append(nodes, &flowNode{source: n})
	}
	type link struct {
		from, to int
		source   *node
	}
	var links []link
	for _, e := range v.source.get("edges").list() {
		links = append(links, link{index[e.get("from").str], index[e.get("to").str], e})
	}
	// A node stands below all nodes that lead to it, except along edges that
	// close a loop.
	state := make([]int, len(nodes)) // 1: being visited, 2: done
	forward := make([]bool, len(links))
	var order []int
	var visit func(i int)
	visit = func(i int) {
		state[i] = 1
		for k, l := range links {
			if l.from == i && state[l.to] != 1 {
				forward[k] = true
				if state[l.to] == 0 {
					visit(l.to)
				}
			}
		}
		state[i] = 2
		order = append(order, i)
	}
	for i := range nodes {
		if state[i] == 0 {
			visit(i)
		}
	}
	slices.Reverse(order)
	for _, i := range order {
		for k, l := range links {
			if l.from == i && forward[k] {
				nodes[l.to].rank = max(nodes[l.to].rank, nodes[i].rank+1)
			}
		}
	}
	var ranks [][]*flowNode
	for _, n := range nodes {
		for len(ranks) <= n.rank {
			ranks = append(ranks, nil)
		}
		ranks[n.rank] = append(ranks[n.rank], n)
	}
	side := 0.0 // room for edges that go around
	for k, l := range links {
		if !forward[k] || nodes[l.to].rank != nodes[l.from].rank+1 {
			side = 34
		}
	}
	left, right := 4+side, drawingWidth-4-side
	const gap = 12.0
	for r, all := range ranks {
		if r > 0 {
			d.height += 34
		}
		for start := 0; start < len(all); start += 3 {
			row := all[start:min(start+3, len(all))]
			if start > 0 {
				d.height += gap
			}
			width := min((right-left-gap*float64(len(row)-1))/float64(len(row)), 210)
			tallest := 0.0
			for _, n := range row {
				n.width = width
				room := width - 14
				shape := n.source.get("shape").text()
				if shape == "decision" || shape == "data" {
					room = width * 0.68
				}
				n.lines = wrap(ParseLabel(n.source.get("text").text()), textSize, room)
				n.height = float64(len(n.lines))*15 + 14
				if shape == "decision" {
					n.height += 22
				}
				tallest = max(tallest, n.height)
			}
			total := width*float64(len(row)) + gap*float64(len(row)-1)
			for i, n := range row {
				n.x = (left+right)/2 - total/2 + (width+gap)*float64(i) + width/2
				n.y = d.height + 4 + tallest/2
			}
			d.height += tallest + 4
		}
	}
	type name struct {
		at   point
		runs []LabelRun
	}
	var names []name
	around := 0
	for k, l := range links {
		from, to := nodes[l.from], nodes[l.to]
		s := style{color: quietInk, width: 1.5, dash: markStyle(l.source).dash}
		var at point
		switch {
		case l.from == l.to:
			x, y := from.x+from.width/2, from.y
			d.print(`<path d="M%s %sC%s %s %s %s %s %s" %s/>`, short(x), short(y-7), short(x+28), short(y-18), short(x+28), short(y+18), short(x+7), short(y+7), s.stroke())
			d.arrow(point{x + 10, y + 9}, point{x, y + 6}, s)
			at = point{x + 14, y - 14}
		case forward[k] && to.rank == from.rank+1:
			a, b := point{from.x, from.y + from.height/2}, point{to.x, to.y - to.height/2}
			d.arrow(a, b, s)
			at = point{(a.x + b.x) / 2, (a.y+b.y)/2 + 4}
		default:
			// Around the other nodes, alternately on the right and on the left.
			sign, wall := 1.0, right
			if around++; around%2 == 0 {
				sign, wall = -1, left
			}
			bend := wall + sign*(12+float64(around/2%3)*8)
			a, b := point{from.x + sign*from.width/2, from.y}, point{to.x + sign*to.width/2, to.y}
			d.line([]point{a, {bend, a.y}, {bend, b.y}, {b.x + sign*8, b.y}}, false, s.stroke())
			d.arrow(point{b.x + sign*9, b.y}, b, s)
			at = point{bend, (a.y + b.y) / 2}
		}
		if label := l.source.get("label").text(); label != "" {
			names = append(names, name{at, ParseLabel(label)})
		}
	}
	for _, n := range nodes {
		s := markStyle(n.source)
		x, y, w, h := n.x, n.y, n.width/2, n.height/2
		attributes := fmt.Sprintf(`fill="%s" stroke="%s" stroke-width="%s" stroke-linejoin="round"`, shade(s.color, 0), s.color, short(s.width*0.75))
		switch n.source.get("shape").text() {
		case "decision":
			d.line([]point{{x, y - h}, {x + w, y}, {x, y + h}, {x - w, y}}, true, attributes)
		case "data":
			d.line([]point{{x - w + 12, y - h}, {x + w, y - h}, {x + w - 12, y + h}, {x - w, y + h}}, true, attributes)
		default:
			corner := 4.0
			if n.source.get("shape").text() == "terminal" {
				corner = min(h, 18)
			}
			d.points++
			d.print(`<rect x="%s" y="%s" width="%s" height="%s" rx="%s" %s/>`, short(x-w), short(y-h), short(2*w), short(2*h), short(corner), attributes)
		}
		weight := ""
		if n.source.get("emphasis").text() == "strong" {
			weight = `font-weight="600"`
		}
		for i, line := range n.lines {
			d.text(x, y+4-15*float64(len(n.lines)-1)/2+15*float64(i), textSize, "middle", line, ink, weight, false)
		}
	}
	for _, n := range names {
		d.text(n.at.x, n.at.y, 11, "middle", n.runs, ink, "", true)
	}
	d.height += 4
}

// timeline draws the scale on the left and the events in reading order on the
// right, joined by thin lines.
func (d *drawing) timeline(v *view) {
	events := v.source.get("events").list()
	low, high := math.Inf(1), math.Inf(-1)
	span := func(e *node) (float64, float64) {
		if e.has("range") {
			return e.get("range").get("from").num, e.get("range").get("to").num
		}
		return e.get("at").num, e.get("at").num
	}
	for _, e := range events {
		from, to := span(e)
		low, high = min(low, from), max(high, to)
	}
	if low == high {
		low, high = low-1, high+1
	}
	const axisX, textX = 56.0, 112.0
	type row struct {
		lines  [][]LabelRun
		date   [][]LabelRun
		height float64
	}
	rows, total := make([]row, len(events)), 0.0
	for i, e := range events {
		rows[i].date = wrap(plainRuns(e.get("date").text()), 11, drawingWidth-textX-4)
		rows[i].lines = wrap(ParseLabel(e.get("title").text()), textSize, drawingWidth-textX-4)
		rows[i].height = float64(len(rows[i].date))*14 + float64(len(rows[i].lines))*15 + 10
		total += rows[i].height
	}
	if unit := v.source.get("unit").text(); unit != "" {
		d.height += 16
		d.text(axisX, d.height-4, 11, "middle", plainRuns(unit), quietInk, "", false)
	}
	top := d.height + 8
	bottom := top + max(total-16, 60)
	at := func(value float64) float64 { return top + (value-low)/(high-low)*(bottom-top) }
	d.line([]point{{axisX, top - 4}, {axisX, bottom + 4}}, false, `stroke="`+quietInk+`" stroke-width="1.5"`)
	for _, value := range niceTicks(low, high, max(2, min(8, int((bottom-top)/36)))) {
		y := at(value)
		d.line([]point{{axisX - 4, y}, {axisX, y}}, false, `stroke="`+quietInk+`"`)
		label := formatValue(value)
		if value == math.Trunc(value) && math.Abs(value) < 1e6 {
			label = plainRuns(minus(fmt.Sprint(int(value)))) // years are not rounded
		}
		d.text(axisX-7, y+4, 11, "end", label, quietInk, "", false)
	}
	y := d.height + 2
	lanes := []float64{}
	for i, e := range events {
		s := markStyle(e)
		from, to := span(e)
		x := axisX
		if from < to {
			lane := 0
			for lane < len(lanes) && lanes[lane] >= from {
				lane++
			}
			if lane == len(lanes) {
				lanes = append(lanes, 0)
			}
			lanes[lane] = to
			x = axisX + 8 + 7*float64(min(lane, 3))
			d.line([]point{{x, at(from)}, {x, at(to)}}, false, fmt.Sprintf(`stroke="%s" stroke-width="5" stroke-linecap="round"`, s.color))
		} else {
			d.marker(x, at(from), 4.5, s)
		}
		d.line([]point{{x + 5, at((from + to) / 2)}, {textX - 14, y + 8}, {textX - 5, y + 8}}, false, `fill="none" stroke="`+mutedInk+`" stroke-width="0.8"`)
		line := y
		for _, part := range rows[i].date {
			line += 14
			d.text(textX, line-2, 11, "start", part, quietInk, "", false)
		}
		for _, part := range rows[i].lines {
			line += 15
			d.text(textX, line-2, textSize, "start", part, ink, "", false)
		}
		y += rows[i].height
	}
	d.height = max(bottom+8, y)
}

// circuit draws the components on their grid with the usual symbols.
func (d *drawing) circuit(v *view) {
	low, high := point{math.Inf(1), math.Inf(1)}, point{math.Inf(-1), math.Inf(-1)}
	ends := func(n *node) []point {
		var out []point
		for _, name := range []string{"from", "to", "at"} {
			if p := n.get(name).list(); len(p) == 2 {
				out = append(out, point{p[0].num, p[1].num})
			}
		}
		return out
	}
	for _, c := range v.components {
		for _, p := range ends(c.source) {
			low, high = point{min(low.x, p.x), min(low.y, p.y)}, point{max(high.x, p.x), max(high.y, p.y)}
		}
	}
	const margin = 52.0
	cell := min((drawingWidth-2*margin)/max(high.x-low.x, 1), 64)
	if rows := high.y - low.y; rows > 0 {
		cell = min(cell, max(420/rows, 12))
	}
	left := (drawingWidth - cell*(high.x-low.x)) / 2
	top := d.height + 26
	place := func(p point) point { return point{left + (p.x-low.x)*cell, top + (p.y-low.y)*cell} }
	var labels []func()
	for _, c := range v.components {
		s := markStyle(c.source)
		if c.source.get("series") == nil && c.source.get("emphasis") == nil {
			s.color = ink
		}
		s.width = min(s.width, 2.4) * 0.8
		runs := d.markLabel(markCopy{s: d.s, m: c})
		points := ends(c.source)
		a := place(points[0])
		if len(points) == 1 {
			if c.kind == "node" {
				d.print(`<circle cx="%s" cy="%s" r="3" fill="%s"/>`, short(a.x), short(a.y), s.color)
			} else {
				d.print(`<path d="M%s %sv9m-10 0h20m-16.5 4h13m-9.5 4h6" %s/>`, short(a.x), short(a.y), s.stroke())
			}
			d.points++
			if len(runs) > 0 {
				labels = append(labels, func() { d.text(a.x+8, a.y-6, textSize, "start", runs, ink, "", true) })
			}
			continue
		}
		b := place(points[1])
		length := math.Hypot(b.x-a.x, b.y-a.y)
		angle := math.Atan2(b.y-a.y, b.x-a.x) * 180 / math.Pi
		closed := c.fields["closed"] != nil && d.s.e.Boolean(c.fields["closed"][0])
		body, half := symbol(c.kind, closed)
		scale := min(1, length*0.8/max(2*half, 1))
		half *= scale
		d.points += 4
		d.print(`<g transform="translate(%s %s) rotate(%s)" %s>`, short(a.x), short(a.y), short(angle), s.stroke())
		if half == 0 {
			d.print(`<path d="M0 0H%s"/>`, short(length))
		} else {
			d.print(`<path d="M0 0H%sM%s 0H%s"/><g transform="translate(%s 0) scale(%.2f)">%s</g>`,
				short(length/2-half), short(length/2+half), short(length), short(length/2), scale, strings.ReplaceAll(body, "INK", s.color))
		}
		d.out.WriteString("</g>")
		if len(runs) > 0 {
			middle := point{(a.x + b.x) / 2, (a.y + b.y) / 2}
			vertical := math.Abs(b.x-a.x) < 1
			labels = append(labels, func() {
				switch {
				case !vertical:
					y := middle.y - 16
					if middle.y > top+(high.y-low.y)*cell/2 && high.y > low.y {
						y = middle.y + 26
					}
					d.text(middle.x, y, textSize, "middle", runs, ink, "", true)
				case middle.x > drawingWidth/2:
					d.wrapped(middle.x+16, middle.y, "start", drawingWidth-middle.x-20, runs)
				default:
					d.wrapped(middle.x-16, middle.y, "end", middle.x-20, runs)
				}
			})
		}
	}
	for _, label := range labels {
		label()
	}
	d.height = top + (high.y-low.y)*cell + 34
}

// wrapped writes text beside a component, centred on a height.
func (d *drawing) wrapped(x, y float64, anchor string, width float64, runs []LabelRun) {
	lines := wrap(runs, textSize, max(width, 40))
	for i, line := range lines {
		d.text(x, y+4+14*(float64(i)-float64(len(lines)-1)/2), textSize, anchor, line, ink, "", true)
	}
}

// symbol returns the drawing of a component along the x axis, centred on 0, and
// half its length. INK stands for its colour.
func symbol(kind string, closed bool) (body string, half float64) {
	round := `<circle r="12"/>`
	letter := func(s string) string {
		return round + `<text text-anchor="middle" y="4.5" fill="INK" stroke="none" font-size="13">` + s + `</text>`
	}
	switch kind {
	case "resistor":
		return `<rect x="-15" y="-6" width="30" height="12"/>`, 15
	case "capacitor":
		return `<path d="M-4 -12V12M4 -12V12"/>`, 4
	case "inductor":
		return `<path d="M-18 0a4.5 4.5 0 0 1 9 0a4.5 4.5 0 0 1 9 0a4.5 4.5 0 0 1 9 0a4.5 4.5 0 0 1 9 0"/>`, 18
	case "battery":
		// The longer line is the positive terminal, at the end "to".
		return `<path d="M-4 -6V6" stroke-width="4"/><path d="M4 -12V12"/><path d="M9 -14h6M12 -17v6" stroke-width="1.3"/>`, 4
	case "source":
		return round + `<path d="M4 0h6M7 -3v6M-10 0h6" stroke-width="1.3"/>`, 12
	case "current_source":
		return round + `<path d="M-7 0H5"/><path d="M8 0L1 -4V4Z" fill="INK" stroke="none"/>`, 12
	case "lamp":
		return round + `<path d="M-8.5 -8.5L8.5 8.5M-8.5 8.5L8.5 -8.5"/>`, 12
	case "ammeter":
		return letter("A"), 12
	case "voltmeter":
		return letter("V"), 12
	case "diode":
		return `<path d="M-7 -8V8L7 0Z" fill="INK"/><path d="M7 -8V8"/>`, 7
	case "switch":
		lever := `<path d="M-13 0L11 -12"/>`
		if closed {
			lever = `<path d="M-13 0H13"/>`
		}
		return lever + `<circle cx="-13" r="2.5" fill="INK"/><circle cx="13" r="2.5" fill="INK"/>`, 13
	}
	return "", 0
}
