package mcf

import (
	"encoding/json"
	"fmt"
)

// The model types mirror the normalized JSON that the other MCF compilers
// produce. Field names in JSON are the source field names. Optional fields are
// omitted when the source did not define them, and an optional string that the
// source defines as "" is treated as not defined.

// Package kinds.
const (
	KindCourse          = "course"
	KindModule          = "module"
	KindLesson          = "lesson"
	KindQuestionBank    = "question_bank"
	KindAssetCollection = "asset_collection"
)

// Evaluation modes.
const (
	EvaluationAutomatic  = "automatic"
	EvaluationManual     = "manual"
	EvaluationCompletion = "completion"
	EvaluationUngraded   = "ungraded"
)

// Package is a parsed package of any kind. Kind says which of the content
// fields is set: Chapters, Lessons, Lesson or Questions.
type Package struct {
	MCF      string `json:"mcf"`
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	Language string `json:"language"`
	Version  string `json:"version,omitempty"`
	Cover    string `json:"cover,omitempty"`
	Metadata
	Relationships []Relationship `json:"relationships,omitzero"`
	Assets        []Asset        `json:"assets,omitzero"`
	Rubrics       []Rubric       `json:"rubrics,omitzero"`
	Extensions    Extensions     `json:"extensions,omitzero"`

	Entry     string     `json:"entry,omitempty"`    // lesson and question bank
	Chapters  []Chapter  `json:"chapters,omitzero"`  // course
	Lessons   []Lesson   `json:"lessons,omitzero"`   // module
	Lesson    *Lesson    `json:"lesson,omitempty"`   // lesson
	Bank      *Bank      `json:"bank,omitempty"`     // question bank
	Questions []Question `json:"questions,omitzero"` // question bank
}

// Metadata holds the descriptive fields shared by packages, chapters, lessons
// and activities (MCF 1.1 section 6).
type Metadata struct {
	Description       string            `json:"description,omitempty"`
	Authors           []string          `json:"authors,omitzero"`
	License           string            `json:"license,omitempty"`
	Subjects          []string          `json:"subjects,omitzero"`
	Keywords          []string          `json:"keywords,omitzero"`
	Level             any               `json:"level,omitempty"` // string, or map with label, identifier, uri
	EstimatedDuration string            `json:"estimated_duration,omitempty"`
	Prerequisites     []Prerequisite    `json:"prerequisites,omitzero"`
	LearningOutcomes  []LearningOutcome `json:"learning_outcomes,omitzero"`
}

// Prerequisite is knowledge a learner should already have.
type Prerequisite struct {
	Statement  string `json:"statement"`
	Identifier string `json:"identifier,omitempty"`
	URI        string `json:"uri,omitempty"`
	Package    string `json:"package,omitempty"`
}

// LearningOutcome is one statement of what a learner will be able to do.
type LearningOutcome struct {
	ID        string     `json:"id,omitempty"`
	Statement string     `json:"statement"`
	Framework *Framework `json:"framework,omitempty"`
}

// Framework places a learning outcome in an external curriculum.
type Framework struct {
	Name       string `json:"name"`
	Identifier string `json:"identifier,omitempty"`
	URI        string `json:"uri,omitempty"`
}

// Relationship links this package to another one.
type Relationship struct {
	Type     string `json:"type"`
	Package  string `json:"package"`
	Version  string `json:"version,omitempty"`
	Language string `json:"language,omitempty"`
	Href     string `json:"href,omitempty"`
}

// Extensions maps a reverse-domain name to vendor data.
type Extensions map[string]Extension

// Extension is one vendor extension. Data is kept exactly as decoded.
type Extension struct {
	Required bool `json:"required"`
	Data     any  `json:"data"`
}

// Asset is a declared media file and its alternatives.
type Asset struct {
	ID               string              `json:"id"`
	Source           string              `json:"source"`
	MediaType        string              `json:"media_type,omitempty"`
	Title            string              `json:"title,omitempty"`
	Description      string              `json:"description,omitempty"`
	Creator          string              `json:"creator,omitempty"`
	License          string              `json:"license,omitempty"`
	AttributionURL   string              `json:"attribution_url,omitempty"`
	Integrity        string              `json:"integrity,omitempty"`
	Language         string              `json:"language,omitempty"`
	Captions         []LocalizedResource `json:"captions,omitzero"`
	Transcript       *LocalizedResource  `json:"transcript,omitempty"`
	AudioDescription *LocalizedResource  `json:"audio_description,omitempty"`
	Alternates       []Alternate         `json:"alternates,omitzero"`
}

// LocalizedResource is a caption, transcript or audio-description file.
type LocalizedResource struct {
	Source   string `json:"source"`
	Language string `json:"language,omitempty"`
	Kind     string `json:"kind,omitempty"`
}

