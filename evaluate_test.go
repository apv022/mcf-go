package mcf

import (
	"encoding/json"
	"math"
	"os"
	"slices"
	"testing"
)

type evaluationCase struct {
	Response json.RawMessage
	Complete bool
	Correct  *bool
	Earned   *float64
	Extra    struct {
		Feedback                   *[]string
		Words, Sentences, Keywords *int
	}
}

func same[T comparable](a, b *T) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// TestEvaluate runs testdata/evaluation.json, which scripts/reader_test.mjs
// also runs against the evaluator of the exported pages.
func TestEvaluate(t *testing.T) {
	data, err := os.ReadFile("testdata/evaluation.json")
	if err != nil {
		t.Fatal(err)
	}
	var groups []struct {
		Name     string
		Question Question
		Cases    []evaluationCase
	}
	if err := json.Unmarshal(data, &groups); err != nil {
		t.Fatal(err)
	}
	types := map[string]bool{}
	for _, group := range groups {
		types[group.Question.Type] = true
		for _, c := range group.Cases {
			got, err := Evaluate(&group.Question, c.Response)
			if err != nil {
				t.Errorf("%s %s: %v", group.Name, c.Response, err)
				continue
			}
			ok := got.Complete == c.Complete && same(got.Correct, c.Correct) && (got.Earned == nil) == (c.Earned == nil)
			ok = ok && (c.Earned == nil || math.Abs(*got.Earned-*c.Earned) < 1e-12)
			for want, count := range map[*int]int{c.Extra.Words: got.Words, c.Extra.Sentences: got.Sentences, c.Extra.Keywords: got.Keywords} {
				ok = ok && (want == nil || *want == count)
			}
			if c.Extra.Feedback != nil {
				var shown []string
				for _, feedback := range got.Feedback {
					shown = append(shown, feedback.Kind+"/"+feedback.ID)
				}
				ok = ok && slices.Equal(shown, *c.Extra.Feedback)
			}
			if !ok {
				t.Errorf("%s: response %s gave %s", group.Name, c.Response, toJSON(t, got))
			}
		}
	}
	if len(types) != len(editions["1.1"].questionTypes) {
		t.Errorf("only these types are covered: %v", types)
	}
}

func TestEvaluateRefusesMalformedResponses(t *testing.T) {
	options := []Option{{ID: "a"}, {ID: "b"}}
	items := []Item{{ID: "a"}, {ID: "b"}}
	for _, test := range []struct {
		question Question
		response string
	}{
		{Question{Type: "multiple_choice", Options: options, Answer: "a"}, `"z"`},
		{Question{Type: "multiple_choice", Options: options, Answer: "a"}, `["a"]`},
		{Question{Type: "multiple_select", Options: options, Answer: []any{"a"}}, `["a","a"]`},
		{Question{Type: "multiple_select", Options: options, Answer: []any{"a"}}, `["z"]`},
		{Question{Type: "true_false", Answer: true}, `"yes"`},
		{Question{Type: "numeric", Answer: 1.0}, `[1]`},
		{Question{Type: "numeric", Answer: 1.0}, `{"value":{"value":1}}`},
		{Question{Type: "short_answer", Answer: "a"}, `1`},
		{Question{Type: "essay"}, `{}`},
		{Question{Type: "matching", Premises: items, Responses: items, Answer: map[string]any{"a": "a", "b": "b"}}, `{"z":"a"}`},
		{Question{Type: "matching", Premises: items, Responses: items, Answer: map[string]any{"a": "a", "b": "b"}}, `{"a":"z"}`},
		{Question{Type: "ordering", Items: items, Answer: []any{"a", "b"}}, `["a","z"]`},
		{Question{Type: "other"}, `1`},
		{Question{Type: "true_false", Answer: true}, `{`},
	} {
		if got, err := Evaluate(&test.question, json.RawMessage(test.response)); err == nil {
			t.Errorf("%s %s gave %s", test.question.Type, test.response, toJSON(t, got))
		}
	}
	unit := Question{Type: "numeric", Answer: 5.0, Unit: "m"}
	for response, want := range map[string]bool{`{"value":5,"unit":"m"}`: true, `{"value":"5","unit":" m "}`: true, `{"value":5,"unit":"cm"}`: false, `{"value":5}`: true} {
		if got, err := Evaluate(&unit, json.RawMessage(response)); err != nil || got.Correct == nil || *got.Correct != want {
			t.Errorf("%s: %s, %v", response, toJSON(t, got), err)
		}
	}
}

