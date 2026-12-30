package mcf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/apv022/mcf-go/expr"
)

// This file checks and compiles the figures of MCF 1.2-rc.1 (sections 28 to 30)
// in the stages of section 37.1. simulate.go computes with the result.

// Canonical limits of section 35. Those of expressions are in package expr.
const (
	maxFenceBytes      = 262_144
	maxBlocks          = 64
	maxParameters      = 24
	maxDefinitions     = 64
	maxDatasets        = 8
	maxObservations    = 24
	maxChoices         = 24
	maxDatasetColumns  = 32
	maxDatasetRows     = 10_000
	maxCSVBytes        = 4_194_304
	maxViews           = 8
	maxMarks           = 100
	maxTicks           = 100
	maxRepeatCopies    = 500
	maxViewCopies      = 2_000
	maxPoints          = 200
	maxFlowNodes       = 100
	maxFlowEdges       = 200
	maxTimelineEvents  = 200
	maxComponents      = 200
	maxTableColumns    = 12
	maxStates          = 24
	maxTimeSteps       = 20_000
	maxRunOperations   = 10_000_000
	maxSteps           = 50
	maxFeedbackCases   = 20
	maxVariables       = 8
	maxMatrixSide      = 20
	maxChecks          = 20
	maxObservedColumns = 12
)

// Figure is a figure that is ready to be computed and drawn. It is immutable
// and safe for concurrent use.
type Figure struct {
	source       *node
	id           string
	parameters   []*parameter
	names        *expr.Names
	time         expr.Variable
	model        *model
	definitions  []*readout // those without arguments
	observations []*readout
	views        []*view
	datasets     map[string]*expr.Dataset
	fromFile     []string // IDs of the datasets read from CSV files
	sound        bool     // no stage found a fault
}

type parameter struct {
	name     string
	kind     string // number, boolean or choice
	label    string
	unit     string
	value    float64 // 0 or 1 for a boolean
	minimum  float64
	maximum  float64
	step     float64
	choices  []float64
	variable expr.Variable
}

// nearest returns the settable value closest to v (section 28.2), the lower one
// of two that are equally near.
func (p *parameter) nearest(v float64) float64 {
	candidates := p.choices
	if p.kind == "number" {
		k := math.Floor((v - p.minimum) / p.step)
		candidates = []float64{p.value, p.maximum}
		for _, i := range []float64{k, k + 1} {
			if at := p.minimum + float64(i*p.step); i >= 0 && at < p.maximum {
				candidates = append(candidates, at)
			}
		}
	}
	best := math.NaN()
	for _, c := range candidates {
		if d, b := math.Abs(c-v), math.Abs(best-v); best != best || d < b || d == b && c < best {
			best = c
		}
	}
	return best
}

func (p *parameter) settable(v float64) bool {
	if p.kind != "number" {
		return p.accepts(v)
	}
	return p.accepts(v) && math.Abs(p.nearest(v)-v) <= 1e-9*(p.maximum-p.minimum)
}

// accepts reports whether v is in range or one of the choices.
func (p *parameter) accepts(v float64) bool {
	switch p.kind {
	case "number":
		return v >= p.minimum && v <= p.maximum
	case "choice":
		return slices.Contains(p.choices, v)
	}
	return v == 0 || v == 1
}

// parameterValue converts a JSON value to the form used here. It is false for a
// value of the wrong type.
func (p *parameter) parameterValue(value any) (float64, bool) {
	switch value := value.(type) {
	case bool:
		if value {
			return 1, p.kind == "boolean"
		}
		return 0, p.kind == "boolean"
	case float64:
		return value, p.kind != "boolean"
	}
	return 0, false
}

func (f *Figure) parameter(name string) *parameter {
	for _, p := range f.parameters {
		if p.name == name {
			return p
		}
	}
	return nil
}

type model struct {
	step       float64
	steps      int // N of section 30.1
	cursor     int
	continuous bool
	states     []*state
	stop       *expr.Expression
	label      string
	unit       string
}

type state struct {
	name     string
	label    string
	unit     string
	variable expr.Variable
	initial  *expr.Expression
	change   *expr.Expression // rate or next
}

// readout is a value with its label: an observation or a definition.
type readout struct {
	source     *node
	label      string // rich
	unit       string
	expression *expr.Expression
}

type view struct {
	source     *node
	kind       string
	marks      []*mark    // plot, diagram, space
	components []*mark    // circuit: value and closed
	columns    []*readout // table
	repeat     *repeat    // table
	x, y, z    axis       // plot, diagram, space
}

type axis struct {
	minimum, maximum float64
	log              bool
}

type repeat struct {
	source   *node
	index    string
	from, to *expr.Expression
}

// mark is a compiled mark or component. The expressions of a field are listed
// flat: a point has two or three, "points" two or three for each point, "domain"
// of a surface four.
type mark struct {
	source    *node
	kind      string
	repeat    *repeat
	when      *expr.Expression
	fields    map[string][]*expr.Expression
	variables []string // mark variables, after the repeat index
	sees      map[string]bool
	dataset   *expr.Dataset
}

// markField describes one field that holds expressions.
type markField struct {
	name  string
	shape string // value, point, points, or domain
	sees  bool   // sees the mark variables
}

var pointPair = []markField{{"from", "point", false}, {"to", "point", false}}