// Alternate is another rendition of the same asset.
type Alternate struct {
	Source      string `json:"source"`
	Purpose     string `json:"purpose"`
	Language    string `json:"language,omitempty"`
	MediaType   string `json:"media_type,omitempty"`
	Description string `json:"description,omitempty"`
}

// Rubric is a set of criteria for manual evaluation.
type Rubric struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Description string            `json:"description,omitempty"`
	Criteria    []RubricCriterion `json:"criteria"`
}

// RubricCriterion is one row of a rubric.
type RubricCriterion struct {
	ID          string        `json:"id"`
	Description string        `json:"description"`
	Levels      []RubricLevel `json:"levels"`
}

// RubricLevel is one achievement level of a criterion.
type RubricLevel struct {
	ID          string  `json:"id"`
	Description string  `json:"description"`
	Points      float64 `json:"points"`
}

// Chapter is an ordered group of lessons in a course.
type Chapter struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Metadata
	Extensions Extensions `json:"extensions,omitzero"`
	Source     string     `json:"source"` // chapter directory in the package
	Lessons    []Lesson   `json:"lessons"`
}

// Lesson is one .mcf file.
type Lesson struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Metadata
	Rubrics       []Rubric       `json:"rubrics,omitzero"`
	Completion    *Completion    `json:"completion,omitempty"`
	Relationships []Relationship `json:"relationships,omitzero"`
	Extensions    Extensions     `json:"extensions,omitzero"`
	Source        string         `json:"source"` // lesson file in the package
	Activities    []Activity     `json:"activities"`
}

// Completion is either a group (All or Any) or a condition on one activity or
// question of the lesson.
type Completion struct {
	All []Completion `json:"all,omitzero"`
	Any []Completion `json:"any,omitzero"`

	Activity     string   `json:"activity,omitempty"`
	Question     string   `json:"question,omitempty"`
	Requirement  string   `json:"requirement,omitempty"`
	MinimumScore *float64 `json:"minimum_score,omitempty"`
}

// Activity is one activity of a lesson.
//
// Content is the Markdown body. Each question fence in it is replaced by the
// line <div data-mcf-question="ID"></div>, and each question reference by
// <div data-mcf-question-ref="BANK:ID"></div>, so a reader knows where the
// entries of Questions belong. References resolved from a package set are added
// to Questions with SourceReference set.
type Activity struct {
	ID    string `json:"id"`
	Type  string `json:"type"` // notes, practice, assessment or assignment
	Title string `json:"title,omitempty"`
	Metadata
	PassingScore       *float64    `json:"passing_score,omitempty"`
	Randomize          *bool       `json:"randomize,omitempty"`
	QuestionPoolSize   int         `json:"question_pool_size,omitempty"`
	Evaluation         string      `json:"evaluation,omitempty"` // as declared; see EffectiveEvaluation
	Submission         *Submission `json:"submission,omitempty"`
	Rubric             string      `json:"rubric,omitempty"`
	Extensions         Extensions  `json:"extensions,omitzero"`
	Content            string      `json:"content"`
	Questions          []Question  `json:"questions"`
	QuestionReferences []Reference `json:"question_references,omitzero"`

	// Blocks is the body in order, for MCF 1.2 only. In Content a figure or
	// worked example is the line <div data-mcf-figure="ID"></div> or
	// <div data-mcf-steps="ID"></div>.
	Blocks []Block `json:"blocks,omitzero"`
}

// Kinds of Block.
const (
	BlockMarkdown          = "markdown"
	BlockQuestion          = "question"
	BlockQuestionReference = "question_ref"
	BlockFigure            = "figure"
	BlockSteps             = "steps"
)

// Block is one part of an activity body (MCF 1.2-rc.1 appendix A). Kind decides
// which fields are set.
type Block struct {
	Kind     string `json:"kind"`
	Content  string `json:"content,omitempty"`  // markdown
	ID       string `json:"id,omitempty"`       // question
	Bank     string `json:"bank,omitempty"`     // question_ref
	Question string `json:"question,omitempty"` // question_ref

	// Figure and Steps are the authored mappings as JSON, with no defaults added
	// and the fields in authored order. See NewFigure and WorkedExample.
	Figure json.RawMessage `json:"figure,omitempty"`
	Steps  json.RawMessage `json:"steps,omitempty"`

	// Datasets holds the rows of the datasets that a figure reads from CSV
	// files: dataset ID to rows with one entry per declared column, null where a
	// value is missing. With it a figure needs no file to be computed.
	Datasets map[string][][]*float64 `json:"datasets,omitempty"`
}