func TestNumericForms(t *testing.T) {
	yes, no := true, false
	for _, test := range []struct {
		unit, response string
		correct        *bool // nil: unanswered
	}{
		{"m", `{"value":0}`, &yes}, {"m", `{"value":"0"}`, &yes}, {"m", `{"value":0,"unit":"m"}`, &yes}, {"m", `{"value":0,"unit":"cm"}`, &no},
		{"m", `{"value":null}`, nil}, {"m", `{"value":""}`, nil}, {"m", `{"value":null,"unit":"m"}`, nil}, {"m", `"none"`, nil}, {"m", `"1e999"`, nil},
		{"", `{"value":0,"unit":"kg"}`, &yes}, {"", `"0 or 6"`, nil}, {"", `"0,5"`, nil}, {"", `"0x10"`, nil}, {"m", `"0,5 m"`, nil},
		{"m", `"0 cm"`, &no}, {"m", `"0m"`, &yes}, {"", `-0`, &yes},
	} {
		q := Question{ID: "q", Type: "numeric", Answer: 0.0, Unit: test.unit, Points: 1}
		got, err := Evaluate(&q, json.RawMessage(test.response))
		if err != nil || !same(got.Correct, test.correct) || got.Complete != (test.correct != nil) {
			t.Errorf("unit %q, %s: %s, %v", test.unit, test.response, toJSON(t, got), err)
		}
	}
	for _, response := range []string{`{"unit":"m"}`, `{"value":"0 m","unit":"cm"}`, `{"value":[0]}`, `true`, `1e999`} {
		q := Question{ID: "q", Type: "numeric", Answer: 0.0, Unit: "m"}
		if got, err := Evaluate(&q, json.RawMessage(response)); err == nil {
			t.Errorf("%s was accepted: %s", response, toJSON(t, got))
		}
	}
}

func TestScoreActivity(t *testing.T) {
	passing := 0.75
	choice := func(id string, points float64) Question {
		return Question{ID: id, Type: "true_false", Answer: true, Points: points, Required: true, Evaluation: "automatic"}
	}
	activity := Activity{Type: "assessment", PassingScore: &passing, Questions: []Question{choice("a", 3), choice("b", 1), choice("free", 0)}}
	yes := json.RawMessage("true")
	score, err := ScoreActivity(&activity, map[string]json.RawMessage{"a": yes}, nil)
	if err != nil || *score.Score != 0.75 || !*score.Passed || score.Provisional || score.Available != 4 {
		t.Errorf("%s, %v", toJSON(t, score), err)
	}

	essay := Question{ID: "essay", Type: "essay", Points: 4, Required: true, Evaluation: "manual"}
	activity.Questions = append(activity.Questions, essay)
	score, _ = ScoreActivity(&activity, map[string]json.RawMessage{"a": yes, "b": yes}, nil)
	if !score.Provisional || score.Passed != nil || *score.Score != 0.5 {
		t.Errorf("pending: %s", toJSON(t, score))
	}
	score, _ = ScoreActivity(&activity, map[string]json.RawMessage{"a": yes, "b": yes}, map[string]float64{"essay": 2})
	if score.Provisional || !*score.Passed || *score.Score != 0.75 {
		t.Errorf("graded: %s", toJSON(t, score))
	}
	if _, err := ScoreActivity(&activity, nil, map[string]float64{"essay": 5}); err == nil {
		t.Error("more points than available were accepted")
	}

	journal := Question{ID: "journal", Type: "open_response", Points: 5, Required: true, MinimumWords: 2, Evaluation: "completion"}
	score, _ = ScoreActivity(&Activity{Type: "assessment", Questions: []Question{choice("a", 1), journal}}, map[string]json.RawMessage{"journal": json.RawMessage(`"Two words"`)}, nil)
	if score.Available != 1 || *score.Score != 0 || !score.Questions["journal"].Complete {
		t.Errorf("a completion question was scored: %s", toJSON(t, score))
	}

	reference := choice("q", 1)
	reference.SourceReference = &Reference{Bank: "bank", Question: "q"}
	score, _ = ScoreActivity(&Activity{Type: "practice", Questions: []Question{reference}}, map[string]json.RawMessage{"bank:q": yes}, nil)
	if *score.Score != 1 || score.Questions["bank:q"].Correct == nil {
		t.Errorf("bank question: %s", toJSON(t, score))
	}
	for name, a := range map[string]Activity{
		"no points": {Type: "practice", Questions: []Question{choice("free", 0)}},
		"ungraded":  {Type: "practice", Evaluation: "ungraded", Questions: []Question{choice("a", 1)}},
		"empty":     {Type: "assessment"},
	} {
		if score, err := ScoreActivity(&a, nil, nil); err != nil || score.Score != nil {
			t.Errorf("%s: %s, %v", name, toJSON(t, score), err)
		}
	}
}

