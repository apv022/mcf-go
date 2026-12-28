package mcf

import "maps"

// This file checks worked examples (MCF 1.2-rc.1 section 31) and what the
// question types of MCF 1.2 need beyond their schema.

const stepsInvalid = "MCF_STEPS_INVALID"

// steps checks one steps fence. It returns nil when the block cannot be part of
// the model.
func (p *parser) steps(b block, scope *lessonScope) *Block {
	n := p.blockSource(b, scope, stepsInvalid)
	if n == nil {
		return nil
	}
	return p.stepsBlock(n, scope)
}

func (p *parser) stepsBlock(n *node, scope *lessonScope) *Block {
	file, id := scope.file, n.get("id").text()
	before := p.errors
	p.validate(p.edition.schema("steps"), n, stepsInvalid, file, id)
	steps := n.get("steps").list()
	if len(steps) > maxSteps {
		p.report(limitExceeded, file, n.get("steps"), id, "%d steps are more than the limit of %d", len(steps), maxSteps)
	}
	if p.errors > before {
		scope.blockIDs[id] = true
		return nil
	}
	p.uniqueBlockID(n, scope)
	if p.extensions(n, file, id) {
		return nil
	}
	p.uniqueIDs(steps, "MCF_ID_DUPLICATE", file, id, "step")
	for _, name := range []string{"title", "introduction", "conclusion"} {
		p.richText(n.get(name), file, id)
	}
	for _, step := range steps {
		for _, name := range []string{"title", "content", "hint"} {
			p.richText(step.get(name), file, id)
		}
		if check := step.get("check"); check != nil {
			if name := check.get("id").text(); name != "" && !scope.questions[name] {
				scope.checks[name] = true
			}
			p.question(check, file, scope.questions, scope)
		}
		if figure := step.get("figure"); figure != nil {
			scope.later = append(scope.later, func() { p.stepFigure(figure, scope, id) })
		}
	}
	return &Block{Kind: BlockSteps, ID: id, Steps: n.json()}
}

// stepFigure checks the figure that a step shows.
func (p *parser) stepFigure(n *node, scope *lessonScope, object string) {
	f, ok := p.referredFigure(n.get("id"), scope, scope.file, object)
	if !ok || f == nil {
		return
	}
	set := n.get("set")
	for i, k := range set.keys {
		value := set.items[i]
		parameter := f.parameter(k.name)
		if parameter == nil {
			p.reportAt(figureUnresolved, scope.file, k.line, k.column, object, "the figure %s has no parameter %q", f.id, clip(k.name))
			continue
		}
		if v, ok := parameter.parameterValue(value.value()); !ok || !parameter.accepts(v) {
			p.report(stepsInvalid, scope.file, value, object, "the parameter %s cannot have this value", k.name)
		}
	}
}

// referredFigure looks up a figure of the lesson. ok is false when it does not
// exist, and the figure is nil when it exists but its shape is at fault.
func (p *parser) referredFigure(n *node, scope *lessonScope, file, object string) (f *Figure, ok bool) {
	if scope != nil {
		if f, ok := scope.figures[n.text()]; ok {
			return f, true
		}
		if scope.figuresUnknown {
			return nil, false // it may be the one that could not be read
		}
	}
	where := "in this lesson"
	if scope == nil {
		where = "for a question of a question bank"
	}
	p.report(figureUnresolved, file, n, object, "there is no figure %q %s", clip(n.text()), where)
	return nil, false
}

