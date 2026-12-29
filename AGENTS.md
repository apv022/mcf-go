# Working in this repository

A Go library (package `mcf`, in the root) and the command `cmd/mcf-go` for the Modular Curriculum Format. The specification,
schemas and corpus are in https://github.com/apv022/mcf-spec; its 1.0 and 1.1 parts are normative. Read `docs/HANDOFF.md` first.

## Rules

- The text of the specification decides, then the schemas, then the reference checker, then the other implementations. A difference
  that remains goes to `docs/COMPARISON.md` with its section.
- Error codes, JSON field names and exit statuses are stable. Messages are free to improve.
- The Theoria server (`apps/sol` in apv022/theoria) imports `OpenZip`, `Parse`, `Options`, `Source`, `Diagnostic`, `SeverityError`, `Question`,
  `Evaluate` with the fields of `Evaluation`, and the constant `Version`, and stores the JSON of `Package`. Do not rename them.
- Raise `Version` when the same input can give another result. Theoria derives its data again when it changes.
- Packages are hostile input. New work on them needs a bound and a test. No step may run in time quadratic in the input.
- What the exported page computes (`reader/evaluate.js`) must equal `evaluate.go`. Cases go to `testdata/evaluation.json`, which
  both run. For 1.2, `TestPageCases -update` writes `testdata/page-cases.json` from the corpus, and Node runs it.
- `reader/figures.js` and `reader/figures.css` are built in mcf-npm (`src/interactive`). Never edit them here.
- mcf-npm and mcf-python implement 1.2 independently. Settle questions by the text, never by their code.
- `schemas/` holds unchanged copies from mcf-spec, except `schemas/local`. `testdata/spec` is a copy too: change it only with
  `scripts/update-corpus.sh`.
- No Node or Python at run time. Four dependencies are enough; pin and justify a new one, and add it to
  `THIRD_PARTY_LICENSES.txt`.
- Every fixed bug gets a test. Never weaken one to get green.
- Plain code and plain words. Keep `docs/HANDOFF.md` current.

## Commands

```bash
go vet ./... && go test ./...                             # a few seconds
go test -race ./...
go test -run TestConformance -update .                    # rewrite docs/CONFORMANCE.md
MCF_SPEC=../mcf-spec go test -run TestConformanceCheckout .   # another checkout of the corpus
go test -run XXX -fuzz FuzzLesson -fuzztime 1m -fuzzminimizetime 20x .   # also FuzzManifest, FuzzFigure, FuzzYAML, FuzzArchive, FuzzEvaluate, FuzzRender
MCF_BENCH=/path/to/course go test -run XXX -bench . .
node scripts/reader_test.mjs                              # evaluate.js against testdata/evaluation.json
CHROME=... NODE_PATH=... node scripts/browser_test.mjs ./mcf-go   # exported pages in a browser
scripts/update-corpus.sh ../mcf-spec COMMIT               # new corpus; --check compares
scripts/update-figures.sh DIRECTORY                        # new figures.js and figures.css for the exported pages
scripts/build.sh                                          # binaries for all systems in dist/
```

`docs/COMPARISON.md` has the command that compares with mcf-npm and mcf-python.

## Where things are

| File | Content |
|---|---|
| `mcf.go`, `source.go` | `Parse`, options, limits, diagnostics; opening packages |
| `parse.go` | manifest to question; the table `editions` holds all differences between versions |
| `yaml.go`, `lesson.go`, `markdown.go` | YAML profile, container grammar and fences, mathematics and links |
| `schema.go`, `schemas/` | evaluates the published JSON Schemas on the YAML tree, with positions |
| `set.go` | closed package sets |
| `model.go`, `write.go` | normalized model; source writer, `Pack`, `Unpack` |
| `archive.go` | ZIP reader with the rules of section 21 |
| `evaluate.go` | answers, scores, rubrics, completion rules |
| `figure.go`, `simulate.go`, `graph.go`, `csv.go`, `label.go`, `steps.go`, `expr/` | 1.2: checking and computing figures and worked examples |
| `judge.go` | 1.2: responses and results of section 32 |
| `svg.go` | static drawings of figures |
| `downlevel.go` | 1.1 from 1.2 |
| `render.go`, `export.go`, `reader/` | sanitized HTML; offline pages |
| `conformance.go` | runner of the mcf-spec corpus |
| `testdata/cases/*.txt` | one small package per rule: comment, `want:` codes with file and line, files |
