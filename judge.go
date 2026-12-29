package mcf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/apv022/mcf-go/expr"
)

// Statuses of a Judgement.
const (
	StatusCorrect    = "correct"
	StatusPartial    = "partial"
	StatusIncorrect  = "incorrect"
	StatusComplete   = "complete"
	StatusIncomplete = "incomplete"
	StatusUnanswered = "unanswered"
	StatusInvalid    = "invalid"
	StatusPending    = "pending"
	StatusUngraded   = "ungraded"
)

// Judgement is the result of evaluating a response as MCF 1.2-rc.1 section 32.2
// defines it.
type Judgement struct {
	Status string `json:"status"`

	// Fraction is the earned share from 0 to 1 for automatic evaluation, and nil
	// for every other mode and for an invalid response.
	Fraction *float64 `json:"fraction"`

	// Feedback lists the authored feedback that belongs to the response, as rich
	// content.
	Feedback []string `json:"feedback"`

	// Problem tells the learner what is wrong with an invalid response, which
	// must not be counted as an attempt.
	Problem string `json:"problem,omitempty"`
}

// Judge evaluates a response in the form of MCF 1.2-rc.1 section 32.1, for every
// question type:
//
//	multiple_choice   "option-id"
//	multiple_select   ["option-id", ...]
//	true_false        true
//	numeric           12.5, or {"value": 12.5, "unit": "m/s"}
//	short_answer, essay, open_response, code   "text"
//	matching          {"premise-id": "response-id", ...}
//	ordering          ["item-id", ...]
//	expression        "2x + 1"
//	matrix            [[1, "1/2"], [0, null]]
//	manipulative      {"parameter": 3, "other": true}
//	observation       [{"column-id": 1.5, "other": "text"}, ...]
//
// Null or nothing is unanswered. Everything else is invalid. [Evaluate] is more
// lenient about what a person types. A manipulative question needs its figure:
// Parse provides it, and otherwise see [Lesson.LinkFigures].
func Judge(q *Question, response json.RawMessage) Judgement {
	j := judge(q, response)
	out := Judgement{Status: j.status, Feedback: []string{}, Problem: j.problem}
	switch j.status {
	case StatusCorrect, StatusPartial, StatusIncorrect, StatusUnanswered:
		out.Fraction = &j.fraction
	}
	for _, feedback := range j.feedback {
		out.Feedback = append(out.Feedback, feedback.Text)
	}
	return out
}

type judgement struct {
	status   string
	fraction float64
	feedback []Feedback
	problem  string
}

func (j *judgement) addFeedback(kind, id, text string) {
	if text != "" {
		j.feedback = append(j.feedback, Feedback{kind, id, text})
	}
}

// score sets the outcome of automatic evaluation.
func (j *judgement) score(fraction float64) {
	j.fraction = fraction
	switch {
	case fraction >= 1:
		j.status = StatusCorrect
	case fraction <= 0:
		j.status = StatusIncorrect
	default:
		j.status = StatusPartial
	}
}

func (j *judgement) exact(correct bool) { j.score(map[bool]float64{true: 1}[correct]) }

func invalidResponse(format string, args ...any) judgement {
	return judgement{status: StatusInvalid, problem: fmt.Sprintf(format, args...)}
}

func blankText(s string) bool { return strings.TrimFunc(s, unicode.IsSpace) == "" }