func TestEffectiveEvaluation(t *testing.T) {
	question := func(mode string, required bool) Question { return Question{Evaluation: mode, Required: required} }
	for _, test := range []struct {
		activity Activity
		want     string
	}{
		{Activity{Type: "notes"}, "ungraded"},
		{Activity{Type: "assignment"}, "manual"},
		{Activity{Type: "practice"}, "automatic"},
		{Activity{Type: "practice", Evaluation: "ungraded"}, "ungraded"},
		{Activity{Type: "assessment", Questions: []Question{question("completion", true), question("automatic", true)}}, "completion"},
		{Activity{Type: "assessment", Questions: []Question{question("completion", true), question("manual", true)}}, "manual"},
		{Activity{Type: "assessment", Questions: []Question{question("manual", false), question("automatic", true)}}, "automatic"},
	} {
		if got := test.activity.EffectiveEvaluation(); got != test.want {
			t.Errorf("%+v: %s", test.activity, got)
		}
	}
}

func TestRubricScore(t *testing.T) {
	levels := []RubricLevel{{ID: "high", Points: 4}, {ID: "low", Points: 1}}
	rubric := Rubric{ID: "r", Criteria: []RubricCriterion{{ID: "a", Levels: levels}, {ID: "b", Levels: levels}}}
	if earned, available, err := RubricScore(&rubric, map[string]string{"a": "high", "b": "low"}); earned != 5 || available != 8 || err != nil {
		t.Error(earned, available, err)
	}
	if _, _, err := RubricScore(&rubric, map[string]string{"a": "none"}); err == nil {
		t.Error("an unknown level was accepted")
	}
}

func TestEvaluateCompletion(t *testing.T) {
	half, most := 0.5, 0.9
	rule := &Completion{All: []Completion{
		{Activity: "notes", Requirement: "viewed"},
		{Any: []Completion{{Activity: "quiz", Requirement: "passed", MinimumScore: &half}, {Question: "essay", Requirement: "manually_marked_complete"}}},
	}}
	viewed := map[string]TargetState{"notes": {Viewed: true}}
	withQuiz := map[string]TargetState{"notes": {Viewed: true}, "quiz": {Score: &most}}
	for _, test := range []struct {
		state LessonState
		want  bool
	}{
		{LessonState{}, false},
		{LessonState{Activities: viewed}, false},
		{LessonState{Activities: withQuiz}, true},
		{LessonState{Activities: viewed, Questions: map[string]TargetState{"essay": {MarkedComplete: true}}}, true},
		{LessonState{Activities: map[string]TargetState{"notes": {Viewed: true}, "quiz": {Passed: true}}}, false},
	} {
		if got := EvaluateCompletion(rule, test.state); got != test.want {
			t.Errorf("%s: %v", toJSON(t, test.state), got)
		}
	}
	if EvaluateCompletion(nil, LessonState{}) {
		t.Error("a missing rule was satisfied")
	}
	for requirement, state := range map[string]TargetState{"viewed": {Viewed: true}, "attempted": {Attempted: true}, "answered": {Answered: true}, "submitted": {Submitted: true}, "passed": {Passed: true}, "manually_marked_complete": {MarkedComplete: true}} {
		rule := &Completion{All: []Completion{{Question: "q", Requirement: requirement}}}
		if !EvaluateCompletion(rule, LessonState{Questions: map[string]TargetState{"q": state}}) || EvaluateCompletion(rule, LessonState{Questions: map[string]TargetState{"q": {}}}) {
			t.Errorf("requirement %s is not followed", requirement)
		}
	}
}
