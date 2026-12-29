package mcf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Evaluation is the outcome of one response to one question.
type Evaluation struct {
	Mode string `json:"mode"` // automatic, manual, completion or ungraded

	// Complete reports whether the response is a full, well-formed answer: every
	// premise matched, every item ordered, every completion condition met.
	Complete bool `json:"complete"`

	// Correct is nil when correctness does not apply or nothing was answered.
	Correct *bool `json:"correct"`

	// Earned is nil when the points depend on a person or the question is
	// ungraded. A completion question earns all its points when complete, but
	// ScoreActivity does not add them to a score.
	Earned    *float64 `json:"earned"`
	Available float64  `json:"available"`

	// Feedback holds the authored feedback of what the learner selected.
	Feedback []Feedback `json:"feedback"`

	// Counts for essay and open_response, by the algorithm of MCF 1.1 section
	// 14.7. Keywords is the number of distinct listed keywords that occur.
	Words     int `json:"words,omitempty"`
	Sentences int `json:"sentences,omitempty"`
	Keywords  int `json:"keywords,omitempty"`
}

// Feedback is the feedback of one selected option or item, as rich content.
type Feedback struct {
	Kind string `json:"kind"` // option, premise, response or item; check or case, with their position from 0 as ID
	ID   string `json:"id"`
	Text string `json:"text"`
}