func judge(q *Question, response json.RawMessage) judgement {
	var value any
	if len(bytes.TrimSpace(response)) > 0 && json.Unmarshal(response, &value) != nil {
		return invalidResponse("the response is not valid JSON")
	}
	unanswered := judgement{status: StatusUnanswered}
	if value == nil {
		return unanswered
	}
	j := judgement{}
	switch q.Type {
	case "multiple_choice":
		id, ok := value.(string)
		at := slices.IndexFunc(q.Options, func(o Option) bool { return o.ID == id })
		if !ok || at < 0 {
			return invalidResponse("the response must be the ID of an option")
		}
		option := q.Options[at]
		if option.Weight != nil {
			j.score(*option.Weight)
		} else {
			j.exact(id == q.Answer)
		}
		j.addFeedback("option", id, option.Feedback)

	case "multiple_select":
		var known []string
		for _, option := range q.Options {
			known = append(known, option.ID)
		}
		ids, problem := distinctIDs(value, known)
		if problem != "" {
			return invalidResponse("%s", problem)
		}
		if len(ids) == 0 {
			return unanswered
		}
		answer := setOf(stringList(q.Answer))
		right, wrong := 0, 0
		for _, option := range q.Options {
			if !slices.Contains(ids, option.ID) {
				continue
			}
			j.addFeedback("option", option.ID, option.Feedback)
			if answer[option.ID] {
				right++
			} else {
				wrong++
			}
		}
		if q.Scoring != "partial" {
			j.exact(wrong == 0 && right == len(answer))
			break
		}
		share := float64(right) / float64(len(answer))
		if others := len(q.Options) - len(answer); others > 0 {
			share -= float64(wrong) / float64(others)
		}
		j.score(max(0, share))

	case "true_false":
		answer, ok := value.(bool)
		if !ok {
			return invalidResponse("the response must be true or false")
		}
		j.exact(answer == q.Answer)

	case "numeric":
		number, unit := value, ""
		if fields, ok := value.(map[string]any); ok {
			number = fields["value"]
			for name, field := range fields {
				text, isText := field.(string)
				if name != "value" && (name != "unit" || !isText) {
					return invalidResponse("the response must be a number, or an object with a value and a unit")
				}
				if name == "unit" {
					unit = text
				}
			}
		}
		v, ok := number.(float64)
		if !ok {
			return invalidResponse("the response must be a number")
		}
		j.exact(q.unitFits(unit) && withinTolerance(v, q.Answer, q.Tolerance))
		if j.status != StatusCorrect && q.unitFits(unit) {
			j.addCase(q, func(c *FeedbackCase, tolerance any) bool { return withinTolerance(v, c.Answer, tolerance) })
		}

	case "matching":
		fields, ok := value.(map[string]any)
		if !ok {
			return invalidResponse("the response must be an object from premise IDs to response IDs")
		}
		if len(fields) == 0 {
			return unanswered
		}
		chosen, used := map[string]string{}, map[string]bool{}
		for _, premise := range sortedKeys(fields) {
			id, ok := fields[premise].(string)
			switch {
			case !ok || !hasItem(q.Premises, premise) || !hasItem(q.Responses, id):
				return invalidResponse("the response names something that is not a premise or a response")
			case used[id] && (q.ReuseResponses == nil || !*q.ReuseResponses):
				return invalidResponse("the response %q is used twice", id)
			}
			chosen[premise], used[id] = id, true
		}
		right, answer := 0, stringMap(q.Answer)
		for _, premise := range q.Premises {
			id, ok := chosen[premise.ID]
			if !ok {
				continue
			}
			if answer[premise.ID] == id {
				right++
			}
			for _, item := range q.Responses {
				if item.ID == id {
					j.addFeedback("response", id, item.Feedback)
				}
			}
		}
		j.parts(q, right, len(q.Premises))

	case "ordering":
		var known []string
		for _, item := range q.Items {
			known = append(known, item.ID)
		}
		ids, problem := distinctIDs(value, known)
		if problem != "" {
			return invalidResponse("%s", problem)
		}
		if len(ids) == 0 {
			return unanswered
		}
		right := 0
		for i, id := range stringList(q.Answer) {
			if i < len(ids) && ids[i] == id {
				right++
			}
		}
		j.parts(q, right, len(q.Items))

	case "short_answer", "essay", "open_response", "code", "expression":
		text, ok := value.(string)
		if !ok {
			return invalidResponse("the response must be a string")
		}
		if blankText(text) {
			return unanswered
		}
		switch q.Type {
		case "short_answer":
			accepted := slices.Clone(q.Answers)
			if answer, ok := q.Answer.(string); ok {
				accepted = append(accepted, answer)
			}
			given := q.normalize(text)
			j.exact(slices.ContainsFunc(accepted, func(s string) bool { return q.normalize(s) == given }))
			if j.status != StatusCorrect {
				j.addCase(q, func(c *FeedbackCase, _ any) bool {
					answer, _ := c.Answer.(string)
					return q.normalize(answer) == given
				})
			}
		case "expression":
			return judgeComputed(q, text)
		case "code":
			j.finish(q, strings.TrimRightFunc(text, unicode.IsSpace) != strings.TrimRightFunc(q.Starter, unicode.IsSpace))
		default:
			var counts Evaluation
			counts.countText(q, text)
			j.finish(q, counts.Complete)
		}

	case "matrix", "manipulative":
		return judgeComputed(q, value)

	case "observation":
		return judgeObservation(q, value)

	default:
		return invalidResponse("the question type %q is not supported", q.Type)
	}
	return j
}

