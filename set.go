package mcf

import "slices"

// resolveSet checks a closed package set and copies referenced bank questions
// into the activities that use them. set[0] is the package being parsed.
func resolveSet(set []*Package, diags *collector) {
	report := func(code, file, object, message string) {
		diags.add(Diagnostic{Code: code, File: file, ObjectID: object, Message: message})
	}
	for i, pkg := range set {
		for _, other := range set[:i] {
			if other.ID == pkg.ID && other.Version == pkg.Version {
				report("MCF_PACKAGE_ID_COLLISION", manifestFile, pkg.ID, "two packages in the set have the ID "+pkg.ID+" and version "+quoteVersion(pkg.Version))
				return
			}
		}
	}
	for _, pkg := range set {
		banks := map[string]*Package{}
		for _, relationship := range pkg.Relationships {
			if relationship.Type != "requires" {
				continue
			}
			at := slices.IndexFunc(set, func(p *Package) bool {
				return p.ID == relationship.Package && (relationship.Version == "" || relationship.Version == p.Version)
			})
			if at < 0 {
				message := "required package " + relationship.Package
				if relationship.Version != "" {
					message += " version " + quoteVersion(relationship.Version)
				}
				report("MCF_RELATIONSHIP_UNRESOLVED", manifestFile, pkg.ID, message+" is not in the package set")
			} else if banks[relationship.Package] == nil {
				banks[relationship.Package] = set[at]
			}
		}
		for _, lesson := range pkg.AllLessons() {
			for i := range lesson.Activities {
				activity := &lesson.Activities[i]
				for _, reference := range activity.QuestionReferences {
					bank := banks[reference.Bank]
					if bank == nil {
						if at := slices.IndexFunc(set, func(p *Package) bool { return p.ID == reference.Bank && p.Kind == KindQuestionBank }); at >= 0 {
							bank = set[at]
						}
					}
					found := -1
					if bank != nil {
						found = slices.IndexFunc(bank.Questions, func(q Question) bool { return q.ID == reference.Question })
					}
					if found < 0 {
						report("MCF_QUESTION_BANK_REFERENCE_UNRESOLVED", lesson.Source, activity.ID, "question "+reference.Question+" of bank "+reference.Bank+" is not in the package set")
						continue
					}
					question := bank.Questions[found]
					question.SourceReference = &reference
					activity.Questions = append(activity.Questions, question)
				}
			}
		}
	}
}

// reportUnresolved tells the caller what a single-package run could not check.
// MCF 1.1 section 7 lets this be unavailable rather than invalid.
func reportUnresolved(pkg *Package, diags *collector) {
	for _, relationship := range pkg.Relationships {
		if relationship.Type == "requires" {
			diags.add(Diagnostic{Code: "MCF_REMOTE_RESOURCE_UNAVAILABLE", File: manifestFile, ObjectID: pkg.ID,
				Message: "required package " + relationship.Package + " was not supplied, so it was not checked"})
		}
	}
	for _, lesson := range pkg.AllLessons() {
		for _, activity := range lesson.Activities {
			for _, reference := range activity.QuestionReferences {
				diags.add(Diagnostic{Code: "MCF_REMOTE_RESOURCE_UNAVAILABLE", File: lesson.Source, ObjectID: activity.ID,
					Message: "question " + reference.Question + " of bank " + reference.Bank + " was not resolved because no package set was given"})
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