// Submission is the expected shape of assignment work.
type Submission struct {
	Modes              []string `json:"modes"`
	MinimumFiles       *int     `json:"minimum_files,omitempty"`
	MaximumFiles       *int     `json:"maximum_files,omitempty"`
	AcceptedMediaTypes []string `json:"accepted_media_types,omitzero"`
	MaximumFileSize    *int64   `json:"maximum_file_size,omitempty"`
}

// Question is a question of any type. Type decides which fields are set.
type Question struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Prompt string `json:"prompt"`

	Options   []Option `json:"options,omitzero"`   // multiple_choice, multiple_select
	Premises  []Item   `json:"premises,omitzero"`  // matching
	Responses []Item   `json:"responses,omitzero"` // matching
	Items     []Item   `json:"items,omitzero"`     // ordering

	// Answer holds the types encoding/json uses: string (multiple_choice,
	// short_answer), []any of strings (multiple_select, ordering), bool
	// (true_false), float64 (numeric), map[string]any of strings (matching),
	// string or float64 (expression), []any of rows of string or float64 (matrix)
	// or map[string]any of float64 or bool (manipulative).
	Answer        any            `json:"answer,omitempty"`
	Answers       []string       `json:"answers,omitzero"`    // short_answer
	Tolerance     any            `json:"tolerance,omitempty"` // numeric, expression, matrix: float64, or map with absolute, relative
	Unit          string         `json:"unit,omitempty"`      // numeric
	Normalization *Normalization `json:"normalization,omitempty"`

	Scoring        string `json:"scoring,omitempty"` // exact (default) or partial
	ReuseResponses *bool  `json:"reuse_responses,omitempty"`

	MinimumWords     int      `json:"minimum_words,omitempty"` // essay, open_response
	MinimumSentences int      `json:"minimum_sentences,omitempty"`
	Keywords         []string `json:"keywords,omitzero"`
	MinimumKeywords  int      `json:"minimum_keywords,omitempty"`
	Rubric           string   `json:"rubric,omitempty"` // essay

	// The remaining type-specific fields are new in MCF 1.2.
	Figure        string              `json:"figure,omitempty"`        // ID of a figure of the lesson
	FeedbackCases []FeedbackCase      `json:"feedback_cases,omitzero"` // numeric, short_answer, expression, matrix
	Variables     []Variable          `json:"variables,omitzero"`      // expression
	Equivalence   string              `json:"equivalence,omitempty"`   // expression: exact (default) or constant
	RowLabels     []string            `json:"row_labels,omitzero"`     // matrix
	ColumnLabels  []string            `json:"column_labels,omitzero"`  // matrix
	Checks        []Check             `json:"checks,omitzero"`         // manipulative
	Columns       []ObservationColumn `json:"columns,omitzero"`        // observation
	MinimumRows   int                 `json:"minimum_rows,omitempty"`  // observation; 0 means 1
	Language      string              `json:"language,omitempty"`      // code
	Starter       string              `json:"starter,omitempty"`       // code
	Solution      string              `json:"solution,omitempty"`      // code
	Tests         []CodeTest          `json:"tests,omitzero"`          // code

	Hint             string     `json:"hint,omitempty"`
	Explanation      string     `json:"explanation,omitempty"`
	Points           float64    `json:"points"`
	Required         bool       `json:"required"`
	Evaluation       string     `json:"evaluation,omitempty"` // always set for MCF 1.1
	LearningOutcomes []string   `json:"learning_outcomes,omitzero"`
	Extensions       Extensions `json:"extensions,omitzero"`
	SourceReference  *Reference `json:"source_reference,omitempty"`

	figure *Figure // see SetFigure
}

// FeedbackCase is feedback for one typical error. Answer has the form of the
// question's own answer, and Tolerance defaults to the question's.
type FeedbackCase struct {
	Answer    any    `json:"answer"`
	Tolerance any    `json:"tolerance,omitempty"`
	Feedback  string `json:"feedback"`
}

// Variable is a variable of an expression question and the range in which it is
// tested.
type Variable struct {
	ID      string  `json:"id"`
	Minimum float64 `json:"minimum"`
	Maximum float64 `json:"maximum"`
	Integer bool    `json:"integer,omitempty"`
}

// Check is one condition of a manipulative question. Expression is a string or
// a bool.
type Check struct {
	Expression any      `json:"expression"`
	Feedback   string   `json:"feedback,omitempty"`
	Weight     *float64 `json:"weight,omitempty"`
}

// ObservationColumn is one column of an observation question. Expression is a
// string, a float64 or nil.
type ObservationColumn struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Type       string `json:"type,omitempty"` // number (default) or text
	Unit       string `json:"unit,omitempty"`
	Expression any    `json:"expression,omitempty"`
}

// CodeTest is one documented test of a code question.
type CodeTest struct {
	Input       *string `json:"input,omitempty"`
	Expected    string  `json:"expected"`
	Description string  `json:"description,omitempty"`
}