// finish sets the outcome of the modes that do not judge correctness.
func (j *judgement) finish(q *Question, complete bool) {
	switch q.mode() {
	case EvaluationManual:
		j.status = StatusPending
	case EvaluationUngraded:
		j.status = StatusUngraded
	default:
		j.status = StatusIncomplete
		if complete {
			j.status = StatusComplete
		}
	}
}

func (j *judgement) parts(q *Question, right, total int) {
	if q.Scoring == "partial" {
		j.score(float64(right) / float64(total))
	} else {
		j.exact(right == total)
	}
}

// addCase adds the feedback of the first matching feedback case.
func (j *judgement) addCase(q *Question, matches func(c *FeedbackCase, tolerance any) bool) {
	for i := range q.FeedbackCases {
		c := &q.FeedbackCases[i]
		tolerance := c.Tolerance
		if tolerance == nil {
			tolerance = q.Tolerance
		}
		if matches(c, tolerance) {
			j.addFeedback("case", strconv.Itoa(i), c.Feedback)
			return
		}
	}
}

func hasItem(items []Item, id string) bool {
	return slices.ContainsFunc(items, func(item Item) bool { return item.ID == id })
}

func distinctIDs(value any, known []string) (ids []string, problem string) {
	list, ok := value.([]any)
	if !ok {
		return nil, "the response must be a list of IDs"
	}
	for _, item := range list {
		id, ok := item.(string)
		if !ok || !slices.Contains(known, id) {
			return nil, "the response names something that does not exist"
		}
		if slices.Contains(ids, id) {
			return nil, fmt.Sprintf("the response names %q twice", id)
		}
		ids = append(ids, id)
	}
	return ids, ""
}

// unitFits reports whether a supplied unit does not contradict the question's.
func (q *Question) unitFits(unit string) bool {
	unit, expected := strings.TrimSpace(unit), strings.TrimSpace(q.Unit)
	return unit == "" || expected == "" || unit == expected
}

func judgeObservation(q *Question, value any) judgement {
	rows, ok := value.([]any)
	if !ok {
		return invalidResponse("the response must be a list of rows")
	}
	if len(rows) == 0 {
		return judgement{status: StatusUnanswered}
	}
	done := 0
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			return invalidResponse("a row must be an object from column IDs to values")
		}
		for name, entry := range row {
			if !slices.ContainsFunc(q.Columns, func(c ObservationColumn) bool { return c.ID == name }) {
				return invalidResponse("there is no column %q", clip(name))
			}
			switch entry.(type) {
			case nil, float64, string:
			default:
				return invalidResponse("an entry must be a number, a string or null")
			}
		}
		if !slices.ContainsFunc(q.Columns, func(c ObservationColumn) bool {
			if c.Type == "text" {
				text, ok := row[c.ID].(string)
				return !ok || blankText(text)
			}
			_, ok := row[c.ID].(float64)
			return !ok
		}) {
			done++
		}
	}
	j := judgement{}
	j.finish(q, done >= max(1, q.MinimumRows))
	return j
}

// candidatePoints is the number of fixed points at which expressions are
// compared, and usablePoints how many of them the answer must be defined at
// (section 32.4).
const (
	candidatePoints = 32
	usablePoints    = 8
)

var pointPrimes = [maxVariables]float64{2, 3, 5, 7, 11, 13, 17, 19}

// computed is an expression, matrix or manipulative question whose expressions
// are compiled.
type computed struct {
	q    *Question
	f    *Figure
	n    *node
	work int // operations left

	names     *expr.Names // the variables of an expression question
	variables []expr.Variable
	answer    [][]*expr.Expression // one entry for an expression question
	cases     [][][]*expr.Expression
	checks    []*expr.Expression
}