var planeMarks = map[string][]markField{
	"function":     {{"expression", "value", true}, {"domain", "point", false}},
	"parametric":   {{"x", "value", true}, {"y", "value", true}, {"domain", "point", false}},
	"area":         {{"expression", "value", true}, {"to", "value", true}, {"domain", "point", false}},
	"contour":      {{"expression", "value", true}},
	"vector_field": {{"x", "value", true}, {"y", "value", true}},
	"data":         {{"x", "value", true}, {"y", "value", true}},
	"trajectory":   {{"x", "value", false}, {"y", "value", false}},
	"point":        {{"x", "value", false}, {"y", "value", false}},
	"segment":      pointPair,
	"arrow":        pointPair,
	"line":         {{"x", "value", false}, {"y", "value", false}, {"through", "point", false}, {"slope", "value", false}},
	"polyline":     {{"points", "points", false}},
	"polygon":      {{"points", "points", false}},
	"circle":       {{"center", "point", false}, {"radius", "value", false}},
	"ellipse":      {{"center", "point", false}, {"rx", "value", false}, {"ry", "value", false}, {"rotation", "value", false}},
	"arc":          {{"center", "point", false}, {"radius", "value", false}, {"start", "value", false}, {"end", "value", false}},
	"rectangle":    pointPair,
	"angle":        {{"vertex", "point", false}, {"from", "point", false}, {"to", "point", false}},
	"text":         {{"at", "point", false}},
	"image":        pointPair,
}

var spaceMarks = map[string][]markField{
	"surface":    {{"expression", "value", true}, {"domain", "domain", false}},
	"curve":      {{"x", "value", true}, {"y", "value", true}, {"z", "value", true}, {"domain", "point", false}},
	"trajectory": {{"x", "value", false}, {"y", "value", false}, {"z", "value", false}},
	"point":      {{"x", "value", false}, {"y", "value", false}, {"z", "value", false}},
	"segment":    pointPair,
	"arrow":      pointPair,
	"polygon":    {{"points", "points", false}},
	"text":       {{"at", "point", false}},
}

var viewTypes = []string{"plot", "diagram", "space", "flow", "timeline", "circuit", "table"}

func marksOf(viewType string) map[string][]markField {
	switch viewType {
	case "plot", "diagram":
		return planeMarks
	case "space":
		return spaceMarks
	}
	return nil
}

// figureChecker carries one figure through the stages.
type figureChecker struct {
	f      *Figure
	n      *node
	report func(code string, at *node, format string, args ...any)
	faults int

	// file resolves a package path or asset:ID and, for a dataset, reads it. It is
	// nil when there is no package.
	file func(source *node, read bool) (data []byte, ok bool)

	// Hooks of stage 4, nil when there is no package. begin returns false when the
	// figure cannot be processed further; rich checks the links of rich text.
	begin func() bool
	rich  func(n *node)

	rows       map[string][][]*float64 // rows of CSV files that are already known
	work       *int                    // operations left, or nil
	unreported []fault                 // of definitions, found before their stage
	numeric    map[string]bool         // names that an observation can show
	broken     map[string]bool
}

type fault struct {
	code    string
	at      *node
	message string
}

const (
	figureInvalid    = "MCF_FIGURE_FIELDS_INVALID"
	modelInvalid     = "MCF_MODEL_INVALID"
	datasetInvalid   = "MCF_DATASET_INVALID"
	limitExceeded    = "MCF_FIGURE_LIMIT_EXCEEDED"
	figureUnresolved = "MCF_FIGURE_REFERENCE_UNRESOLVED"
	expressionFault  = "MCF_EXPRESSION_INVALID"
)

func (c *figureChecker) fail(code string, at *node, format string, args ...any) {
	c.faults++
	c.report(code, at, format, args...)
}

// NewFigure compiles a figure block for computing and drawing. The error joins
// everything that is wrong with it; a block of a package that Parse accepted has
// none, except when it was built with other limits.
func NewFigure(block *Block) (*Figure, error) {
	if block.Kind != BlockFigure {
		return nil, fmt.Errorf("mcf: a %s block is not a figure", block.Kind)
	}
	n, err := blockNode(block.Figure)
	if err != nil {
		return nil, fmt.Errorf("mcf: figure: %w", err)
	}
	var problems []error
	c := &figureChecker{n: n, rows: block.Datasets, report: func(code string, _ *node, format string, args ...any) {
		problems = append(problems, fmt.Errorf(code+": "+format, args...))
	}}
	f, _ := c.check()
	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}
	return f, nil
}

// blockNode decodes the source of a figure or steps block.
func blockNode(source json.RawMessage) (*node, error) {
	return nodeFromJSON(json.NewDecoder(bytes.NewReader(source)))
}

// ID returns the ID of the figure.
func (f *Figure) ID() string { return f.id }

// Features returns the feature names that a reader needs for the interactive
// figure (section 33.1), sorted.
func (f *Figure) Features() []string { return figureFeatures(f.source) }

func figureFeatures(n *node) []string {
	list := []string{"figure"}
	if n.has("model") {
		list = append(list, "figure.model")
	}
	if n.has("datasets") {
		list = append(list, "figure.data")
	}
	for _, v := range n.get("views").list() {
		list = append(list, "figure."+v.get("type").text())
	}
	slices.Sort(list)
	return slices.Compact(list)
}

