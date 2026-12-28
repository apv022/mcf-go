package mcf

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"
)

// benchCourse is the course to measure: MCF_BENCH, or the largest one of the
// corpus.
func benchCourse(b *testing.B) Source {
	b.Helper()
	dir := os.Getenv("MCF_BENCH")
	if dir == "" {
		dir = corpus + "/courses/calculus-i"
	}
	src, err := OpenFile(dir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { src.Close() })
	return src
}

func BenchmarkParse(b *testing.B) {
	src := benchCourse(b)
	for b.Loop() {
		if result := mustParse(b, src, Options{}); !result.Valid {
			b.Fatal(result.Diagnostics)
		}
	}
	b.ReportAllocs()
}

func BenchmarkParseArchive(b *testing.B) {
	src := packed(b, benchCourse(b))
	for b.Loop() {
		mustParse(b, src, Options{})
	}
	b.ReportAllocs()
}

func BenchmarkPack(b *testing.B) {
	src := benchCourse(b)
	for b.Loop() {
		if err := Pack(src, io.Discard); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
}

func BenchmarkExport(b *testing.B) {
	src := benchCourse(b)
	files, err := src.FS(context.Background(), Limits{})
	if err != nil {
		b.Fatal(err)
	}
	p := mustParse(b, src, Options{}).Package
	var out bytes.Buffer
	for b.Loop() {
		out.Reset()
		if _, err := Export(context.Background(), p, files, &out); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
}
