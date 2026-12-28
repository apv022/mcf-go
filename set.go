package mcf

// member is one package of a closed set with the parser that read it, which
// knows where things are and under what name to report them.
type member struct {
	pkg *Package
	p   *parser
}

// questionBank finds the questions of one bank package by ID.
type questionBank map[string]*Question

// resolveSet checks a closed package set and copies referenced bank questions
// into the activities that use them. set[0] is the package being parsed.
func resolveSet(set []member) {
	type identity struct{ id, version string }
	byIdentity := map[identity]*Package{}
	byID := map[string]*Package{} // first with this ID
	bankByID := map[string]*Package{}
	for _, m := range set {
		key := identity{m.pkg.ID, m.pkg.Version}
		if byIdentity[key] != nil {
			m.p.reportAt("MCF_PACKAGE_ID_COLLISION", manifestFile, m.p.idAt.line, m.p.idAt.column, m.pkg.ID,
				"two packages in the set have the ID %s and version %s", m.pkg.ID, quoteVersion(m.pkg.Version))
			return
		}
		byIdentity[key] = m.pkg
		if byID[m.pkg.ID] == nil {
			byID[m.pkg.ID] = m.pkg
		}
		if m.pkg.Kind == KindQuestionBank && bankByID[m.pkg.ID] == nil {
			bankByID[m.pkg.ID] = m.pkg
		}
	}
	questions := map[*Package]questionBank{}
	for _, m := range set {
		required := map[string]*Package{}
		for i, relationship := range m.pkg.Relationships {
			if relationship.Type != "requires" {
				continue
			}
			found := byIdentity[identity{relationship.Package, relationship.Version}]
			if relationship.Version == "" {
				found = byID[relationship.Package]
			}
			if found == nil {
				wanted := relationship.Package
				if relationship.Version != "" {
					wanted += " version " + quoteVersion(relationship.Version)
				}
				at := m.p.relationshipsAt[i]
				m.p.reportAt("MCF_RELATIONSHIP_UNRESOLVED", manifestFile, at.line, at.column, m.pkg.ID, "required package %s is not in the package set", wanted)
			} else if required[relationship.Package] == nil {
				required[relationship.Package] = found
			}
		}
		for _, lesson := range m.pkg.AllLessons() {
			for i := range lesson.Activities {
				activity := &lesson.Activities[i]
				for j := range activity.QuestionReferences {
					reference := &activity.QuestionReferences[j]
					bank := required[reference.Bank]
					if bank == nil {
						bank = bankByID[reference.Bank]
					}
					if bank != nil && questions[bank] == nil {
						questions[bank] = questionBank{}
						for k := range bank.Questions {
							questions[bank][bank.Questions[k].ID] = &bank.Questions[k]
						}
					}
					found := questions[bank][reference.Question]
					if found == nil {
						at := m.p.referencesAt[referenceKey{lesson.Source, activity.ID, j}]
						m.p.reportAt("MCF_QUESTION_BANK_REFERENCE_UNRESOLVED", lesson.Source, at.line, at.column, activity.ID,
							"question %s of bank %s is not in the package set", reference.Question, reference.Bank)
						continue
					}
					question := *found
					source := *reference
					question.SourceReference = &source
					activity.Questions = append(activity.Questions, question)
				}
			}
		}
	}
}

// reportUnresolved tells the caller what a single-package run could not check.
// MCF 1.1 section 7 lets this be unavailable rather than invalid.
func reportUnresolved(m member) {
	const unavailable = "MCF_REMOTE_RESOURCE_UNAVAILABLE"
	for i, relationship := range m.pkg.Relationships {
		if relationship.Type == "requires" {
			at := m.p.relationshipsAt[i]
			m.p.reportAt(unavailable, manifestFile, at.line, at.column, m.pkg.ID, "required package %s was not supplied, so it was not checked", relationship.Package)
		}
	}
	for _, lesson := range m.pkg.AllLessons() {
		for _, activity := range lesson.Activities {
			for i, reference := range activity.QuestionReferences {
				at := m.p.referencesAt[referenceKey{lesson.Source, activity.ID, i}]
				m.p.reportAt(unavailable, lesson.Source, at.line, at.column, activity.ID,
					"question %s of bank %s was not resolved because no package set was given", reference.Question, reference.Bank)
			}
		}
	}
}

func quoteVersion(version string) string {
	if version == "" {
		return "(none)"
	}
	return `"` + version + `"`
}