// questionLimits checks the shape rules and limits of the question types of MCF
// 1.2 that the schema does not contain.
func (p *parser) questionLimits(n *node, kind, file, id string) {
	const invalid = "MCF_QUESTION_FIELDS_INVALID"
	limit := func(list *node, most int, what string) {
		if len(list.list()) > most {
			p.report(limitExceeded, file, list, id, "%d %s are more than the limit of %d", len(list.items), what, most)
		}
	}
	switch kind {
	case "expression":
		variables := n.get("variables")
		limit(variables, maxVariables, "variables")
		for _, variable := range variables.list() {
			low, ok := variable.get("minimum").number()
			high, also := variable.get("maximum").number()
			if ok && also && low >= high {
				p.report(invalid, file, variable.get("maximum"), id, "maximum must be above minimum")
			}
		}
	case "matrix":
		rows := n.get("answer").list()
		limit(n.get("answer"), maxMatrixSide, "rows")
		columns := 0
		if len(rows) > 0 {
			columns = len(rows[0].list())
			limit(rows[0], maxMatrixSide, "columns")
		}
		// grid checks that a matrix has the shape of the first one.
		grid := func(rows []*node, height int) {
			for _, row := range rows {
				if row.kind == kindList && len(row.items) != columns {
					p.report(invalid, file, row, id, "this row has %d entries, the first row of the answer %d", len(row.items), columns)
					return
				}
			}
			if len(rows) != height && len(rows) > 0 {
				p.report(invalid, file, rows[0], id, "this matrix has %d row(s), the answer %d", len(rows), height)
			}
		}
		grid(rows, len(rows))
		for _, c := range n.get("feedback_cases").list() {
			grid(c.get("answer").list(), len(rows))
		}
		for _, labels := range []struct {
			name string
			want int
		}{{"row_labels", len(rows)}, {"column_labels", columns}} {
			if list := n.get(labels.name); list != nil && list.kind == kindList && len(list.items) != labels.want {
				p.report(invalid, file, list, id, "%s has %d entries for %d", labels.name, len(list.items), labels.want)
			}
		}
		if tolerance := n.get("tolerance"); tolerance.has("relative") && !tolerance.has("absolute") {
			for _, row := range rows {
				for _, entry := range row.list() {
					if entry.kind == kindNumber && entry.num == 0 {
						p.report(invalid, file, tolerance, id, "an entry of zero cannot use relative tolerance alone")
						return
					}
				}
			}
		}
	case "manipulative":
		limit(n.get("checks"), maxChecks, "checks")
	case "observation":
		limit(n.get("columns"), maxObservedColumns, "columns")
	}
}

// questionMeaning runs the stages of section 37.1 that need the figures of the
// lesson: references to them, expressions, and rules that need evaluation.
// Faulty says that an earlier stage already found something.
func (p *parser) questionMeaning(n *node, q *Question, file string, scope *lessonScope, faulty bool) {
	const invalid = "MCF_QUESTION_FIELDS_INVALID"
	if p.err != nil {
		return
	}
	var f *Figure
	if reference := n.get("figure"); reference != nil {
		var ok bool
		if f, ok = p.referredFigure(reference, scope, file, q.ID); !ok {
			return
		}
	}
	if q.Type == "manipulative" && f != nil {
		answer := n.get("answer")
		for i, k := range answer.keys {
			parameter := f.parameter(k.name)
			if parameter == nil {
				p.reportAt(figureUnresolved, file, k.line, k.column, q.ID, "the figure %s has no parameter %q", f.id, clip(k.name))
				faulty = true
			} else if v, ok := parameter.parameterValue(answer.items[i].value()); !ok || !parameter.settable(v) {
				p.report(invalid, file, answer.items[i], q.ID, "%s cannot be set to this value", k.name)
				faulty = true
			}
		}
	}
	if faulty {
		return
	}
	compiled, faults := compileQuestion(n, q, f)
	for _, problem := range faults {
		if problem.message != "" {
			p.report(problem.code, file, problem.at, q.ID, "%s", problem.message)
		}
	}
	if len(faults) > 0 || compiled == nil {
		return
	}
	if p.work < 0 {
		return // reported when the work was used up
	}
	compiled.work = p.work
	for _, problem := range compiled.validate() {
		p.report(problem.code, file, problem.at, q.ID, "%s", problem.message)
	}
	if p.work = compiled.work; p.work < 0 {
		p.report("MCF_SECURITY_POLICY_REJECTED", file, n, q.ID, "evaluating the questions of this package needs too much work")
	}
}

// Figures compiles the figures of a lesson, by ID. See NewFigure for errors.
func (l *Lesson) Figures() (map[string]*Figure, error) {
	figures := map[string]*Figure{}
	for i := range l.Activities {
		for j := range l.Activities[i].Blocks {
			if b := &l.Activities[i].Blocks[j]; b.Kind == BlockFigure {
				f, err := NewFigure(b)
				if err != nil {
					return nil, err
				}
				figures[f.id] = f
			}
		}
	}
	return figures, nil
}

