package mcf

import (
	"fmt"
	"math"

	"github.com/apv022/mcf-go/expr"
)

// Statuses of a Run.
const (
	RunComplete  = "complete"
	RunStopped   = "stopped"
	RunUndefined = "undefined"

	// RunLimit marks a run that needs more than the canonical work and is
	// therefore not shown. It has no points.
	RunLimit = "limit"
)

// Run is a finished simulation (MCF 1.2-rc.1 section 30).
type Run struct {
	Status string   `json:"status"`
	States []string `json:"states"`

	// Points has [t, state...] for each point of the run, in the order of States.
	Points [][]float64 `json:"points"`

	limited bool // a limit was reached somewhere
	problem string
}

// Simulate computes the run of a figure with a model. Values are those of
// parameters, float64 or bool; the others have their authored value. It returns
// nil for a figure without a model.
func (f *Figure) Simulate(values map[string]any) (*Run, error) {
	numbers, err := f.parameterValues(values)
	if err != nil {
		return nil, err
	}
	s := f.newScene(math.MaxInt)
	s.reset(numbers)
	return s.run, nil
}

// parameterValues checks values given from outside.
func (f *Figure) parameterValues(values map[string]any) (map[string]float64, error) {
	numbers := map[string]float64{}
	for _, name := range sortedKeys(values) {
		p := f.parameter(name)
		if p == nil {
			return nil, fmt.Errorf("the figure %s has no parameter %q", f.id, clip(name))
		}
		value, ok := p.parameterValue(values[name])
		if !ok {
			return nil, fmt.Errorf("the value of the parameter %s must be a %s", name, map[bool]string{true: "boolean", false: "number"}[p.kind == "boolean"])
		}
		if !p.accepts(value) {
			return nil, fmt.Errorf("the parameter %s cannot have the value %v", name, value)
		}
		numbers[name] = value
	}
	return numbers, nil
}

// scene is a figure with values: the parameters, the run they give, and the
// point of the run where the time cursor stands.
type scene struct {
	f      *Figure
	e      *expr.Evaluator
	budget int // operations that may be spent altogether
	run    *Run
	cursor int // -1 when the run has no points
}

func (f *Figure) newScene(budget int) *scene {
	return &scene{f: f, e: f.names.Evaluator(), budget: budget}
}

// reset sets the parameters, computes the run and places the cursor where the
// author wants it.
func (s *scene) reset(values map[string]float64) {
	for _, p := range s.f.parameters {
		value, ok := values[p.name]
		if !ok {
			value = p.value
		}
		s.e.Set(p.variable, value)
	}
	if s.f.model != nil {
		s.run = s.simulate()
		s.place(s.f.model.cursor)
	}
}

// place moves the time cursor, at most to the last point.
func (s *scene) place(n int) {
	if s.run == nil {
		return
	}
	s.cursor = min(n, len(s.run.Points)-1)
	s.at(s.cursor)
}

// at gives time and states the values of one point without moving the cursor.
func (s *scene) at(n int) {
	m := s.f.model
	if n < 0 {
		s.e.Set(s.f.time, math.NaN())
		for _, state := range m.states {
			s.e.Set(state.variable, math.NaN())
		}
		return
	}
	s.e.Set(s.f.time, s.run.Points[n][0])
	for i, state := range m.states {
		s.e.Set(state.variable, s.run.Points[n][i+1])
	}
}

