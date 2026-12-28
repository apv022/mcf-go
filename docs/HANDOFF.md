# Handoff

## State

- Branch `build/compiler`. MCF 1.0 and 1.1 are complete: parsing, validation, package sets, evaluation, source writer, archives, HTML export,
  command. Version 0.2.0; nothing is released or tagged.
- The corpus of mcf-spec `4941858` passes: 186 cases, listed in `CONFORMANCE.md`. The comparison with three other implementations has no
  unexplained difference (`COMPARISON.md`).
- CI (`.github/workflows/ci.yml`) has not run yet. Its steps were run on Linux by hand; macOS and Windows were only compiled and vetted.
- 1.4 MB of course text parses in 0.1 s with 16 MB of memory.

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
- An optional text given as `""` is left out of the model.

## Where MCF 1.2-rc.1 goes

The candidate is on branch `mcf-1.2-candidate` of mcf-spec (`versions/1.2-rc.1/spec/MCF.md`, `schemas/1.2`, `conformance/1.2`).

1. `schemas/1.2/`: copy the files. They are embedded and linked by themselves; `TestEmbeddedSchemas` says when a keyword or pattern is new.
2. `editions` in `parse.go`: add `"1.2-rc.1"` with `schemas: "1.2"`, its question types, their schema definitions, and the fences
   `mcf-figure` and `mcf-steps`. Express every other difference as a field of `edition`; do not compare version strings elsewhere.
   Differences known so far: scalars (section 4 reads only lower-case `true` and `false` and no `0x1F`: `resolveScalar` through
   `yamlProfile`), only backtick fences count (section 10, rule 12: `splitBlocks`), and a repeated key in a fence has the code of the
   fence (section 37: `parser.yaml`).
3. `parser.activity`: a case per new fence; `parser.question` and `questionRules` for the new types. IDs of figures belong in
   `lessonScope`. Put the expression language and the simulation into files of their own.
4. `model.go`: new fields and types. `write.go` needs their placeholders in `activityBody`, and `checkRoundTrip` tests them.
5. `evaluate.go`: new cases in `Evaluate`; the JSON shapes are in section 32.1. Mirror them in `reader/evaluate.js`.
6. `export.go` and `reader/`: figures, steps and their fallbacks.
7. `conformance.go`: a runner for `conformance/1.2/suite.yaml` beside `run`. `scripts/update-corpus.sh` leaves 1.2 out on purpose; add its
   paths and move the recorded commit. `Capabilities` reads `editions["1.1"]`.
8. `testdata/cases/version-candidate.txt` expects the version to be refused, and `v11-figure-fence.txt` that a 1.1 package keeps such a
   fence as code. Change the first, never the second. Remove the entry `Version 1.2-rc.1` from `scripts/compare/explained.json`.

## Open

- A tab right after `- `, and a block scalar that starts with a line of spaces and a tab, are valid YAML 1.2 but refused, because of the
  YAML library. The message says to use spaces.
- `learning_outcomes` of a question that name no declared outcome are not reported; the format has no code for it (audit D3).
- Export holds the whole page in memory; the folder form is better for courses with large media.
- `compress/flate` may change with a Go release, and packed bytes with it. The content stays the same.