// LinkFigures gives the questions of a lesson their figures, which judging a
// manipulative question needs. Parse does this itself; a lesson that was decoded
// from JSON needs the call.
func (l *Lesson) LinkFigures() error {
	figures, err := l.Figures()
	if err != nil {
		return err
	}
	for i := range l.Activities {
		for j := range l.Activities[i].Questions {
			q := &l.Activities[i].Questions[j]
			q.SetFigure(figures[q.Figure])
		}
	}
	return nil
}

// SetFigure gives a question the figure that it names, for example the check of
// a worked example. See LinkFigures.
func (q *Question) SetFigure(f *Figure) { q.figure = f }

// Features lists what a reader needs for this package (MCF 1.2-rc.1 section
// 33.1): the question types, and the features beyond questions.
func (p *Package) Features() (questionTypes, features []string) {
	types, names := map[string]bool{}, map[string]bool{}
	for i := range p.Questions {
		p.Questions[i].features(types, names)
	}
	for _, lesson := range p.AllLessons() {
		questionTypes, features := lesson.Features()
		maps.Copy(types, setOf(questionTypes))
		maps.Copy(names, setOf(features))
	}
	return sortedKeys(types), sortedKeys(names)
}

func (q *Question) features(types, names map[string]bool) {
	types[q.Type] = true
	if len(q.FeedbackCases) > 0 {
		names["feedback_cases"] = true
	}
}

// Features lists what a reader needs for this lesson. See Package.Features.
func (l *Lesson) Features() (questionTypes, features []string) {
	types, names := map[string]bool{}, map[string]bool{}
	for i := range l.Activities {
		for j := range l.Activities[i].Questions {
			l.Activities[i].Questions[j].features(types, names)
		}
		for j := range l.Activities[i].Blocks {
			switch b := &l.Activities[i].Blocks[j]; b.Kind {
			case BlockFigure:
				if n, err := blockNode(b.Figure); err == nil {
					maps.Copy(names, setOf(figureFeatures(n)))
				}
			case BlockSteps:
				names["steps"] = true
				example, err := b.WorkedExample()
				if err != nil {
					continue
				}
				for k := range example.Steps {
					if check := example.Steps[k].Check; check != nil {
						check.features(types, names)
					}
				}
			}
		}
	}
	return sortedKeys(types), sortedKeys(names)
}

// Fallbacks lists the IDs of the figures, worked examples and questions that a
// reader with these question types and features has to show in their static form
// (MCF 1.2-rc.1 section 33.2), in the order of the lesson.
func (l *Lesson) Fallbacks(questionTypes, features []string) []string {
	types, names := setOf(questionTypes), setOf(features)
	figures := map[string]bool{} // figure ID to whether it works
	var list []string
	question := func(q *Question) {
		needsFigure := q.Type == "manipulative"
		for _, column := range q.Columns {
			needsFigure = needsFigure || column.Expression != nil
		}
		if works, known := figures[q.Figure]; !types[q.Type] || needsFigure && known && !works {
			list = append(list, q.ID)
		}
	}
	blocks := func(visit func(a *Activity, b *Block)) {
		for i := range l.Activities {
			for j := range l.Activities[i].Blocks {
				visit(&l.Activities[i], &l.Activities[i].Blocks[j])
			}
		}
	}
	blocks(func(_ *Activity, b *Block) {
		if b.Kind != BlockFigure {
			return
		}
		if n, err := blockNode(b.Figure); err == nil {
			works := true
			for _, feature := range figureFeatures(n) {
				works = works && names[feature]
			}
			figures[n.get("id").text()] = works
		}
	})
	blocks(func(a *Activity, b *Block) {
		switch b.Kind {
		case BlockFigure:
			if n, err := blockNode(b.Figure); err == nil && !figures[n.get("id").text()] {
				list = append(list, n.get("id").text())
			}
		case BlockSteps:
			example, err := b.WorkedExample()
			switch {
			case err != nil:
			case !names["steps"]:
				list = append(list, example.ID)
			default:
				for i := range example.Steps {
					if check := example.Steps[i].Check; check != nil {
						question(check)
					}
				}
			}
		case BlockQuestion:
			for i := range a.Questions {
				if a.Questions[i].SourceReference == nil && a.Questions[i].ID == b.ID {
					question(&a.Questions[i])
				}
			}
		}
	})
	return list
}
