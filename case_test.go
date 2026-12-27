package mcf

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// caseManifest is used by cases that leave out manifest.yaml.
const caseManifest = "mcf: '1.1'\nkind: lesson\nid: p\ntitle: P\nlanguage: en\nentry: lesson.mcf\n"

// loadCase reads a testdata/cases file: comment lines, a "want:" line with the
// expected errors as "CODE file:line", then files introduced by "-- name --".
func loadCase(t testing.TB, name string) (files fstest.MapFS, want []string) {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	files = fstest.MapFS{}
	var current *fstest.MapFile
	for _, line := range strings.SplitAfter(string(data), "\n") {
		if strings.HasPrefix(line, "-- ") && strings.HasSuffix(line, " --\n") {
			current = &fstest.MapFile{Mode: 0o644}
			files[line[3:len(line)-4]] = current
		} else if current != nil {
			current.Data = append(current.Data, line...)
		} else if list, ok := strings.CutPrefix(line, "want:"); ok {
			for _, item := range strings.Split(list, ",") {
				if item = strings.TrimSpace(item); item != "" {
					want = append(want, item)
				}
			}
		}
	}
	if files[manifestFile] == nil {
		files[manifestFile] = &fstest.MapFile{Data: []byte(caseManifest), Mode: 0o644}
	}
	return files, want
}

func mustParse(t testing.TB, src Source, opt Options) *Result {
	t.Helper()
	result, err := Parse(context.Background(), src, opt)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func errorsOf(result *Result) []string {
	var got []string
	for _, d := range result.Diagnostics {
		if d.Severity != SeverityError {
			continue
		}
		text := d.Code + " " + d.File
		if d.Line > 0 {
			text += fmt.Sprintf(":%d", d.Line)
		}
		if !slices.Contains(got, text) {
			got = append(got, text)
		}
	}
	return got
}

func TestCases(t *testing.T) {
	names, _ := filepath.Glob("testdata/cases/*.txt")
	if len(names) < 100 {
		t.Fatalf("found only %d cases", len(names))
	}
	for _, name := range names {
		t.Run(strings.TrimSuffix(filepath.Base(name), ".txt"), func(t *testing.T) {
			files, want := loadCase(t, name)
			result := mustParse(t, OpenFS(files, "case"), Options{})
			got := errorsOf(result)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("got  %q\nwant %q\n%v", got, want, result.Diagnostics)
			}
			if result.Valid != (len(want) == 0) || result.Valid != (result.Package != nil) {
				t.Errorf("valid = %v, package = %v", result.Valid, result.Package != nil)
			}
			if result.Valid {
				checkRoundTrip(t, files, result.Package)
			}
		})
	}
}

// checkRoundTrip writes p as source next to its other files, parses that, and
// expects the same model.
func checkRoundTrip(t testing.TB, files fs.FS, p *Package) {
	t.Helper()
	written, err := WriteSource(p)
	if err != nil {
		t.Fatalf("WriteSource: %v", err)
	}
	copied := fstest.MapFS{}
	for name, data := range written {
		copied[name] = &fstest.MapFile{Data: data, Mode: 0o644}
	}
	err = fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || copied[name] != nil {
			return err
		}
		data, err := fs.ReadFile(files, name)
		copied[name] = &fstest.MapFile{Data: data, Mode: 0o644}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	again := mustParse(t, OpenFS(copied, "written"), Options{})
	if !again.Valid {
		t.Fatalf("written source is invalid: %v\n%s", again.Diagnostics, written)
	}
	if before, after := toJSON(t, p), toJSON(t, again.Package); before != after {
		t.Errorf("round trip changed the model\nbefore %s\nafter  %s", before, after)
	}
	rewritten, err := WriteSource(again.Package)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range written {
		if string(rewritten[name]) != string(data) {
			t.Errorf("%s is not written the same way twice", name)
		}
	}
}
