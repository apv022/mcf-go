# Handoff

## State

- Compiler integration, version 0.3.1; nothing is released or tagged. MCF 1.0 and 1.1 are complete, and so is the release candidate
  1.2-rc.1: validation, evaluation (`Judge`, `Figure`, package `expr`), writer, `Downlevel`, static drawings, exported pages.
- The corpus of 1.0 and 1.1 at mcf-spec `4941858` passes (186 cases), that of 1.2 at `5ff3dd5` too (729 cases); `CONFORMANCE.md`.
- Three independent implementations of 1.2 agree on 20,840 packages; the explained differences are in `COMPARISON.md`.
- Exported pages of 1.2: a figure is an element `<div class="mcf-figure" data-figure="JSON">` that holds its static form (the author's image or our
  drawing, table, text, description, caption). `reader/figures.js` from mcf-npm (`MCFFigures.mountFigure`) replaces it in the browser. A build
  without that file works, shows the static form, and says which questions need the figure. Worked examples open step by step; the five new
  question types have inputs, and `reader/evaluate.js` judges them.
- The macOS check on 6cc9d49 exposed ARM64 fused arithmetic in the finite-value test. Version 0.3.1 uses math.IsInf and tests both rounding and overflow. The reader fixture checks
  all antiderivative samples exactly against the native sine function, then records 15 significant digits for that question
  within the tolerance of section 27.6. Production exports retain full precision.

## Decisions

- The published schemas are evaluated directly, so the rules are never written twice. `schema.go` refuses a keyword it does not know.
- The ZIP reader is our own, because `archive/zip` does not show the disagreements that section 21 forbids. FuzzArchive compares the two.
- YAML lines: the library reports the start of the surrounding block, so `failingLine` finds the exact line by halving, within a budget
  per package. Tabs on blank lines are removed first (`blankTabs`).
- Links with active schemes (`javascript:` and others) make a package invalid with `MCF_SECURITY_POLICY_REJECTED`; so do archive names
  that differ only in case. Both are policy, not format.
- Completion questions earn points in `Evaluate` but do not count in `ScoreActivity`. An unanswered optional question counts as zero
  (section 15 has no exception; audit B10 in mcf-spec).
- Where 1.1 leaves a rule open and the 1.2 candidate settles it without changing 1.1 (word counts, order of normalization, units), the
  candidate's rule is used for every version, because `Evaluate` does not know the version of a question.
- The compiler computes the answers of `expression` and `matrix` questions at the fixed points and puts the values into the page, so the page
  only parses what the learner types. `testdata/page-cases.json` holds what Go says about the corpus; Node runs it.
- In a page, a question whose figure cannot start counts as pending: the score is provisional and nothing is passed.
- `Capabilities` speaks of 1.1 and claims its classes; `CandidateCapabilities` lists what works for 1.2 and claims none.
- An optional text given as `""` is left out of the model.

## Open

- Questions about the 1.2 text (27) were handed to the specification; answers may change codes in rare cases.
- When 1.2 is final: change `Candidate`, copy the corpus with `scripts/update-corpus.sh`, and claim the classes in `Capabilities`.
- `mcf.Evaluate` and the page accept what a person types; `Judge` accepts only the shapes of section 32.1.
- Two names in a drawing are kept apart, but not a name and a curve.
- A tab right after `- `, and a block scalar that starts with a line of spaces and a tab, are valid YAML 1.2 but refused, because of the
  YAML library. The message says to use spaces.
- `learning_outcomes` of a question that name no declared outcome are not reported; the format has no code for it (audit D3).
- Export holds the whole page in memory; the folder form is better for courses with large media.
- `compress/flate` may change with a Go release, and packed bytes with it. The content stays the same.