// Evaluate judges a response. The JSON shape depends on the question type:
//
//	multiple_choice   "option-id"
//	multiple_select   ["option-id", ...]
//	true_false        true, or "true"
//	numeric           12.5, "12.5", "12.5 m/s", or {"value": 12.5, "unit": "m/s"}
//	short_answer      "text"
//	essay             "text"
//	open_response     "text"
//	matching          {"premise-id": "response-id", ...}
//	ordering          ["item-id", ...]
//
// The types of MCF 1.2 (expression, matrix, manipulative, observation, code)
// take the shapes that [Judge] describes.
//
// A nil, null or empty response is unanswered, not an error. The error reports
// a response of the wrong shape or one that names an unknown option or item.
func Evaluate(q *Question, response json.RawMessage) (Evaluation, error) {
	result := Evaluation{Mode: q.mode(), Available: q.Points, Feedback: []Feedback{}}
	earned := 0.0
	if result.Mode == EvaluationAutomatic {
		result.Earned = &earned
	}
	bad := func(want string) (Evaluation, error) {
		return Evaluation{}, fmt.Errorf("question %s: the response must be %s", q.ID, want)
	}
	unknown := func(id string) (Evaluation, error) {
		return Evaluation{}, fmt.Errorf("question %s: the response names %q, which does not exist", q.ID, clip(id))
	}
	response = bytes.Trim(response, " \t\r\n") // the white space of JSON
	if len(response) == 0 || string(response) == "null" || string(response) == `""` {
		response = nil
	}
	// settle records an automatic outcome.
	settle := func(correct bool, points float64) {
		result.Correct = &correct
		earned = points
	}
	all := func(correct bool) {
		if correct {
			settle(true, q.Points)
		} else {
			settle(false, 0)
		}
	}

	switch q.Type {
	case "essay", "open_response":
		var text string
		if response != nil && json.Unmarshal(response, &text) != nil {
			return bad("a string")
		}
		result.countText(q, text)
		if result.Mode == EvaluationCompletion {
			if result.Complete {
				earned = q.Points
			}
			result.Earned = &earned
		}

	case "multiple_choice":
		if response == nil {
			break
		}
		var id string
		if json.Unmarshal(response, &id) != nil {
			return bad("an option ID")
		}
		at := slices.IndexFunc(q.Options, func(o Option) bool { return o.ID == id })
		if at < 0 {
			return unknown(id)
		}
		option := q.Options[at]
		result.Complete = true
		result.addFeedback("option", option.ID, option.Feedback)
		if option.Weight != nil {
			settle(id == q.Answer, *option.Weight*q.Points)
		} else {
			all(id == q.Answer)
		}

	case "multiple_select":
		ids, err := idList(response)
		if err != nil {
			return bad("a list of different option IDs")
		}
		if len(ids) == 0 {
			break
		}
		result.Complete = true
		answer := stringList(q.Answer)
		options, selected := map[string]bool{}, setOf(ids)
		for _, option := range q.Options {
			options[option.ID] = true
		}
		for _, id := range ids {
			if !options[id] {
				return unknown(id)
			}
		}
		right, wrong, correct := 0, 0, setOf(answer)
		for _, option := range q.Options {
			if !selected[option.ID] {
				continue
			}
			result.addFeedback("option", option.ID, option.Feedback)
			if correct[option.ID] {
				right++
			} else {
				wrong++
			}
		}
		exact := wrong == 0 && right == len(answer)
		if q.Scoring != "partial" || exact {
			all(exact)
			break
		}
		fraction := float64(right) / float64(len(answer))
		if others := len(q.Options) - len(answer); others > 0 {
			fraction -= float64(wrong) / float64(others)
		}
		settle(false, max(0, fraction)*q.Points)

	case "true_false":
		if response == nil {
			break
		}
		var value bool
		switch string(response) {
		case "true", `"true"`:
			value = true
		case "false", `"false"`:
		default:
			return bad("true or false")
		}
		result.Complete = true
		all(value == q.Answer)

	case "numeric":
		if response == nil {
			break
		}
		value, unit, err := numericResponse(response, strings.TrimSpace(q.Unit))
		if errors.Is(err, errNotNumber) {
			break // the learner typed something that is not a number, or nothing
		}
		if err != nil {
			return bad("a number, optionally with a unit")
		}
		result.Complete = true
		fits := unit == "" || unit == strings.TrimSpace(q.Unit)
		all(fits && withinTolerance(value, q.Answer, q.Tolerance))
		if fits && !*result.Correct {
			var j judgement
			j.addCase(q, func(c *FeedbackCase, tolerance any) bool { return withinTolerance(value, c.Answer, tolerance) })
			result.Feedback = append(result.Feedback, j.feedback...)
		}

	case "short_answer":
		var text string
		if response != nil && json.Unmarshal(response, &text) != nil {
			return bad("a string")
		}
		if strings.TrimSpace(text) == "" {
			break
		}
		result.Complete = true
		accepted := q.Answers
		if answer, ok := q.Answer.(string); ok {
			accepted = append(slices.Clone(accepted), answer)
		}
		given := q.normalize(text)
		all(slices.ContainsFunc(accepted, func(s string) bool { return q.normalize(s) == given }))
		if !*result.Correct {
			var j judgement
			j.addCase(q, func(c *FeedbackCase, _ any) bool {
				answer, _ := c.Answer.(string)
				return q.normalize(answer) == given
			})
			result.Feedback = append(result.Feedback, j.feedback...)
		}

	case "matching":
		matches := map[string]string{}
		if response != nil && json.Unmarshal(response, &matches) != nil {
			return bad("an object from premise IDs to response IDs")
		}
		answer := stringMap(q.Answer)
		responses := map[string]bool{}
		for _, item := range q.Responses {
			responses[item.ID] = true
		}
		reused, used := false, map[string]bool{}
		for _, premise := range sortedKeys(matches) {
			chosen := matches[premise]
			if _, ok := answer[premise]; !ok {
				return unknown(premise)
			}
			if chosen == "" { // an untouched selector
				delete(matches, premise)
				continue
			}
			if !responses[chosen] {
				return unknown(chosen)
			}
			reused = reused || used[chosen]
			used[chosen] = true
		}
		if len(matches) == 0 {
			break
		}
		if reused && (q.ReuseResponses == nil || !*q.ReuseResponses) {
			settle(false, 0) // not a permitted answer, so nothing is awarded
			break
		}
		result.Complete = len(matches) == len(answer)
		right := 0
		for _, item := range q.Premises {
			if chosen, ok := matches[item.ID]; ok {
				result.addFeedback("premise", item.ID, item.Feedback)
				if chosen == answer[item.ID] {
					right++
				}
			}
		}
		for _, item := range q.Responses {
			if used[item.ID] {
				result.addFeedback("response", item.ID, item.Feedback)
			}
		}
		q.settleParts(right, len(answer), all, settle)

	case "ordering":
		ids, err := idList(response)
		if err != nil {
			return bad("a list of different item IDs")
		}
		if len(ids) == 0 {
			break
		}
		items := map[string]*Item{}
		for i := range q.Items {
			items[q.Items[i].ID] = &q.Items[i]
		}
		for _, id := range ids {
			item := items[id]
			if item == nil {
				return unknown(id)
			}
			result.addFeedback("item", id, item.Feedback)
		}
		answer := stringList(q.Answer)
		result.Complete = len(ids) == len(answer)
		right := 0
		for i, id := range ids {
			if i < len(answer) && answer[i] == id {
				right++
			}
		}
		q.settleParts(right, len(answer), all, settle)

	case "expression", "matrix", "manipulative", "observation", "code":
		if string(response) == "[]" || string(response) == "{}" && q.Type != "manipulative" {
			response = nil
		}
		j := judge(q, response)
		if j.status == StatusInvalid {
			return Evaluation{}, fmt.Errorf("question %s: %s", q.ID, j.problem)
		}
		if j.status == StatusUnanswered {
			if result.Mode == EvaluationCompletion {
				result.Earned = &earned
			}
			break
		}
		result.Feedback = append(result.Feedback, j.feedback...)
		switch result.Mode {
		case EvaluationAutomatic:
			result.Complete = q.Type != "matrix" || !bytes.Contains(response, []byte("null"))
			settle(j.status == StatusCorrect, j.fraction*q.Points)
		case EvaluationCompletion:
			result.Complete = j.status == StatusComplete
			if result.Complete {
				earned = q.Points
			}
			result.Earned = &earned
		default:
			result.Complete = true
		}

	default:
		return Evaluation{}, fmt.Errorf("question %s: type %q is not supported", q.ID, q.Type)
	}
	return result, nil
}