// check runs stages 2 to 6. It returns nil when the shape is wrong, and
// otherwise a figure whose parameters and names can be used, even if a later
// stage found a fault.
func (c *figureChecker) check() (f *Figure, sound bool) {
	c.f = &Figure{source: c.n, id: c.n.get("id").text(), names: expr.NewNames(), datasets: map[string]*expr.Dataset{}}
	for _, stage := range []func(){c.types, c.shape} {
		if stage(); c.faults > 0 {
			return nil, false
		}
	}
	if c.begin != nil && !c.begin() {
		return nil, false
	}
	c.declare()
	for _, stage := range []func(){c.references, c.expressions, c.initial} {
		if stage(); c.faults > 0 {
			return c.f, false
		}
	}
	c.f.sound = true
	return c.f, true
}

// types is stage 2.
func (c *figureChecker) types() {
	for _, v := range c.n.get("views").list() {
		kind := v.get("type")
		if kind == nil || kind.kind != kindString { // a fault of shape
			continue
		}
		if !slices.Contains(viewTypes, kind.str) {
			c.fail("MCF_FIGURE_VIEW_UNSUPPORTED", kind, "view type %q is not defined", clip(kind.str))
			continue
		}
		known := marksOf(kind.str)
		if known == nil {
			continue
		}
		for _, m := range v.get("marks").list() {
			if kind := m.get("type"); kind != nil && kind.kind == kindString && known[kind.str] == nil {
				c.fail("MCF_FIGURE_VIEW_UNSUPPORTED", kind, "mark type %q is not defined for a %s", clip(kind.str), v.get("type").str)
			}
		}
	}
}

// number returns the value of a number node.
func (n *node) number() (float64, bool) {
	if n == nil || n.kind != kindNumber {
		return 0, false
	}
	return n.num, true
}

// limit reports a list that is too long.
func (c *figureChecker) limit(list *node, most int, what string) {
	if len(list.list()) > most {
		c.fail(limitExceeded, list, "%d %s are more than the limit of %d", len(list.items), what, most)
	}
}

// ordered reports two numbers that are not in increasing order.
func (c *figureChecker) ordered(code string, low, high *node, what string) {
	a, ok := low.number()
	b, also := high.number()
	if ok && also && a >= b {
		c.fail(code, high, "%s must end above its start", what)
	}
}

// shape is stage 3. Its rules skip values that have the wrong type, which the
// schema reports.
func (c *figureChecker) shape() {
	var found []violation
	schemaFor("1.2/figure.schema.json").check(c.n, "", figureInvalid, &found)
	for _, v := range found {
		if v.code == figureInvalid && strings.HasPrefix(v.message, "datasets: ") { // the list itself
			v.code = datasetInvalid
		}
		c.fail(v.code, &node{line: v.line, column: v.column}, "%s", v.message)
	}
	n := c.n
	c.limit(n.get("parameters"), maxParameters, "parameters")
	c.limit(n.get("definitions"), maxDefinitions, "definitions")
	c.limit(n.get("datasets"), maxDatasets, "datasets")
	c.limit(n.get("observations"), maxObservations, "observations")
	c.limit(n.get("views"), maxViews, "views")
	for _, p := range n.get("parameters").list() {
		c.parameterShape(p)
	}
	total := 0
	for _, d := range n.get("datasets").list() {
		columns := d.get("columns").list()
		c.limit(d.get("columns"), maxDatasetColumns, "dataset columns")
		rows := d.get("rows").list()
		total += len(rows)
		for _, row := range rows {
			if row.kind == kindList && len(row.items) != len(columns) {
				c.fail(datasetInvalid, row, "a row has %d entries, but there are %d columns", len(row.items), len(columns))
			}
		}
	}
	if total > maxDatasetRows {
		c.fail(limitExceeded, n.get("datasets"), "%d dataset rows are more than the limit of %d", total, maxDatasetRows)
	}
	if n.has("model") {
		timeRefused := slices.ContainsFunc(found, func(v violation) bool {
			return strings.HasPrefix(v.message, "model.time")
		})
		c.modelShape(n.get("model"), !timeRefused)
		for _, list := range []struct{ name, code string }{{"parameters", figureInvalid}, {"definitions", figureInvalid}, {"datasets", datasetInvalid}} {
			for _, item := range n.get(list.name).list() {
				if id := item.get("id"); id.text() == "t" {
					c.fail(list.code, id, "t is the time in a figure with a model and cannot be declared")
				}
			}
		}
	}
	if table := n.get("fallback").get("table"); table != nil {
		columns := len(table.get("columns").list())
		for _, row := range table.get("rows").list() {
			if row.kind == kindList && len(row.items) != columns {
				c.fail(figureInvalid, row, "a row has %d entries, but there are %d columns", len(row.items), columns)
			}
		}
	}
	for _, v := range n.get("views").list() {
		c.viewShape(v)
	}
}

func (c *figureChecker) parameterShape(p *node) {
	value := p.get("value")
	switch kind := p.get("type").text(); {
	case kind == "choice":
		choices := p.get("choices")
		c.limit(choices, maxChoices, "choices")
		seen := map[float64]bool{}
		for _, choice := range choices.list() {
			v := choice.get("value")
			if at, ok := v.number(); ok {
				if seen[at] {
					c.fail(figureInvalid, v, "the choice %v occurs more than once", at)
				}
				seen[at] = true
			}
		}
		if at, ok := value.number(); ok && len(seen) > 0 && !seen[at] {
			c.fail(figureInvalid, value, "%v is not one of the choices", at)
		}
	case !p.has("type") || kind == "number":
		low, ok := p.get("minimum").number()
		high, also := p.get("maximum").number()
		if !ok || !also {
			return
		}
		if low >= high {
			c.fail(figureInvalid, p.get("maximum"), "maximum must be above minimum")
			return
		}
		if at, ok := value.number(); ok && (at < low || at > high) {
			c.fail(figureInvalid, value, "%v is outside the range from %v to %v", at, low, high)
		}
		if step, ok := p.get("step").number(); ok && step > high-low {
			c.fail(figureInvalid, p.get("step"), "the step is larger than the range")
		}
	}
}