// compileQuestion compiles the authored expressions of a question. It returns
// nil without faults when there is nothing that can be evaluated.
func compileQuestion(n *node, q *Question, f *Figure) (*computed, []fault) {
	c := &computed{q: q, f: f, n: n, names: expr.NewNames(), work: math.MaxInt}
	var faults []fault
	compile := func(names *expr.Names, n *node, want expr.Type) *expr.Expression {
		x, problem := compileExpression(names, n, want, expr.Options{})
		if problem != nil {
			if problem.at == nil {
				problem.at = n
			}
			faults = append(faults, *problem)
		}
		return x
	}
	grid := func(n *node) [][]*expr.Expression {
		if q.Type == "expression" {
			return [][]*expr.Expression{{compile(c.names, n, expr.Number)}}
		}
		var rows [][]*expr.Expression
		for _, row := range n.list() {
			var list []*expr.Expression
			for _, entry := range row.list() {
				list = append(list, compile(c.names, entry, expr.Number))
			}
			rows = append(rows, list)
		}
		return rows
	}
	switch q.Type {
	case "expression", "matrix":
		c.variables = declareVariables(c.names, q)
		c.answer = grid(n.get("answer"))
		for _, item := range n.get("feedback_cases").list() {
			c.cases = append(c.cases, grid(item.get("answer")))
		}
	case "manipulative":
		if f == nil {
			return nil, nil
		}
		for _, check := range n.get("checks").list() {
			c.checks = append(c.checks, compile(f.names, check.get("expression"), expr.Boolean))
		}
	case "observation":
		for _, column := range n.get("columns").list() {
			if source := column.get("expression"); source != nil && f != nil {
				compile(f.names, source, expr.Number)
			}
		}
	}
	return c, faults
}

func declareVariables(names *expr.Names, q *Question) []expr.Variable {
	var list []expr.Variable
	for _, v := range q.Variables {
		variable, _ := names.Declare(v.ID, expr.Number, false)
		list = append(list, variable)
	}
	return list
}

// samplePoints lists the candidate points of section 32.4, each with one value
// per variable.
func samplePoints(variables []Variable) [][]float64 {
	if len(variables) == 0 {
		return [][]float64{{}}
	}
	points := make([][]float64, candidatePoints)
	for i := range points {
		for j, v := range variables {
			m := 0.5 + float64(float64(i+1)*math.Sqrt(pointPrimes[j]))
			u := m - math.Floor(m)
			at := v.Minimum + float64((v.Maximum-v.Minimum)*u)
			if v.Integer {
				at = v.Minimum + math.Floor((v.Maximum-v.Minimum+1)*u)
			}
			points[i] = append(points[i], at)
		}
	}
	return points
}

// samples evaluates an expression at the candidate points.
func (c *computed) samples(names *expr.Names, variables []expr.Variable, constant expr.Variable, hasConstant bool, x *expr.Expression) []float64 {
	e := names.Evaluator()
	if hasConstant {
		e.Set(constant, 0)
	}
	points := samplePoints(c.q.Variables)
	values := make([]float64, len(points))
	for i, point := range points {
		for j, at := range point {
			e.Set(variables[j], at)
		}
		if values[i] = math.NaN(); e.Operations <= c.work {
			values[i] = e.Number(x)
		}
	}
	c.work -= e.Operations
	return values
}

func (c *computed) authored(x *expr.Expression) []float64 {
	return c.samples(c.names, c.variables, 0, false, x)
}

// usable reports whether an answer is defined at enough points.
func usable(answer []float64) bool {
	defined := 0
	for _, v := range answer {
		if v == v {
			defined++
		}
	}
	return defined >= min(usablePoints, len(answer))
}

// sameExpression compares values at the candidate points.
func (c *computed) sameExpression(response, answer []float64, tolerance any) bool {
	if !usable(answer) {
		return false
	}
	shift, first := 0.0, c.q.Equivalence == "constant"
	for i, a := range answer {
		r := response[i]
		if a != a {
			continue
		}
		if r != r {
			return false
		}
		if first {
			shift, first = r-a, false
		}
		if !closeTo(r-shift, a, tolerance) {
			return false
		}
	}
	return true
}

// closeTo applies section 32.3 with the default for computed answers.
func closeTo(r, a float64, tolerance any) bool {
	if tolerance == nil {
		return within(r, a, 1e-9, 1e-6)
	}
	absolute, relative := tolerances(tolerance)
	return within(r, a, absolute, relative)
}

func tolerances(tolerance any) (absolute, relative float64) {
	switch tolerance := tolerance.(type) {
	case float64:
		absolute = tolerance
	case map[string]any:
		absolute, _ = tolerance["absolute"].(float64)
		relative, _ = tolerance["relative"].(float64)
	}
	return absolute, relative
}