// settleParts scores matching and ordering, whose partial credit is the share
// of parts that are right.
func (q *Question) settleParts(right, total int, all func(bool), settle func(bool, float64)) {
	if q.Scoring == "partial" && right < total {
		settle(false, float64(right)/float64(total)*q.Points)
		return
	}
	all(right == total)
}

func (e *Evaluation) addFeedback(kind, id, text string) {
	if text != "" {
		e.Feedback = append(e.Feedback, Feedback{kind, id, text})
	}
}

func idList(response json.RawMessage) ([]string, error) {
	if response == nil {
		return nil, nil
	}
	var ids []string
	if err := json.Unmarshal(response, &ids); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			return nil, fmt.Errorf("%q is repeated", id)
		}
		seen[id] = true
	}
	return ids, nil
}

func setOf(ids []string) map[string]bool {
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

func stringList(value any) []string {
	switch value := value.(type) {
	case []string:
		return value
	case []any:
		list := make([]string, 0, len(value))
		for _, item := range value {
			if s, ok := item.(string); ok {
				list = append(list, s)
			}
		}
		return list
	}
	return nil
}

func stringMap(value any) map[string]string {
	switch value := value.(type) {
	case map[string]string:
		return value
	case map[string]any:
		out := make(map[string]string, len(value))
		for name, item := range value {
			if s, ok := item.(string); ok {
				out[name] = s
			}
		}
		return out
	}
	return nil
}

var numberPrefix = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?`)

// errNotNumber marks a well-formed response that holds no number.
var errNotNumber = errors.New("not a number")

// numericResponse reads the forms listed at Evaluate. When the question has no
// unit, one in its own field is ignored, because there is nothing it could
// contradict, but text after a typed number makes the whole not a number: the
// learner may have meant 1,5 or 5x10^3.
func numericResponse(response json.RawMessage, expectedUnit string) (value float64, unit string, err error) {
	if response[0] != '{' {
		value, unit, err = typedNumber(response)
		if unit != "" && expectedUnit == "" {
			err = errNotNumber
		}
		return value, unit, err
	}
	var pair struct {
		Value json.RawMessage `json:"value"`
		Unit  string          `json:"unit"`
	}
	if err := json.Unmarshal(response, &pair); err != nil {
		return 0, "", err
	}
	if len(pair.Value) == 0 {
		return 0, "", errors.New("the value is missing")
	}
	if value, unit, err = typedNumber(pair.Value); err != nil {
		return 0, "", err
	}
	if pair.Unit = strings.TrimSpace(pair.Unit); pair.Unit != "" && expectedUnit != "" {
		if unit != "" && unit != pair.Unit {
			return 0, "", errors.New("two different units")
		}
		unit = pair.Unit
	}
	return value, unit, nil
}

// typedNumber reads a JSON number, or a string that begins with one.
func typedNumber(response json.RawMessage) (value float64, unit string, err error) {
	if string(response) == "null" {
		return 0, "", errNotNumber
	}
	if response[0] != '"' {
		return value, "", json.Unmarshal(response, &value)
	}
	var text string
	if err := json.Unmarshal(response, &text); err != nil {
		return 0, "", err
	}
	text = strings.TrimSpace(text)
	number := numberPrefix.FindString(text)
	unit = text[len(number):]
	if value, err = strconv.ParseFloat(number, 64); err != nil || unit != "" && strings.ContainsRune(".,0123456789", rune(unit[0])) {
		return 0, "", errNotNumber
	}
	return value, strings.TrimSpace(unit), nil
}

// withinTolerance applies MCF 1.1 section 14.4. The arithmetic is exact on the
// decimal values as written, so 0.4 is within 0.1 of 0.3 even though the nearest
// binary fractions are not.
func withinTolerance(value float64, expected, tolerance any) bool {
	answer, ok := expected.(float64)
	if !ok {
		return false
	}
	absolute, relative := tolerances(tolerance)
	return within(value, answer, absolute, relative)
}

// within applies the tests of MCF 1.2-rc.1 section 32.3, exactly in decimal. An
// undefined value is within nothing.
func within(value, answer, absolute, relative float64) bool {
	if value == answer {
		return true
	}
	if difference := math.Abs(value - answer); math.IsNaN(difference) || math.IsInf(value, 0) || math.IsInf(answer, 0) {
		return false
	}
	difference := new(big.Rat).Sub(decimal(value), decimal(answer))
	difference.Abs(difference)
	if difference.Cmp(decimal(absolute)) <= 0 {
		return true
	}
	allowed := new(big.Rat).Mul(decimal(relative), decimal(answer))
	return difference.Cmp(allowed.Abs(allowed)) <= 0
}

func decimal(value float64) *big.Rat {
	r, ok := new(big.Rat).SetString(strconv.FormatFloat(value, 'g', -1, 64))
	if !ok { // infinite or NaN, which decoded JSON and YAML never hold
		return new(big.Rat)
	}
	return r
}

// normalize applies the short_answer comparison settings (MCF 1.1 section
// 14.5). MCF 1.0's fixed rule equals the defaults.
func (q *Question) normalize(s string) string {
	settings := Normalization{}
	if q.Normalization != nil {
		settings = *q.Normalization
	}
	form := map[string]norm.Form{"": norm.NFC, "NFC": norm.NFC, "NFD": norm.NFD, "NFKC": norm.NFKC, "NFKD": norm.NFKD}
	apply := func(s string) string {
		if f, ok := form[settings.Unicode]; ok {
			return f.String(s)
		}
		return s
	}
	s = apply(s)
	if settings.Trim == nil || *settings.Trim {
		s = strings.TrimSpace(s)
	}
	if settings.CollapseWhitespace != nil && *settings.CollapseWhitespace {
		s = whitespace.ReplaceAllString(s, " ")
	}
	if settings.CaseSensitive == nil || !*settings.CaseSensitive {
		s = apply(cases.Fold().String(s))
	}
	return s
}

var whitespace = regexp.MustCompile(`[\s\p{Z}\x{85}]+`)

// markdownSyntax lists the characters replaced by spaces before counting. MCF
// 1.1 does not name them; this is the list that the 1.2 candidate gives for the
// same algorithm.
const markdownSyntax = "\\`*_~#>[]()|"

// countText fills the counts and decides completion for written responses.
func (e *Evaluation) countText(q *Question, text string) {
	written := strings.TrimSpace(text) != ""
	text = strings.Map(func(r rune) rune {
		if strings.ContainsRune(markdownSyntax, r) {
			return ' '
		}
		return r
	}, norm.NFC.String(text))
	words := splitWords(text)
	e.Words = len(words)
	for {
		i := strings.IndexAny(text, ".!?")
		if i < 0 {
			break
		}
		if strings.TrimSpace(text[:i]) != "" {
			e.Sentences++
		}
		text = text[i+1:]
	}
	seen := map[string]bool{}
	for _, keyword := range q.Keywords {
		phrase := splitWords(norm.NFC.String(keyword))
		name := strings.Join(phrase, " ")
		if len(phrase) > 0 && !seen[name] && containsPhrase(words, phrase) {
			e.Keywords++
		}
		seen[name] = true
	}
	needed := q.MinimumKeywords
	if needed == 0 {
		needed = len(q.Keywords)
	}
	e.Complete = written && e.Words >= q.MinimumWords && e.Sentences >= q.MinimumSentences && e.Keywords >= needed
}

// splitWords returns the case-folded words of s.
func splitWords(s string) []string {
	return strings.FieldsFunc(cases.Fold().String(s), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) })
}

