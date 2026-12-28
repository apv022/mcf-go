package mcf_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"testing/fstest"

	mcf "github.com/apv022/mcf-go"
)

// Open a package, stop at problems, and walk its content.
func Example() {
	src, err := mcf.OpenFile("testdata/spec/courses/minimal") // or course.mcf.zip
	if err != nil {
		log.Fatal(err)
	}
	defer src.Close()
	result, err := mcf.Parse(context.Background(), src, mcf.Options{})
	if err != nil {
		log.Fatal(err) // the files could not be read
	}
	for _, d := range result.Diagnostics {
		fmt.Println(d)
	}
	if !result.Valid {
		return
	}
	fmt.Println(result.Package.Title)
	for _, lesson := range result.Package.AllLessons() {
		for _, activity := range lesson.Activities {
			fmt.Printf("%s: %s, %d question(s)\n", lesson.Title, activity.Type, len(activity.Questions))
		}
	}
	// Output:
	// Minimal MCF Course
	// Welcome: notes, 0 question(s)
}

// Problems in a package are data, not an error.
func ExampleDiagnostic() {
	src := mcf.OpenFS(fstest.MapFS{
		"manifest.yaml": {Data: []byte("mcf: '1.1'\nkind: lesson\nid: demo\ntitle: Demo\nlanguage: en_US\nentry: lesson.mcf\n")},
	}, "demo")
	result, err := mcf.Parse(context.Background(), src, mcf.Options{})
	if err != nil {
		log.Fatal(err)
	}
	for _, d := range result.Diagnostics {
		fmt.Println(d.Code, d.File, d.Line, d.Column)
	}
	// Output:
	// MCF_LANGUAGE_INVALID manifest.yaml 5 11
	// MCF_FILE_MISSING manifest.yaml 6 8
}

// Judge one answer. The question may also come from stored JSON.
func ExampleEvaluate() {
	var question mcf.Question
	err := json.Unmarshal([]byte(`{
		"id": "primes", "type": "multiple_select", "prompt": "Which are prime?", "points": 2, "scoring": "partial",
		"options": [{"id": "two", "text": "2"}, {"id": "four", "text": "4"}, {"id": "five", "text": "5"}],
		"answer": ["two", "five"]
	}`), &question)
	if err != nil {
		log.Fatal(err)
	}
	result, err := mcf.Evaluate(&question, json.RawMessage(`["two"]`))
	if err != nil {
		log.Fatal(err) // not an answer to this question
	}
	fmt.Println(*result.Correct, *result.Earned, "of", result.Available)
	// Output: false 1 of 2
}

// A course and its question bank are parsed as a closed set.
func ExampleOptions_packages() {
	bank := mcf.OpenFS(fstest.MapFS{
		"manifest.yaml":  {Data: []byte("mcf: '1.1'\nkind: question_bank\nid: org.example.bank\ntitle: Bank\nlanguage: en\nentry: questions.yaml\n")},
		"questions.yaml": {Data: []byte("id: bank\ntitle: Bank\nquestions:\n  - {id: sum, type: numeric, prompt: 'What is 2 + 2?', answer: 4}\n")},
	}, "bank")
	lesson := mcf.OpenFS(fstest.MapFS{
		"manifest.yaml": {Data: []byte("mcf: '1.1'\nkind: lesson\nid: org.example.lesson\ntitle: Lesson\nlanguage: en\nentry: lesson.mcf\nrelationships:\n  - {type: requires, package: org.example.bank}\n")},
		"lesson.mcf":    {Data: []byte("---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: practice\nid: warm-up\n:::\n```mcf-question-ref\nbank: org.example.bank\nquestion: sum\n```\n:::mcf-end\n")},
	}, "lesson")
	result, err := mcf.Parse(context.Background(), lesson, mcf.Options{Packages: []mcf.Source{bank}})
	if err != nil {
		log.Fatal(err)
	}
	question := result.Package.Lesson.Activities[0].Questions[0]
	fmt.Println(question.Key(), question.Prompt)
	// Output: org.example.bank:sum What is 2 + 2?
}

// Pack a directory. Packing the same files again gives the same bytes.
func ExamplePack() {
	src, err := mcf.OpenDir("testdata/spec/courses/minimal")
	if err != nil {
		log.Fatal(err)
	}
	defer src.Close()
	var archive bytes.Buffer
	if err := mcf.Pack(src, &archive); err != nil {
		log.Fatal(err)
	}
	result, err := mcf.Parse(context.Background(), mcf.OpenZip(bytes.NewReader(archive.Bytes()), int64(archive.Len()), "minimal.mcf.zip"), mcf.Options{})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(result.Valid)
	// Output: true
}

// Turn rich content into HTML that is safe to show. TeX is left for a renderer
// in the page.
func ExampleRender() {
	fmt.Print(mcf.Render(`Let $a_1 < 2$. <script>alert(1)</script>`, mcf.RenderOptions{}))
	// Output: <p>Let <span class="math">a_1 &lt; 2</span>. </p>
}