// evaluateGrid evaluates the entries of a matrix, which have no variables.
func (c *computed) evaluateGrid(rows [][]*expr.Expression) [][]float64 {
	e := c.names.Evaluator()
	values := make([][]float64, len(rows))
	for i, row := range rows {
		for _, x := range row {
			v := math.NaN()
			if x != nil && e.Operations <= c.work {
				v = e.Number(x)
			}
			values[i] = append(values[i], v)
		}
	}
	c.work -= e.Operations
	return values
}

// matching counts the entries that agree.
func matching(response, answer [][]float64, tolerance any) (right, total int) {
	for i := range answer {
		for j, a := range answer[i] {
			total++
			if i < len(response) && j < len(response[i]) && closeTo(response[i][j], a, tolerance) {
				right++
			}
		}
	}
	return right, total
}

func sameMatrix(response, answer [][]float64, tolerance any) bool {
	right, total := matching(response, answer, tolerance)
	return right == total
}

// satisfied evaluates the checks in the end state of the figure.
func (c *computed) satisfied(values map[string]float64) []bool {
	s := c.f.newScene(c.work)
	s.reset(values)
	s.place(math.MaxInt)
	out := make([]bool, len(c.checks))
	for i, check := range c.checks {
		out[i] = s.e.Operations <= c.work && s.e.Boolean(check)
	}
	c.work -= s.e.Operations
	return out
}

// validate applies the rules that need evaluation (the last stage of section
// 37.1).
func (c *computed) validate() []fault {
	var faults []fault
	fail := func(at *node, format string, args ...any) {
		faults = append(faults, fault{"MCF_QUESTION_FIELDS_INVALID", at, fmt.Sprintf(format, args...)})
	}
	q, n := c.q, c.n
	caseNodes := n.get("feedback_cases").list()
	sameAsAnswer := func(i int) {
		fail(caseNodes[i].get("answer"), "this typical error would be accepted as the answer")
	}
	switch q.Type {
	case "numeric":
		for i, item := range q.FeedbackCases {
			if v, ok := item.Answer.(float64); ok && withinTolerance(v, q.Answer, q.Tolerance) {
				sameAsAnswer(i)
			}
		}
	case "short_answer":
		for i, item := range q.FeedbackCases {
			response, _ := json.Marshal(item.Answer)
			if judge(q, response).status == StatusCorrect {
				sameAsAnswer(i)
			}
		}
	case "expression":
		answer := c.authored(c.answer[0][0])
		if !usable(answer) {
			fail(n.get("answer"), "the answer is defined at too few of the points where it is tested; choose another range")
			break
		}
		others := make([][]float64, len(c.cases))
		for i := range c.cases {
			if others[i] = c.authored(c.cases[i][0][0]); !usable(others[i]) {
				fail(caseNodes[i].get("answer"), "this typical error is defined at too few of the points where it is tested")
			}
		}
		if len(faults) > 0 {
			break
		}
		for i, other := range others {
			if c.sameExpression(other, answer, q.Tolerance) {
				sameAsAnswer(i)
			}
		}
	case "matrix":
		answer := c.evaluateGrid(c.answer)
		defined := func(values [][]float64, at *node) {
			for i, row := range values {
				for j, v := range row {
					if v != v {
						fail(at.items[i].items[j], "this entry has no value")
					}
				}
			}
		}
		defined(answer, n.get("answer"))
		others := make([][][]float64, len(c.cases))
		for i := range c.cases {
			others[i] = c.evaluateGrid(c.cases[i])
			defined(others[i], caseNodes[i].get("answer"))
		}
		if len(faults) > 0 {
			break
		}
		if tolerance := n.get("tolerance"); tolerance.has("relative") && !tolerance.has("absolute") {
			for i, row := range answer {
				if j := slices.Index(row, 0); j >= 0 {
					fail(n.get("answer").items[i].items[j], "an entry of zero cannot use relative tolerance alone")
				}
			}
			if len(faults) > 0 {
				break
			}
		}
		for i, other := range others {
			if sameMatrix(other, answer, q.Tolerance) {
				sameAsAnswer(i)
			}
		}
	case "manipulative":
		if !c.f.sound {
			break
		}
		values, err := c.f.parameterValues(q.Answer.(map[string]any))
		if err != nil {
			break // reported before
		}
		for i, ok := range c.satisfied(values) {
			if !ok {
				fail(n.get("checks").items[i], "the authored answer does not satisfy this check")
			}
		}
		if len(faults) == 0 && !slices.Contains(c.satisfied(nil), false) {
			fail(n.get("checks"), "the figure already satisfies every check before the learner changes anything")
		}
	}
	return faults
}