func containsPhrase(words, phrase []string) bool {
	for i := 0; i+len(phrase) <= len(words); i++ {
		if slices.Equal(words[i:i+len(phrase)], phrase) {
			return true
		}
	}
	return false
}

// Key identifies a question inside its activity: its ID, or "bank:id" for a
// question that came from a question bank.
func (q *Question) Key() string {
	if q.SourceReference != nil {
		return q.SourceReference.Bank + ":" + q.SourceReference.Question
	}
	return q.ID
}

// Score is the result of a whole activity.
type Score struct {
	Earned    float64 `json:"earned"`
	Available float64 `json:"available"`

	// Score is Earned/Available, or nil when the activity has no numeric score:
	// it is ungraded or no points are available.
	Score *float64 `json:"score"`

	// Provisional means a person still has to evaluate at least one question.
	// Those questions count as zero in Earned, so Score is a lower bound.
	Provisional bool `json:"provisional"`

	// Passed compares a final score with the authored passing score. It is nil
	// when there is no passing score or the score is not final.
	Passed *bool `json:"passed"`

	Questions map[string]Evaluation `json:"questions"` // by Question.Key
}

// ScoreActivity evaluates the responses to an activity's questions and adds
// them up (MCF 1.1 section 15). Responses are looked up by Question.Key and
// then by ID. Manual holds the points a person gave, by the same names.
//
// Automatic and manual questions count, whether required or not. Completion and
// ungraded questions have an entry in Questions but add no points. When a reader delivered only a pool of
// them, pass a copy of the activity that holds just those questions.
func ScoreActivity(a *Activity, responses map[string]json.RawMessage, manual map[string]float64) (Score, error) {
	score := Score{Questions: map[string]Evaluation{}}
	for i := range a.Questions {
		q := &a.Questions[i]
		response, ok := responses[q.Key()]
		if !ok {
			response = responses[q.ID]
		}
		result, err := Evaluate(q, response)
		if err != nil {
			return Score{}, err
		}
		if result.Mode == EvaluationManual {
			points, ok := manual[q.Key()]
			if !ok {
				points, ok = manual[q.ID]
			}
			if ok {
				if points < 0 || points > q.Points {
					return Score{}, fmt.Errorf("question %s: %v points were given, but it has %v", q.ID, points, q.Points)
				}
				result.Earned = &points
			} else if q.Points > 0 {
				score.Provisional = true
			}
		}
		score.Questions[q.Key()] = result
		if result.Mode == EvaluationUngraded || result.Mode == EvaluationCompletion {
			continue // these say nothing about correctness
		}
		score.Available += q.Points
		if result.Earned != nil {
			score.Earned += *result.Earned
		}
	}
	if a.EffectiveEvaluation() == EvaluationUngraded || score.Available == 0 {
		return score, nil
	}
	value := score.Earned / score.Available
	score.Score = &value
	if a.PassingScore != nil && !score.Provisional {
		passed := value >= *a.PassingScore
		score.Passed = &passed
	}
	return score, nil
}