// WorkedExample is the content of a steps block (MCF 1.2-rc.1 section 31).
type WorkedExample struct {
	ID           string     `json:"id"`
	Title        string     `json:"title"`
	Introduction string     `json:"introduction,omitempty"`
	Steps        []Step     `json:"steps"`
	Conclusion   string     `json:"conclusion,omitempty"`
	Extensions   Extensions `json:"extensions,omitzero"`
}

// Step is one step of a worked example. Check is formative and never scored.
type Step struct {
	ID      string      `json:"id"`
	Title   string      `json:"title,omitempty"`
	Content string      `json:"content"`
	Hint    string      `json:"hint,omitempty"`
	Check   *Question   `json:"check,omitempty"`
	Figure  *StepFigure `json:"figure,omitempty"`
}

// StepFigure names a figure of the lesson and the parameter values, float64 or
// bool, with which a step shows it.
type StepFigure struct {
	ID  string         `json:"id"`
	Set map[string]any `json:"set"`
}

// WorkedExample decodes a steps block.
func (b *Block) WorkedExample() (*WorkedExample, error) {
	if b.Kind != BlockSteps {
		return nil, fmt.Errorf("mcf: a %s block is not a worked example", b.Kind)
	}
	example := new(WorkedExample)
	if err := json.Unmarshal(b.Steps, example); err != nil {
		return nil, err
	}
	for i := range example.Steps {
		if check := example.Steps[i].Check; check != nil {
			check.Points, check.Required, check.Evaluation = 1, true, EvaluationAutomatic
		}
	}
	return example, nil
}

// Option is one choice of a multiple_choice or multiple_select question.
type Option struct {
	ID       string   `json:"id"`
	Text     string   `json:"text"`
	Feedback string   `json:"feedback,omitempty"`
	Weight   *float64 `json:"weight,omitempty"`
}

// Item is one entry of a matching or ordering question.
type Item struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Feedback string `json:"feedback,omitempty"`
}

// Normalization controls short_answer comparison. Nil fields mean the default.
type Normalization struct {
	Trim               *bool  `json:"trim,omitempty"`
	CaseSensitive      *bool  `json:"case_sensitive,omitempty"`
	CollapseWhitespace *bool  `json:"collapse_whitespace,omitempty"`
	Unicode            string `json:"unicode,omitempty"`
}

// Reference points at a question in a question-bank package.
type Reference struct {
	Bank       string     `json:"bank"`
	Question   string     `json:"question"`
	Extensions Extensions `json:"extensions,omitzero"`
}

// Bank holds the header of a question bank's entry file.
type Bank struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Description string     `json:"description,omitempty"`
	Extensions  Extensions `json:"extensions,omitzero"`
}

// AllLessons returns the lessons of a course, module or lesson package in
// declared order. The pointers refer into p.
func (p *Package) AllLessons() []*Lesson {
	var lessons []*Lesson
	for i := range p.Chapters {
		for j := range p.Chapters[i].Lessons {
			lessons = append(lessons, &p.Chapters[i].Lessons[j])
		}
	}
	for i := range p.Lessons {
		lessons = append(lessons, &p.Lessons[i])
	}
	if p.Lesson != nil {
		lessons = append(lessons, p.Lesson)
	}
	return lessons
}

// EffectiveEvaluation returns the declared evaluation mode, or the one derived
// by MCF 1.1 section 13.1 once question references are resolved.
func (a *Activity) EffectiveEvaluation() string {
	if a.Evaluation != "" {
		return a.Evaluation
	}
	switch a.Type {
	case "notes":
		return EvaluationUngraded
	case "assignment":
		return EvaluationManual
	}
	mode := EvaluationAutomatic
	for i := range a.Questions {
		if !a.Questions[i].Required {
			continue
		}
		switch a.Questions[i].mode() {
		case EvaluationManual:
			return EvaluationManual
		case EvaluationCompletion:
			mode = EvaluationCompletion
		}
	}
	return mode
}

// mode returns the question's evaluation mode, supplying the default that MCF
// 1.0 source leaves out of the model.
func (q *Question) mode() string {
	if q.Evaluation != "" {
		return q.Evaluation
	}
	return defaultEvaluation(q.Type, q.MinimumWords > 0 || q.MinimumSentences > 0 || len(q.Keywords) > 0 || q.MinimumKeywords > 0)
}

func defaultEvaluation(questionType string, completionFields bool) string {
	switch questionType {
	case "essay":
		return EvaluationManual
	case "open_response":
		if completionFields {
			return EvaluationCompletion
		}
		return EvaluationUngraded
	case "observation":
		return EvaluationCompletion
	case "code":
		return EvaluationManual
	}
	return EvaluationAutomatic
}