// judgeComputed evaluates the types whose answers are computed.
func judgeComputed(q *Question, value any) judgement {
	source, err := fieldsOf(q)
	if err != nil {
		return invalidResponse("the question cannot be read: %v", err)
	}
	if q.Type == "manipulative" && q.figure == nil {
		return invalidResponse("the figure %q of the question is not available", q.Figure)
	}
	c, faults := compileQuestion(source, q, q.figure)
	if len(faults) > 0 {
		return invalidResponse("the question itself is not valid: %s", faults[0].message)
	}
	j := judgement{}
	switch q.Type {
	case "expression":
		names := expr.NewNames()
		variables := declareVariables(names, q)
		constant, hasConstant := expr.Variable(0), false
		if q.Equivalence == "constant" {
			var err error
			constant, err = names.Declare("C", expr.Number, false)
			hasConstant = err == nil
		}
		x, err := names.Compile(value, expr.Options{Learner: true})
		if err != nil {
			return invalidResponse("%s", learnerProblem(value.(string), err))
		}
		response := c.samples(names, variables, constant, hasConstant, x)
		j.exact(c.sameExpression(response, c.authored(c.answer[0][0]), q.Tolerance))
		if j.status != StatusCorrect {
			i := -1
			j.addCase(q, func(_ *FeedbackCase, tolerance any) bool {
				i++
				return c.sameExpression(response, c.authored(c.cases[i][0][0]), tolerance)
			})
		}

	case "matrix":
		rows, ok := value.([]any)
		if !ok || len(rows) != len(c.answer) {
			return invalidResponse("the response must have %d row(s)", len(c.answer))
		}
		response, filled := make([][]*expr.Expression, len(rows)), false
		for i := range rows {
			row, ok := rows[i].([]any)
			if !ok || len(row) != len(c.answer[i]) {
				return invalidResponse("a row must have %d entries", len(c.answer[i]))
			}
			for k, entry := range row {
				var x *expr.Expression
				switch entry := entry.(type) {
				case nil:
				case float64:
					x = expr.Constant(entry)
				case string:
					if x, err = c.names.Compile(entry, expr.Options{Learner: true}); err != nil {
						return invalidResponse("row %d, column %d: %s", i+1, k+1, learnerProblem(entry, err))
					}
				default:
					return invalidResponse("an entry must be a number, an expression or null")
				}
				filled = filled || x != nil
				response[i] = append(response[i], x)
			}
		}
		if !filled {
			return judgement{status: StatusUnanswered}
		}
		values := c.evaluateGrid(response)
		right, total := matching(values, c.evaluateGrid(c.answer), q.Tolerance)
		j.parts(q, right, total)
		if j.status != StatusCorrect {
			i := -1
			j.addCase(q, func(_ *FeedbackCase, tolerance any) bool {
				i++
				return sameMatrix(values, c.evaluateGrid(c.cases[i]), tolerance)
			})
		}

	case "manipulative":
		fields, ok := value.(map[string]any)
		if !ok {
			return invalidResponse("the response must be an object from parameters to values")
		}
		values, err := q.figure.parameterValues(fields)
		if err != nil {
			return invalidResponse("%v", err)
		}
		earned, total := 0.0, 0.0
		all := true
		for i, ok := range c.satisfied(values) {
			weight := 1.0
			if q.Checks[i].Weight != nil {
				weight = *q.Checks[i].Weight
			}
			total += weight
			if ok {
				earned += weight
			} else {
				all = false
				j.addFeedback("check", strconv.Itoa(i), q.Checks[i].Feedback)
			}
		}
		switch {
		case all:
			j.exact(true)
		case q.Scoring == "partial":
			j.score(min(earned/total, math.Nextafter(1, 0)))
		default:
			j.exact(false)
		}
	}
	return j
}

// learnerProblem adds the place to a message about a typed expression.
func learnerProblem(source string, err error) string {
	var problem *expr.Error
	if errors.As(err, &problem) && problem.Offset > 0 && problem.Offset <= len(source) && strings.IndexFunc(source, func(r rune) bool { return r > unicode.MaxASCII }) < 0 {
		return fmt.Sprintf("%s (after %q)", problem.Message, clip(tail(source[:problem.Offset])))
	}
	return err.Error()
}