func (c *figureChecker) modelShape(m *node, timeSound bool) {
	c.limit(m.get("state"), maxStates, "states")
	for _, s := range m.get("state").list() {
		if id := s.get("id"); id.text() == "t" {
			c.fail(modelInvalid, id, "t is the time and cannot be the name of a state")
		}
	}
	end, ok := m.get("time").get("end").number()
	step, also := m.get("time").get("step").number()
	if !timeSound || !ok || !also || end <= 0 || step <= 0 {
		return
	}
	if cursor := m.get("time").get("cursor"); cursor != nil && cursor.num > end {
		c.fail(modelInvalid, cursor, "the cursor is after the end")
	}
	steps := math.Round(end / step)
	switch {
	case steps > maxTimeSteps:
		c.fail(limitExceeded, m.get("time"), "%v time steps are more than the limit of %d", steps, maxTimeSteps)
	case steps < 1 || math.Abs(float64(steps*step)-end) > 1e-9*end:
		c.fail(modelInvalid, m.get("time"), "end is not a whole number of steps")
	}
}

func (c *figureChecker) viewShape(v *node) {
	kind := v.get("type").text()
	for _, name := range []string{"x", "y", "z"} {
		c.ordered(figureInvalid, v.get(name).get("minimum"), v.get(name).get("maximum"), "the "+name+" axis")
		if extent := v.get("extent").get(name).list(); len(extent) == 2 {
			c.ordered(figureInvalid, extent[0], extent[1], "the "+name+" extent")
		}
	}
	c.limit(v.get("marks"), maxMarks, "marks")
	switch kind {
	case "plot":
		for _, name := range []string{"x", "y"} {
			axis := v.get(name)
			ticks := axis.get("ticks")
			c.limit(ticks, maxTicks, "ticks")
			spacing, ok := ticks.number()
			low, _ := axis.get("minimum").number()
			high, _ := axis.get("maximum").number()
			if ok && spacing > 0 && (high-low)/spacing > maxTicks {
				c.fail(limitExceeded, ticks, "a tick every %v gives more than %d ticks", spacing, maxTicks)
			}
		}
	case "flow":
		c.limit(v.get("nodes"), maxFlowNodes, "nodes")
		c.limit(v.get("edges"), maxFlowEdges, "edges")
	case "timeline":
		c.limit(v.get("events"), maxTimelineEvents, "events")
		for _, event := range v.get("events").list() {
			c.ordered(figureInvalid, event.get("range").get("from"), event.get("range").get("to"), "the range")
		}
	case "table":
		c.limit(v.get("columns"), maxTableColumns, "columns")
	case "circuit":
		c.limit(v.get("components"), maxComponents, "components")
		for _, part := range v.get("components").list() {
			from, to := part.get("from").list(), part.get("to").list()
			if len(from) == 2 && len(to) == 2 && (from[0].num != to[0].num) == (from[1].num != to[1].num) {
				c.fail(figureInvalid, part.get("to"), "the two ends must differ in exactly one coordinate")
			}
		}
	}
	if marksOf(kind) == nil {
		return
	}
	logarithmic := v.get("x").get("scale").text() == "log" || v.get("y").get("scale").text() == "log"
	for _, m := range v.get("marks").list() {
		kind := m.get("type").text()
		c.limit(m.get("points"), maxPoints, "points")
		switch kind {
		case "trajectory":
			if !c.n.has("model") {
				c.fail(figureInvalid, m, "a trajectory needs a model")
			}
		case "contour", "vector_field":
			if logarithmic {
				c.fail(figureInvalid, m, "a %s needs linear axes", strings.ReplaceAll(kind, "_", " "))
			}
			levels := m.get("levels").list()
			for i := 1; i < len(levels); i++ {
				if levels[i].num <= levels[i-1].num {
					c.fail(figureInvalid, levels[i], "the levels must increase")
					break
				}
			}
		case "point":
			for _, axis := range m.get("drag").list() {
				if !c.isNumberParameter(m.get(axis.text())) && axis.text() != "" {
					c.fail(figureInvalid, axis, "to drag along %s, that coordinate must be the name of a number parameter alone", clip(axis.str))
				}
			}
		}
	}
}

func (c *figureChecker) isNumberParameter(n *node) bool {
	for _, p := range c.n.get("parameters").list() {
		if p.get("id").text() != "" && p.get("id").str == n.text() {
			return !p.has("type") || p.get("type").text() == "number"
		}
	}
	return false
}