// RubricScore adds up the points of the selected levels, given as criterion ID
// to level ID, and returns them with the highest possible total.
func RubricScore(r *Rubric, selected map[string]string) (earned, available float64, err error) {
	used := 0
	for _, criterion := range r.Criteria {
		best := 0.0
		found := false
		for _, level := range criterion.Levels {
			best = max(best, level.Points)
			if id, ok := selected[criterion.ID]; ok && id == level.ID {
				earned += level.Points
				found = true
			}
		}
		available += best
		if found {
			used++
		}
	}
	if used != len(selected) {
		return 0, 0, fmt.Errorf("rubric %s: the selection names a criterion or level that does not exist", r.ID)
	}
	return earned, available, nil
}

// LessonState is what a learner has done in one lesson, by activity and
// question ID. The format does not define how a reader records it.
type LessonState struct {
	Activities map[string]TargetState `json:"activities"`
	Questions  map[string]TargetState `json:"questions"`
}

// TargetState is what a learner has done with one activity or question.
type TargetState struct {
	Viewed         bool     `json:"viewed,omitempty"`
	Attempted      bool     `json:"attempted,omitempty"`
	Answered       bool     `json:"answered,omitempty"`
	Submitted      bool     `json:"submitted,omitempty"`
	Passed         bool     `json:"passed,omitempty"`
	MarkedComplete bool     `json:"manually_marked_complete,omitempty"`
	Score          *float64 `json:"score,omitempty"` // 0 through 1
}

// EvaluateCompletion reports whether a lesson's completion rule is satisfied
// (MCF 1.1 section 17). A nil rule is never satisfied: without one, completion
// is up to the reader.
func EvaluateCompletion(rule *Completion, state LessonState) bool {
	if rule == nil {
		return false
	}
	satisfied := func(c Completion) bool { return EvaluateCompletion(&c, state) }
	switch {
	case len(rule.All) > 0:
		return !slices.ContainsFunc(rule.All, func(c Completion) bool { return !satisfied(c) })
	case len(rule.Any) > 0:
		return slices.ContainsFunc(rule.Any, satisfied)
	}
	target := state.Activities[rule.Activity]
	if rule.Question != "" {
		target = state.Questions[rule.Question]
	}
	switch rule.Requirement {
	case "viewed":
		return target.Viewed
	case "attempted":
		return target.Attempted
	case "answered":
		return target.Answered
	case "submitted":
		return target.Submitted
	case "passed":
		if rule.MinimumScore != nil {
			return target.Score != nil && *target.Score >= *rule.MinimumScore
		}
		return target.Passed
	case "manually_marked_complete":
		return target.MarkedComplete
	}
	return false
}
