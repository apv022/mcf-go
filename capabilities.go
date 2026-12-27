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
		MCFVersions:     sortedKeys(editions),
		Conformance:     []string{"validator", "reader", "writer", "package_reader", "full"},
		PackageKinds:    []string{KindCourse, KindModule, KindLesson, KindQuestionBank, KindAssetCollection},
		QuestionTypes:   current.questionTypes,
		ActivityTypes:   current.activityTypes,
		Features:        []string{"archive", "accessibility_assets", "completion", "localization", "rubrics", "question_banks"},
		Extensions:      []string{},
	}
}