// declare builds the name table. Problems with definitions are kept for the
// stages that report them.
func (c *figureChecker) declare() {
	f, names := c.f, c.f.names
	c.numeric, c.broken = map[string]bool{}, map[string]bool{}
	for _, n := range c.n.get("parameters").list() {
		p := &parameter{
			name: n.get("id").str, kind: firstText(n.get("type").text(), "number"), label: n.get("label").text(), unit: n.get("unit").text(),
		}
		p.value, _ = n.get("value").number()
		p.minimum, _ = n.get("minimum").number()
		p.maximum, _ = n.get("maximum").number()
		var ok bool
		if p.step, ok = n.get("step").number(); !ok {
			p.step = (p.maximum - p.minimum) / 100
		}
		for _, choice := range n.get("choices").list() {
			p.choices = append(p.choices, choice.get("value").num)
		}
		typ := expr.Number
		if p.kind == "boolean" {
			typ = expr.Boolean
			if n.get("value").bool {
				p.value = 1
			}
		}
		variable, err := names.Declare(p.name, typ, false)
		if err != nil {
			continue // a repeated name, reported by references
		}
		p.variable = variable
		f.parameters = append(f.parameters, p)
		c.numeric[p.name] = typ == expr.Number
	}
	for _, n := range c.n.get("datasets").list() {
		d := &expr.Dataset{}
		for _, column := range n.get("columns").list() {
			d.Columns = append(d.Columns, column.str)
		}
		for _, row := range n.get("rows").list() {
			values := make([]float64, len(row.items))
			for i, entry := range row.items {
				if entry.kind == kindNull {
					values[i] = math.NaN()
				} else {
					values[i] = entry.num
				}
			}
			d.Rows = append(d.Rows, values)
		}
		if names.DeclareDataset(n.get("id").str, d) == nil {
			f.datasets[n.get("id").str] = d
		}
	}
	if m := c.n.get("model"); m != nil {
		f.time, _ = names.Declare("t", expr.Number, true)
		c.numeric["t"] = true
		time := m.get("time")
		f.model = &model{step: time.get("step").num, label: firstText(time.get("label").text(), "Time"), unit: time.get("unit").text()}
		f.model.steps = int(math.Round(time.get("end").num / f.model.step))
		if cursor, ok := time.get("cursor").number(); ok {
			f.model.cursor = int(math.Round(cursor / f.model.step))
		}
		for _, n := range m.get("state").list() {
			f.model.continuous = n.has("rate")
			s := &state{name: n.get("id").str, unit: n.get("unit").text()}
			s.label = firstText(n.get("label").text(), s.name)
			var err error
			if s.variable, err = names.Declare(s.name, expr.Number, true); err == nil {
				f.model.states = append(f.model.states, s)
				c.numeric[s.name] = true
			}
		}
	}
	for _, n := range c.n.get("definitions").list() {
		name, source := n.get("id").str, n.get("expression")
		var arguments []string
		for _, argument := range n.get("arguments").list() {
			arguments = append(arguments, argument.str)
		}
		err := names.Define(name, arguments, source.value())
		var problem *expr.Error
		switch {
		case errors.As(err, &problem):
			if !problem.Dependent {
				c.unreported = append(c.unreported, expressionProblem(source, problem))
			}
			c.broken[name] = names.DeclareBroken(name) == nil
		case err == nil && len(arguments) == 0:
			value, _ := names.Compile(name, expr.Options{})
			c.numeric[name] = value.Type() == expr.Number
			f.definitions = append(f.definitions, &readout{source: source, label: firstText(n.get("label").text(), name), unit: n.get("unit").text(), expression: value})
		}
	}
}

func expressionProblem(at *node, problem *expr.Error) fault {
	code, message := expressionFault, problem.Message
	if problem.Limit {
		code = limitExceeded
	} else if problem.Offset > 0 {
		message = fmt.Sprintf("%s (after %q)", message, clip(tail(at.str[:min(problem.Offset, len(at.str))])))
	}
	return fault{code, at, message}
}

// tail returns the last characters of a text that is quoted for orientation.
func tail(s string) string {
	runes := []rune(strings.ToValidUTF8(s, ""))
	return string(runes[max(0, len(runes)-24):])
}

// unique reports IDs that occur twice in the lists.
func (c *figureChecker) unique(what string, lists ...*node) map[string]bool {
	seen := map[string]bool{}
	for _, list := range lists {
		for _, item := range list.list() {
			id := item.get("id").text()
			if id == "" {
				continue
			}
			if seen[id] {
				c.fail("MCF_ID_DUPLICATE", item.get("id"), "%s %q occurs more than once", what, clip(id))
			}
			seen[id] = true
		}
	}
	return seen
}

// references is stage 4.
func (c *figureChecker) references() {
	n := c.n
	before := c.faults
	c.unique("the name", n.get("parameters"), n.get("definitions"), n.get("datasets"), n.get("model").get("state"))
	// While a name is repeated, no definition is read, so its kind is not known.
	unread := map[string]bool{}
	if c.faults > before {
		for _, d := range n.get("definitions").list() {
			unread[d.get("id").text()] = !d.has("arguments")
		}
	}
	c.unique("view ID", n.get("views"))
	if c.rich != nil {
		for _, text := range figureRichText(n) {
			c.rich(text)
		}
	}
	for _, observation := range n.get("observations").list() {
		if name := observation.text(); name != "" && !c.numeric[name] && !c.broken[name] && !unread[name] {
			c.fail(figureUnresolved, observation, "%q is not a numeric parameter, state or definition of the figure", clip(name))
		}
	}
	for _, v := range n.get("views").list() {
		c.unique("mark ID", v.get("marks"))
		c.unique("component ID", v.get("components"))
		c.unique("event ID", v.get("events"))
		nodes := c.unique("node ID", v.get("nodes"))
		for _, edge := range v.get("edges").list() {
			for _, end := range []*node{edge.get("from"), edge.get("to")} {
				if !nodes[end.text()] {
					c.fail(figureUnresolved, end, "there is no node %q", clip(end.text()))
				}
			}
		}
		for _, m := range v.get("marks").list() {
			if d := m.get("dataset"); d != nil && c.f.datasets[d.text()] == nil {
				c.fail(figureUnresolved, d, "there is no dataset %q", clip(d.text()))
			}
			if m.get("type").text() == "image" {
				c.open(m.get("source"), false)
			}
		}
	}
	if image := n.get("fallback").get("image"); image != nil {
		c.open(image, false)
	}
	total := 0
	for _, d := range n.get("datasets").list() {
		id, source := d.get("id").str, d.get("source")
		target := c.f.datasets[id]
		if source == nil || target == nil {
			total += len(d.get("rows").list())
			continue
		}
		c.f.fromFile = append(c.f.fromFile, id)
		if rows, ok := c.rows[id]; ok {
			for _, row := range rows {
				values := make([]float64, len(target.Columns))
				for i := range values {
					values[i] = math.NaN()
					if i < len(row) && row[i] != nil {
						values[i] = *row[i]
					}
				}
				target.Rows = append(target.Rows, values)
			}
		} else if data, ok := c.open(source, true); ok {
			if len(data) > maxCSVBytes {
				c.fail(limitExceeded, source, "the CSV file is larger than %d bytes", maxCSVBytes)
				continue
			}
			rows, problem := readCSV(data, target.Columns)
			if problem != "" {
				c.fail(datasetInvalid, source, "%s: %s", clip(source.str), problem)
				continue
			}
			target.Rows = rows
		}
		total += len(target.Rows)
	}
	if total > maxDatasetRows {
		c.fail(limitExceeded, n.get("datasets"), "%d dataset rows are more than the limit of %d", total, maxDatasetRows)
	}
}

