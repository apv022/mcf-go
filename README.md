# mcf-go

A Go library and command-line tool for the [Modular Curriculum Format](https://github.com/apv022/mcf-spec) (MCF), versions 1.0 and
1.1, and the release candidate 1.2-rc.1. It validates packages, compiles them to normalized JSON, judges answers, packs and unpacks `.mcf.zip` archives, writes source,
and exports courses as HTML that works offline. It needs nothing at run time besides itself.

It implements every conformance class of MCF 1.1; [docs/CONFORMANCE.md](docs/CONFORMANCE.md) lists each case of the canonical
corpus that the tests run, and [docs/COMPARISON.md](docs/COMPARISON.md) how it differs from the other implementations.

## Install

```bash
go install github.com/apv022/mcf-go/cmd/mcf-go@latest
```

or build a checkout with `go build ./cmd/mcf-go`. Go 1.27 or later is needed. While there is no tag, `@latest` is the newest commit of
`master`; for another branch give a commit (`@27dcaf6`), because Go does not accept a branch name with a slash.

## Use

```bash
mcf-go validate course/                       # or course.mcf.zip
mcf-go validate --format json course/         # one JSON report for tools
mcf-go inspect course/                        # identity, structure, dependencies
mcf-go compile course/ -o course.json         # normalized model
mcf-go export course/ -o site                 # a folder of pages; open site/index.html
mcf-go export course/ -o course.html          # one file with everything inside
mcf-go pack course/ -o course.mcf.zip         # same files, same bytes
mcf-go unpack course.mcf.zip -o course
mcf-go downlevel course/ -o course-1.1       # MCF 1.1 from 1.2-rc.1, with a list of what is lost
mcf-go evaluate course/ lesson-id/question-id '"answer"'
mcf-go validate lesson/ --package bank/       # a closed package set
```

A finding names the place and, for the usual mistakes, the remedy:

```text
chapters/one/lessons/a.mcf:14: error MCF_QUESTION_YAML_INVALID: found unknown escape character: a backslash in double quotes starts an escape; put TeX in single quotes
```

Codes are those of the [error catalog](https://github.com/apv022/mcf-spec/blob/master/conformance/error-codes.yaml) and are stable;
messages are not. `mcf-go help` describes the flags, the JSON report and the exit status (2 for an invalid package). Existing files
are never overwritten.

## MCF 1.2 release candidate

Packages that declare `mcf: "1.2-rc.1"` may contain figures with parameters, simulations, worked examples, and questions about formulas,
matrices, figures, measurements and code. They are checked completely and judged by `Judge`. Exported pages make the figures interactive in
the browser and keep a static drawing with description and table for print and for readers without scripts. `downlevel` writes a 1.1
package for readers that know nothing of this. No conformance class is claimed for a candidate.

## Library

```go
src, err := mcf.OpenFile("course.mcf.zip") // or OpenDir, OpenFS, OpenZip
if err != nil {
	return err
}
defer src.Close()
result, err := mcf.Parse(ctx, src, mcf.Options{})
if err != nil {
	return err // the files could not be read
}
for _, d := range result.Diagnostics {
	fmt.Println(d) // file:line:column: severity CODE: message
}
if result.Valid {
	for _, lesson := range result.Package.AllLessons() {
		fmt.Println(lesson.Title)
	}
}
```

The main functions are `Parse`, `Evaluate` and `ScoreActivity`, `Render`, `Export` and `ExportSite`, `Pack` and `Unpack`,
`WriteSource`, and for 1.2 `Judge`, `NewFigure` and `Downlevel`. See `go doc github.com/apv022/mcf-go` and the examples in [example_test.go](example_test.go), which the tests run.
The JSON form of `Package` is the normalized model that mcf-npm and mcf-python also produce.

Packages are untrusted input. Parsing writes nothing to disk, opens no connection and is bounded by `Limits`; an archive is checked
completely before any of its content is used; rendered HTML is sanitized. The defaults are the limits of MCF 1.1 section 21.

## Develop

`go test ./...` takes a few seconds. [AGENTS.md](AGENTS.md) has the rules and commands, [docs/HANDOFF.md](docs/HANDOFF.md) the state
and open work.

`scripts/build.sh` makes binaries for Linux, macOS, Windows and Android in `dist/`. The same commit and Go version give the same
bytes on any machine.

## Licence

AGPL-3.0; see [LICENSE](LICENSE). Exported pages contain [KaTeX](https://katex.org) under the MIT licence when they need it.
[THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt) covers everything a binary contains. The conformance corpus in `testdata/spec`
keeps its own licences.
