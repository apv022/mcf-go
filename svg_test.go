package mcf

import (
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// checkSVG parses a drawing and fails on anything active or broken.
func checkSVG(t testing.TB, name string, svg []byte) {
	t.Helper()
	decoder := xml.NewDecoder(strings.NewReader(string(svg)))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		element, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch element.Name.Local {
		case "svg", "rect", "g", "path", "circle", "text", "tspan", "clipPath", "image":
		default:
			t.Fatalf("%s: element %s", name, element.Name.Local)
		}
		for _, attribute := range element.Attr {
			if strings.HasPrefix(attribute.Name.Local, "on") || attribute.Name.Local == "href" && !strings.HasPrefix(attribute.Value, "data:image/") {
				t.Fatalf("%s: attribute %s=%q", name, attribute.Name.Local, attribute.Value)
			}
		}
	}
	for _, bad := range []string{"NaN", "Inf", "%!", "INK"} {
		if strings.Contains(string(svg), bad) {
			t.Errorf("%s contains %s", name, bad)
		}
	}
}

// TestDrawings draws every valid figure of the corpus. MCF_DRAWINGS names a
// directory to keep the drawings in.
func TestDrawings(t *testing.T) {
	keep := os.Getenv("MCF_DRAWINGS")
	draw := func(name string, f *Figure) {
		svg := f.SVG()
		if svg == nil {
			t.Errorf("%s is not drawn", name)
			return
		}
		checkSVG(t, name, svg)
		if keep != "" {
			if err := os.WriteFile(filepath.Join(keep, name+".svg"), svg, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	src, err := OpenDir(candidateCorpus + "/courses/interactive-showcase")
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	result := mustParse(t, src, Options{})
	for _, lesson := range result.Package.AllLessons() {
		figures, err := lesson.Figures()
		if err != nil {
			t.Fatal(err)
		}
		for id, f := range figures {
			draw("course-"+id, f)
		}
	}
	r := &candidateRun{conformanceRun: conformanceRun{ctx: t.Context(), spec: os.DirFS(candidateCorpus)}}
	for _, file := range []string{"figure-cases.yaml", "limit-cases.json", "model-cases.json", "mark-cases.yaml"} {
		cases, err := r.load("conformance/1.2/" + file)
		if err != nil {
			t.Fatal(err)
		}
		for i, c := range cases.get("cases").list() {
			if valid := c.get("valid"); c.has("expected") || valid != nil && !valid.bool {
				continue
			}
			f, err := r.figure(c.get("figure"))
			if err != nil {
				t.Fatal(err)
			}
			draw(strings.TrimSuffix(file, filepath.Ext(file))+"-"+caseName(c, i), f)
		}
	}
}

// TestLabelsKeepApart places several names at one point of a picture.
func TestLabelsKeepApart(t *testing.T) {
	d := &drawing{}
	p := &plane{left: 10, top: 10, right: 350, bottom: 200}
	for range 6 {
		d.placeLabel(p, point{180, 100}, plainRuns("the same place"))
	}
	for i, a := range d.taken {
		for _, b := range d.taken[:i] {
			if a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom {
				t.Errorf("%v covers %v", a, b)
			}
		}
	}
}