func (c *figureChecker) open(source *node, read bool) ([]byte, bool) {
	if c.file == nil {
		if read {
			c.fail("MCF_FILE_MISSING", source, "the rows of %q are not known", clip(source.str))
		}
		return nil, false
	}
	data, ok := c.file(source, read)
	if !ok {
		c.faults++ // reported by file
	}
	return data, ok
}

// expression compiles one field, reporting what is wrong. It returns nil for a
// missing field and after a fault.
func (c *figureChecker) expression(n *node, want expr.Type, options expr.Options) *expr.Expression {
	if n == nil {
		return nil
	}
	x, problem := compileExpression(c.f.names, n, want, options)
	if problem != nil {
		if problem.message != "" {
			c.fail(problem.code, n, "%s", problem.message)
		} else {
			c.faults++ // follows from a fault that is reported
		}
	}
	return x
}

// compileExpression compiles the value of a node. A fault without a message
// follows from another one.
func compileExpression(names *expr.Names, n *node, want expr.Type, options expr.Options) (*expr.Expression, *fault) {
	x, err := names.Compile(n.value(), options)
	var problem *expr.Error
	if errors.As(err, &problem) {
		if problem.Dependent {
			return nil, &fault{}
		}
		found := expressionProblem(n, problem)
		return nil, &found
	}
	if x.Type() != want {
		return nil, &fault{expressionFault, n, fmt.Sprintf("a %s is needed here, not a %s", want, x.Type())}
	}
	return x, nil
}

// expressions is stage 5.
func (c *figureChecker) expressions() {
	for _, problem := range c.unreported {
		c.fail(problem.code, problem.at, "%s", problem.message)
	}
	f := c.f
	if m := c.n.get("model"); m != nil {
		for i, n := range m.get("state").list() {
			s := f.model.states[i]
			s.initial = c.expression(n.get("initial"), expr.Number, expr.Options{Static: true})
			change := n.get("rate")
			if change == nil {
				change = n.get("next")
			}
			s.change = c.expression(change, expr.Number, expr.Options{})
		}
		f.model.stop = c.expression(m.get("stop"), expr.Boolean, expr.Options{})
	}
	for _, n := range c.n.get("observations").list() {
		if n.kind == kindString {
			f.observations = append(f.observations, c.named(n))
			continue
		}
		f.observations = append(f.observations, &readout{source: n.get("expression"), label: n.get("label").text(), unit: n.get("unit").text(), expression: c.expression(n.get("expression"), expr.Number, expr.Options{})})
	}
	for _, n := range c.n.get("views").list() {
		v := &view{source: n, kind: n.get("type").str}
		f.views = append(f.views, v)
		read := func(target *axis, name string) {
			if extent := n.get("extent").get(name).list(); len(extent) == 2 {
				target.minimum, target.maximum = extent[0].num, extent[1].num
			} else if a := n.get(name); a != nil {
				target.minimum, target.maximum, target.log = a.get("minimum").num, a.get("maximum").num, a.get("scale").text() == "log"
			}
		}
		read(&v.x, "x")
		read(&v.y, "y")
		read(&v.z, "z")
		for _, m := range n.get("marks").list() {
			v.marks = append(v.marks, c.mark(m, v.kind))
		}
		for _, part := range n.get("components").list() {
			m := &mark{source: part, kind: part.get("type").str, fields: map[string][]*expr.Expression{}}
			if value := part.get("value"); value != nil {
				m.fields["value"] = []*expr.Expression{c.expression(value, expr.Number, expr.Options{})}
			}
			if closed := part.get("closed"); closed != nil {
				m.fields["closed"] = []*expr.Expression{c.expression(closed, expr.Boolean, expr.Options{})}
			}
			v.components = append(v.components, m)
		}
		if v.kind == "table" {
			v.repeat = c.repeat(n.get("repeat"))
			for _, column := range n.get("columns").list() {
				v.columns = append(v.columns, &readout{
					source: column.get("expression"), label: column.get("label").text(), unit: column.get("unit").text(),
					expression: c.expression(column.get("expression"), expr.Number, expr.Options{Locals: []string{v.repeat.index}}),
				})
			}
		}
	}
}