// simulate computes a run in exactly the form of section 30.2. Products are
// converted to float64 before they are added, which forbids the compiler to
// fuse the two operations.
func (s *scene) simulate() *Run {
	m, e := s.f.model, s.e
	run := &Run{Status: RunComplete}
	for _, state := range m.states {
		run.States = append(run.States, state.name)
	}
	size := len(m.states)
	start, limitBefore := e.Operations, e.LimitReached
	e.LimitReached = false
	exceeded := false
	number := func(x *expr.Expression) float64 {
		if e.Operations-start > maxRunOperations || e.Operations > s.budget {
			exceeded = true
			return math.NaN()
		}
		return e.Number(x)
	}
	set := func(t float64, y []float64) {
		e.Set(s.f.time, t)
		for i, state := range m.states {
			e.Set(state.variable, y[i])
		}
	}
	defined := func(y []float64) bool {
		for _, v := range y {
			if v-v != 0 {
				return false
			}
		}
		return true
	}
	// change evaluates every rate or next. It is false when one is undefined.
	change := func(t float64, y, out []float64) bool {
		if !defined(y) {
			return false
		}
		set(t, y)
		for i, state := range m.states {
			if out[i] = number(state.change); out[i] != out[i] {
				return false
			}
		}
		return true
	}
	y := make([]float64, size)
	for i, state := range m.states {
		y[i] = number(state.initial)
	}
	stage := make([]float64, size)
	k := [4][]float64{make([]float64, size), make([]float64, size), make([]float64, size), make([]float64, size)}
	h := m.step
	for n := 0; ; n++ {
		t := float64(n) * h
		if !defined(y) {
			run.Status = RunUndefined
			break
		}
		point := make([]float64, size+1)
		point[0] = t
		copy(point[1:], y)
		run.Points = append(run.Points, point)
		if m.stop != nil {
			set(t, y)
			if number(m.stop) == 1 {
				run.Status = RunStopped
				break
			}
		}
		if n == m.steps || exceeded {
			break
		}
		next := make([]float64, size)
		ok := change(t, y, k[0])
		if !m.continuous {
			copy(next, k[0])
		} else {
			half := h / 2
			for i := range stage {
				stage[i] = y[i] + float64(half*k[0][i])
			}
			ok = ok && change(t+half, stage, k[1])
			for i := range stage {
				stage[i] = y[i] + float64(half*k[1][i])
			}
			ok = ok && change(t+half, stage, k[2])
			for i := range stage {
				stage[i] = y[i] + float64(h*k[2][i])
			}
			ok = ok && change(t+h, stage, k[3])
			for i := range next {
				sum := k[0][i] + float64(2*k[1][i])
				sum += float64(2 * k[2][i])
				sum += k[3][i]
				next[i] = y[i] + float64(h/6*sum)
			}
		}
		if !ok {
			next[0] = math.NaN()
		}
		y = next
	}
	switch {
	case exceeded || e.Operations-start > maxRunOperations:
		run.Status, run.Points, run.limited = RunLimit, nil, true
		run.problem = fmt.Sprintf("more than %d operations", maxRunOperations)
	case e.LimitReached:
		run.limited = true
		run.problem = fmt.Sprintf("an expression has more than %d operations or %d terms", expr.MaxOperations, expr.MaxTerms)
	}
	e.LimitReached = limitBefore || run.limited
	return run
}

// span evaluates the range of a repeat. The count is 0 when the bounds are not
// integers of at most 2^53 in magnitude, which is where every number is an
// integer and adding 1 may change nothing.
func (s *scene) span(r *repeat) (from, to float64, count int) {
	from, to = s.e.Number(r.from), s.e.Number(r.to)
	const largest = 1 << 53
	if from != math.Trunc(from) || to != math.Trunc(to) || math.Abs(from) > largest || math.Abs(to) > largest || to < from { // also when undefined
		return 0, 0, 0
	}
	return from, to, int(min(to-from+1, math.MaxInt32))
}

// indexes returns the values of the repeat index that are drawn. A range over
// the limit draws nothing.
func (s *scene) indexes(r *repeat) []float64 {
	from, _, count := s.span(r)
	if count > maxRepeatCopies {
		s.e.LimitReached = true
		return nil
	}
	list := make([]float64, count)
	for i := range list {
		list[i] = from + float64(i)
	}
	return list
}

// markCopy is one copy of a mark that exists.
type markCopy struct {
	s     *scene
	m     *mark
	index []float64 // the repeat index, if there is one
}

// copies returns the copies of a mark whose "when" is true.
func (s *scene) copies(m *mark) []markCopy {
	list := []markCopy{{s, m, nil}}
	if m.repeat != nil {
		list = list[:0]
		for _, index := range s.indexes(m.repeat) {
			list = append(list, markCopy{s, m, []float64{index}})
		}
	}
	if m.when == nil {
		return list
	}
	kept := list[:0]
	for _, c := range list {
		if s.e.Boolean(m.when, c.index...) {
			kept = append(kept, c)
		}
	}
	return kept
}

// values evaluates a field. Variables are the values of the mark variables for
// a field that sees them. A missing field gives nil.
func (c markCopy) values(field string, variables ...float64) []float64 {
	list := c.m.fields[field]
	if list == nil {
		return nil
	}
	locals := c.index
	if c.m.sees[field] {
		locals = append(append(make([]float64, 0, len(c.index)+len(variables)), c.index...), variables...)
	}
	out := make([]float64, len(list))
	for i, x := range list {
		if out[i] = math.NaN(); c.s.e.Operations <= c.s.budget {
			out[i] = c.s.e.Number(x, locals...)
		}
	}
	return out
}

// value evaluates a field with one expression. A missing field gives the
// fallback.
func (c markCopy) value(field string, fallback float64, variables ...float64) float64 {
	if values := c.values(field, variables...); values != nil {
		return values[0]
	}
	return fallback
}

// rows evaluates fields for every row of the dataset of a data mark, or for every
// point of the run up to the cursor for a trajectory.
func (c markCopy) rows(fields ...string) [][]float64 {
	var out [][]float64
	add := func(variables ...float64) {
		row := make([]float64, len(fields))
		for i, field := range fields {
			row[i] = c.value(field, math.NaN(), variables...)
		}
		out = append(out, row)
	}
	switch c.m.kind {
	case "data":
		for _, row := range c.m.dataset.Rows {
			add(row...)
		}
	case "trajectory":
		for n := 0; n <= c.s.cursor && n < len(c.s.run.Points); n++ {
			c.s.at(n)
			add()
		}
		c.s.at(c.s.cursor)
	}
	return out
}
