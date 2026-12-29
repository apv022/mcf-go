package mcf

// CapabilityDocument is a capability declaration (MCF 1.1 section 20).
type CapabilityDocument struct {
	MCFCapabilities string         `json:"mcf_capabilities"`
	Implementation  Implementation `json:"implementation"`
	MCFVersions     []string       `json:"mcf_versions"`
	Conformance     []string       `json:"conformance"`
	PackageKinds    []string       `json:"package_kinds"`
	QuestionTypes   []string       `json:"question_types"`
	ActivityTypes   []string       `json:"activity_types"`
	Features        []string       `json:"features"`
	Extensions      []string       `json:"extensions"`
}

// Implementation names an implementation and its version.
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Capabilities describes what this version of the library supports. The tests
// behind each claimed conformance class are listed in docs/CONFORMANCE.md.
func Capabilities() CapabilityDocument {
	current := editions["1.1"]
	return CapabilityDocument{
		MCFCapabilities: "1.1",
		Implementation:  Implementation{"mcf-go", Version},
		MCFVersions:     []string{"1.0", "1.1"},
		Conformance:     []string{"validator", "reader", "writer", "package_reader", "full"},
		PackageKinds:    []string{KindCourse, KindModule, KindLesson, KindQuestionBank, KindAssetCollection},
		QuestionTypes:   current.questionTypes,
		ActivityTypes:   current.activityTypes,
		Features:        []string{"archive", "accessibility_assets", "completion", "localization", "rubrics", "question_banks"},
		Extensions:      []string{},
	}
}

// Versions lists the versions of the format that Parse reads.
func Versions() []string { return sortedKeys(editions) }

// CandidateCapabilities describes the support for the release candidate of MCF
// 1.2. Nobody can claim conformance to it, so it names no conformance class. Of
// the features that MCF 1.2 adds, it lists those that work in an exported page;
// figures do so only in a build that contains reader/figures.js. The library
// judges the answers to every question type.
func CandidateCapabilities() CapabilityDocument {
	c := Capabilities()
	c.MCFCapabilities, c.MCFVersions, c.Conformance = Candidate, Versions(), []string{}
	c.QuestionTypes = editions[Candidate].questionTypes
	c.Features = append(c.Features, "feedback_cases", "steps")
	if figureScript() != "" {
		c.Features = append(c.Features, "figure", "figure.plot", "figure.diagram", "figure.space", "figure.flow", "figure.timeline", "figure.circuit", "figure.table", "figure.model", "figure.data")
	}
	return c
}