// named resolves an observation that is only a name.
func (c *figureChecker) named(n *node) *readout {
	r := &readout{source: n, label: n.str, expression: c.expression(n, expr.Number, expr.Options{})}
	if p := c.f.parameter(n.str); p != nil {
		r.label, r.unit = p.label, p.unit
	}
	if c.f.model != nil {
		if n.str == "t" {
			r.label, r.unit = c.f.model.label, c.f.model.unit
		}
		for _, s := range c.f.model.states {
			if s.name == n.str {
				r.label, r.unit = s.label, s.unit
			}
		}
	}
	for _, d := range c.n.get("definitions").list() {
		if d.get("id").str == n.str {
			r.label, r.unit = firstText(d.get("label").text(), n.str), d.get("unit").text()
		}
	}
	return r
}

func (c *figureChecker) repeat(n *node) *repeat {
	if n == nil {
		return nil
	}
	return &repeat{
		source: n, index: n.get("index").str,
		from: c.expression(n.get("from"), expr.Number, expr.Options{}),
		to:   c.expression(n.get("to"), expr.Number, expr.Options{}),
	}
}

func (c *figureChecker) mark(n *node, viewType string) *mark {
	m := &mark{source: n, kind: n.get("type").str, repeat: c.repeat(n.get("repeat")), fields: map[string][]*expr.Expression{}, sees: map[string]bool{}}
	var plain expr.Options
	if m.repeat != nil {
		plain.Locals = []string{m.repeat.index}
	}
	switch m.kind {
	case "function", "area", "parametric", "curve":
		m.variables = []string{firstText(n.get("variable").text(), "x")}
	case "contour", "vector_field", "surface":
		m.variables = []string{"x", "y"}
	case "data":
		m.dataset = c.f.datasets[n.get("dataset").str]
		m.variables = m.dataset.Columns
	}
	inner := expr.Options{Locals: slices.Concat(plain.Locals, m.variables)}
	m.when = c.expression(n.get("when"), expr.Boolean, plain)
	if value := n.get("value"); value != nil {
		m.fields["value"] = []*expr.Expression{c.expression(value, expr.Number, plain)}
	}
	for _, field := range marksOf(viewType)[m.kind] {
		source := n.get(field.name)
		if source == nil {
			continue
		}
		options := plain
		if field.sees {
			options, m.sees[field.name] = inner, true
		}
		var list []*node
		switch field.shape {
		case "value":
			list = []*node{source}
		case "point":
			list = source.items
		case "points":
			for _, point := range source.items {
				list = append(list, point.items...)
			}
		case "domain":
			list = slices.Concat(source.get("x").list(), source.get("y").list())
		}
		for _, item := range list {
			m.fields[field.name] = append(m.fields[field.name], c.expression(item, expr.Number, options))
		}
	}
	return m
}

// initial is stage 6: the evaluation with the authored values.
func (c *figureChecker) initial() {
	budget := math.MaxInt
	if c.work != nil {
		budget = *c.work
	}
	s := c.f.newScene(budget)
	defer func() {
		if c.work != nil {
			*c.work -= s.e.Operations
		}
	}()
	s.reset(nil)
	if s.run != nil {
		switch {
		case s.run.limited:
			c.fail(limitExceeded, c.n.get("model"), "the run needs more than the permitted work: %s", s.run.problem)
			return
		case s.run.Points == nil:
			c.fail(modelInvalid, c.n.get("model").get("state"), "a state is undefined at the start")
			return
		}
	}
	s.e.LimitReached = false
	check := func(at *node) {
		if s.e.LimitReached {
			c.fail(limitExceeded, at, "the expression needs more than %d operations or %d terms", expr.MaxOperations, expr.MaxTerms)
			s.e.LimitReached = false
		}
	}
	for _, list := range [][]*readout{c.f.definitions, c.f.observations} {
		for _, r := range list {
			s.e.Number(r.expression)
			check(r.source)
		}
	}
	copies := func(r *repeat) int {
		_, _, count := s.span(r)
		check(r.source)
		if count > maxRepeatCopies {
			c.fail(limitExceeded, r.source, "%d copies are more than the limit of %d", count, maxRepeatCopies)
		}
		return count
	}
	for _, v := range c.f.views {
		total := 0
		for _, m := range v.marks {
			if m.repeat == nil {
				total++
			} else {
				total += copies(m.repeat)
			}
		}
		if v.repeat != nil {
			copies(v.repeat)
		}
		if total > maxViewCopies && c.faults == 0 {
			c.fail(limitExceeded, v.source.get("marks"), "%d marks in one view are more than the limit of %d", total, maxViewCopies)
		}
		if s.e.Operations > budget {
			break
		}
	}
	if s.e.Operations > budget {
		c.fail("MCF_SECURITY_POLICY_REJECTED", c.n, "evaluating the figures of this package needs too much work")
	}
}

