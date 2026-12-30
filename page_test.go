package mcf

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/apv022/mcf-go/expr"
)

const pageCasesFile = "testdata/page-cases.json"

type pageCase struct {
	Name       string          `json:"name"`
	Question   definition      `json:"question"`
	Response   json.RawMessage `json:"response"`
	Checks     []bool          `json:"checks,omitempty"` // of a manipulative question, met or not
	Invalid    bool            `json:"invalid,omitempty"`
	Complete   bool            `json:"complete"`
	Correct    *bool           `json:"correct"`
	Earned     *float64        `json:"earned"`
	Selected   []string        `json:"selected,omitempty"`
	Expression *pageExpression `json:"expression,omitempty"`
}

// pageExpression is something a learner types and its value, null when undefined.
type pageExpression struct {
	Source string    `json:"source"`
	Names  []string  `json:"names"`
	Values []float64 `json:"values"`
	Want   *float64  `json:"want"`
}

// TestPageCases writes what this library says about the 1.2 evaluation and
// learner cases of the corpus to testdata/page-cases.json, which
// scripts/reader_test.mjs gives to the evaluator of the exported pages.
func TestPageCases(t *testing.T) {
	r := &candidateRun{conformanceRun: conformanceRun{ctx: t.Context(), spec: os.DirFS(candidateCorpus)}}
	document, err := r.load("conformance/1.2/evaluation-cases.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var list []pageCase
	for _, c := range document.get("cases").list() {
		p, scope := r.parser(document.get("figures"))
		parsed := p.question(c.get("question"), "case", scope.questions, scope)
		if codes := p.finishCase(scope); len(codes) > 0 {
			t.Fatal(codes)
		}
		q := *parsed
		q.figure = scope.figures[q.Figure]
		for i, item := range c.get("responses").list() {
			response := item.get("response").json()
			got, err := Evaluate(&q, response)
			if err != nil && q.Type != "expression" && q.Type != "matrix" {
				continue // controls of the page cannot give such a response
			}
			var shape any
			if json.Unmarshal(response, &shape); !pageCanGive(&q, shape) {
				continue
			}
			entry := pageCase{Name: fmt.Sprintf("%s %d", c.get("id").text(), i+1), Question: define(&q), Response: response,
				Invalid: err != nil, Complete: got.Complete, Correct: got.Correct, Earned: got.Earned}
			if c.get("id").text() == "expression-antiderivative" {
				checkSineSamples(t, entry.Question)
			}
			for _, feedback := range got.Feedback {
				if feedback.Kind == "case" {
					entry.Selected = append(entry.Selected, feedback.Kind+"/"+feedback.ID)
				}
			}
			if q.Type == "manipulative" {
				fields, _ := shape.(map[string]any)
				values, err := q.figure.parameterValues(fields)
				if err != nil {
					t.Fatal(err)
				}
				source, err := fieldsOf(&q)
				if err != nil {
					t.Fatal(err)
				}
				compiled, _ := compileQuestion(source, &q, q.figure)
				entry.Checks = compiled.satisfied(values)
				for i, ok := range entry.Checks {
					if !ok {
						entry.Selected = append(entry.Selected, "check/"+strconv.Itoa(i))
					}
				}
			}
			list = append(list, entry)
		}
	}
	document, err = r.load("conformance/1.2/expression-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range []string{"learner", "authored"} {
		for _, c := range document.get(group).list() {
			source := c.get("source").text()
			names, typed := expr.NewNames(), &pageExpression{Source: source, Names: []string{}, Values: []float64{}}
			var variables []expr.Variable
			numbers := !strings.Contains(source, "count") && !strings.Contains(source, "cell")
			if values := c.get("values"); values == nil {
				c.set("values", &node{kind: kindMap})
			}
			for _, key := range c.get("values").keys {
				name := key.name
				value := c.get("values").get(name)
				numbers = numbers && value.kind == kindNumber
				variable, err := names.Declare(name, expr.Number, false)
				if err != nil {
					t.Fatal(err)
				}
				variables = append(variables, variable)
				typed.Names, typed.Values = append(typed.Names, name), append(typed.Values, value.num)
			}
			if !numbers || c.get("source").kind != kindString {
				continue
			}
			entry := pageCase{Name: group + " " + c.get("id").text(), Expression: typed}
			x, err := names.Compile(source, expr.Options{Learner: true})
			if entry.Invalid = err != nil; !entry.Invalid {
				e := names.Evaluator()
				for i, value := range typed.Values {
					e.Set(variables[i], value)
				}
				typed.Want = defined([]float64{e.Number(x)})[0]
			}
			list = append(list, entry)
		}
	}
	written, err := json.MarshalIndent(list, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	written = append(written, '\n')
	if *update {
		if err := os.WriteFile(pageCasesFile, written, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if before, err := os.ReadFile(pageCasesFile); err != nil || string(before) != string(written) {
		t.Errorf("%s is out of date (%v); run go test -run TestPageCases -update . and node scripts/reader_test.mjs", pageCasesFile, err)
	}
	t.Logf("%d cases", len(list))
}

// The corpus uses sin(2*x)/2 and 2*sin(2*x) for this question.
// Go's math.Sin can differ by one ulp on ARM64. Check every exported
// sample exactly against the local math library before serializing
// 15 significant digits for this shared reader fixture only.
func checkSineSamples(t *testing.T, q definition) {
	t.Helper()
	answers := q.Answer.([]*float64)
	feedback := q.Cases[0].Answer.([]*float64)
	for i, point := range q.PointsAt {
		sine := math.Sin(2 * point[0])
		if answers[i] == nil || feedback[i] == nil || *answers[i] != sine/2 || *feedback[i] != 2*sine {
			t.Fatalf("antiderivative sample %d at x=%g disagrees with math.Sin", i, point[0])
		}
		for _, value := range []*float64{answers[i], feedback[i]} {
			rounded, err := strconv.ParseFloat(strconv.FormatFloat(*value, 'g', 15, 64), 64)
			if err != nil {
				t.Fatal(err)
			}
			// MCF 1.2-rc.1 §27.6 permits last-digit variation for transcendental functions.
			if math.Abs(rounded-*value) > 1e-12+1e-9*math.Abs(*value) {
				t.Fatalf("sample %d changed beyond conformance tolerance: %g to %g", i, *value, rounded)
			}
			*value = rounded
		}
	}
}

// pageCanGive reports whether the controls of a page give responses like this
// one. Others are for the interface of the library alone.
func pageCanGive(q *Question, response any) bool {
	switch q.Type {
	case "expression", "code":
		_, ok := response.(string)
		return ok
	case "matrix":
		rows, ok := response.([]any)
		answer := define(q).Answer.([][]*float64)
		ok = ok && len(rows) == len(answer)
		for _, row := range rows {
			list, isList := row.([]any)
			ok = ok && isList && len(list) == len(answer[0])
			for _, entry := range list {
				_, isBool := entry.(bool)
				ok = ok && !isBool
			}
		}
		return ok
	case "numeric":
		_, ok := response.(float64)
		return ok
	case "manipulative":
		_, ok := response.(map[string]any)
		return ok
	case "observation", "short_answer":
		return response != nil
	}
	return false
}