// figureRichText lists the rich values of a figure, some of which may be nil or
// numbers. Label text and plain text are not among them.
func figureRichText(n *node) []*node {
	fallback := n.get("fallback")
	list := []*node{n.get("title"), n.get("caption"), fallback.get("text"), n.get("model").get("time").get("label")}
	list = append(list, fallback.get("table").get("columns").list()...)
	for _, row := range fallback.get("table").get("rows").list() {
		list = append(list, row.list()...)
	}
	for _, item := range slices.Concat(n.get("parameters").list(), n.get("definitions").list(), n.get("observations").list(), n.get("model").get("state").list()) {
		list = append(list, item.get("label"))
		for _, choice := range item.get("choices").list() {
			list = append(list, choice.get("label"))
		}
	}
	for _, v := range n.get("views").list() {
		list = append(list, v.get("title"))
		for _, column := range v.get("columns").list() {
			list = append(list, column.get("label"))
		}
		for _, item := range slices.Concat(v.get("marks").list(), v.get("nodes").list(), v.get("events").list(), v.get("components").list()) {
			list = append(list, item.get("detail"))
		}
	}
	return list
}

// figure checks one figure fence. It returns nil when the block cannot be part
// of the model.
func (p *parser) figure(b block, scope *lessonScope) *Block {
	n := p.blockSource(b, scope, "MCF_FIGURE_YAML_INVALID")
	if n == nil {
		scope.figuresUnknown = true
		return nil
	}
	return p.figureBlock(n, scope)
}

func (p *parser) figureBlock(n *node, scope *lessonScope) *Block {
	id := n.get("id").text()
	if id == "" { // nothing can be said about references to it
		scope.figuresUnknown = true
	}
	c := p.figureChecker(n, scope.file, id)
	c.begin = func() bool {
		p.uniqueBlockID(n, scope)
		return !p.extensions(n, scope.file, id)
	}
	c.rich = func(n *node) {
		before := p.errors
		if p.richText(n, scope.file, id); p.errors > before {
			c.faults++
		}
	}
	f, _ := c.check()
	if id != "" {
		scope.blockIDs[id] = true
		scope.figures[id] = f
	}
	if f == nil {
		return nil
	}
	result := &Block{Kind: BlockFigure, ID: id, Figure: n.json()}
	for _, name := range f.fromFile {
		if result.Datasets == nil {
			result.Datasets = map[string][][]*float64{}
		}
		rows := make([][]*float64, len(f.datasets[name].Rows))
		for i, row := range f.datasets[name].Rows {
			rows[i] = make([]*float64, len(row))
			for j := range row {
				if row[j] == row[j] {
					rows[i][j] = &row[j]
				}
			}
		}
		result.Datasets[name] = rows
	}
	return result
}

// figureChecker returns a checker that reports through the parser and reads
// the package's files.
func (p *parser) figureChecker(n *node, file, id string) *figureChecker {
	return &figureChecker{
		n: n, work: &p.work,
		report: func(code string, at *node, format string, args ...any) {
			p.report(code, file, at, id, format, args...)
		},
		file: func(source *node, read bool) ([]byte, bool) {
			target, ok := p.figureFile(source, file, id)
			if !ok || !read {
				return nil, ok
			}
			data, err := p.files.read(target, maxCSVBytes+1)
			if errors.Is(err, errTooLarge) {
				return make([]byte, maxCSVBytes+1), true // reported by the caller
			}
			if err != nil {
				p.fail(err)
				return nil, false
			}
			return data, true
		},
	}
}

// figureFile resolves a package path or asset:ID in a figure field.
func (p *parser) figureFile(source *node, file, id string) (string, bool) {
	if name, ok := strings.CutPrefix(source.str, "asset:"); ok {
		if !p.assets[name] {
			p.report("MCF_ASSET_REFERENCE_UNRESOLVED", file, source, id, "no asset with the ID %q is declared", clip(name))
			return "", false
		}
		return p.assetFiles[name], p.assetFiles[name] != ""
	}
	return p.resolve(".", source, file, false)
}

// blockSource reads the YAML of a figure or steps fence (stage 1).
func (p *parser) blockSource(b block, scope *lessonScope, code string) *node {
	if len(b.text) > maxFenceBytes {
		p.reportAt(limitExceeded, scope.file, b.line-1, 0, "", "the block is larger than %d bytes", maxFenceBytes)
		return nil
	}
	return p.yaml(b.text, b.line, code, scope.file)
}

// uniqueBlockID reports an ID that another figure or steps block has.
func (p *parser) uniqueBlockID(n *node, scope *lessonScope) {
	id := n.get("id").text()
	if scope.blockIDs[id] {
		p.report("MCF_ID_DUPLICATE", scope.file, n.get("id"), id, "the ID %q is already used by a figure or worked example of this lesson", clip(id))
	}
	scope.blockIDs[id] = true
}

// blockPlaceholder is the content line that stands for a figure or worked
// example.
func blockPlaceholder(kind, id string) string {
	return `<div data-mcf-` + kind + `="` + id + `"></div>`
}

// json encodes a value with its fields in source order.
func (n *node) json() json.RawMessage {
	var out bytes.Buffer
	n.writeJSON(&out)
	return out.Bytes()
}

func (n *node) writeJSON(out *bytes.Buffer) {
	switch n.kind {
	case kindList:
		out.WriteByte('[')
		for i, item := range n.items {
			if i > 0 {
				out.WriteByte(',')
			}
			item.writeJSON(out)
		}
		out.WriteByte(']')
	case kindMap:
		out.WriteByte('{')
		for i, item := range n.items {
			if i > 0 {
				out.WriteByte(',')
			}
			name, _ := json.Marshal(n.keys[i].name)
			out.Write(name)
			out.WriteByte(':')
			item.writeJSON(out)
		}
		out.WriteByte('}')
	default:
		data, err := json.Marshal(n.value())
		if err != nil { // not finite, which no node holds
			data = []byte("null")
		}
		out.Write(data)
	}
}
