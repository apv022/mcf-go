# Comparison with the other implementations

`scripts/compare/compare.py` runs mcf-go, mcf-npm 1.1.0 (`72aa136`), mcf-python 1.1.0 (`a0c1f3c`) and the reference checker of
mcf-spec (`scripts/check_conformance.py`) on the same packages and compares three things: accepted or refused, the error codes, and
the normalized model. It also answers every question and compares the judgement with mcf-npm's reader, whose code mcf-python ships
as well. It is a development tool: neither the library nor its tests need Node or Python.

```bash
mkdir /tmp/archives && MCF_WRITE_ARCHIVES=/tmp/archives go test -run TestHostileArchives .
python3 scripts/compare/compare.py --npm ../mcf-npm --python ../mcf-python --spec ../mcf-spec \
  --mutations 3000 --seed 7 testdata/cases testdata/spec /tmp/archives ../mcf-samples
```

Python needs the packages from mcf-python's `pyproject.toml`. Every kind of disagreement must match an entry of
`scripts/compare/explained.json`, which names a section below; the script fails on any other.

## Result

Last run on 2026-12-28 with mcf-spec `5ff3dd5`:

- 215 packages (the cases of this repository, the corpus, hostile archives, seven sample courses) and 3,000 damaged copies for each
  of the seeds 7, 21 and 33. With seed 7, mcf-npm accepts 179 of the packages that mcf-go accepts, 163 of them with an equal model
  apart from what "Models" says, and refuses 2,877 that mcf-go refuses.
- The six Spring 2027 courses and the samples: 13 courses, accepted by mcf-go, mcf-npm and the reference checker, with equal models
  from mcf-npm for all 13; mcf-python refuses one wrongly. 59,686 answers, of which mcf-npm judges 56,850 alike.
- Every disagreement is explained below.

Where two of the others agreed against mcf-go, the text of the specification was read again. That changed mcf-go in the points
listed at the end. What remains:

## Lesson grammar

Section 10, rules 6 and 7: CommonMark decides what is inside a fence.

- mcf-npm ends an activity at the first `:::mcf-end` line even inside a code block, and takes `` ```mcf-question `` inside a
  four-backtick example for a question. The reference checker reports a nested activity for a marker in a code block
  (mcf-spec `docs/audit-1.1.md`, C2 and C3).
- A comment outside an activity may span lines (rule 9). mcf-npm and the reference checker refuse the second line. Both accept
  text after a comment, and the reference checker accepts a comment that is never closed.
- A lone carriage return is invalid (rule 1). mcf-python and the reference checker accept it.
- A lesson has at least one activity (the EBNF). The reference checker accepts none.
- MCF 1.0 has no lexical grammar. mcf-npm and mcf-python end an activity at the first marker line and a question at the first
  closing fence, whatever surrounds them; mcf-go and the reference checker apply the rules of 1.1. After a stray code fence the first
  two see the activities that follow, mcf-go sees them as part of the code block, or refuses the lesson if the fence stays open. In a
  1.1 package that is what rules 6 and 7 say.
- In a 1.0 lesson, mcf-npm and mcf-python refuse an activity whose header is directly followed by the end marker.

## YAML

Section 4: the YAML 1.2 data model.

- `yes`, `1_000`, `0o17`, `010`, `2026-01-05`: mcf-python and the reference checker use a YAML 1.1 library, so `title: yes` is a
  boolean, `010` is 8 and a date is not a string. mcf-go and mcf-npm use the 1.2 core schema.
- For 1.0 packages mcf-npm uses a YAML 1.1 library too, so an unquoted date is not a string.
- Core tags such as `!!str` are not custom tags. mcf-python refuses them. It also accepts repeated keys in the manifest.
- A blank line that contains a tab is valid. mcf-python and the reference checker refuse it.
- U+0085, U+2028 and U+2029 are ordinary characters in YAML 1.2; the 1.1 libraries end the line there.
- mcf-npm accepts control characters, and reads a lone carriage return as text instead of a line end. The reference checker accepts a byte-order mark.
- mcf-npm refuses aliases in 1.0 packages. The 1.0 text asks only for valid YAML.
- Known deviation of mcf-go: a tab directly after `- `, and a block scalar whose first line is only spaces and a tab, are valid YAML
  1.2 but refused, as in mcf-python. The library behind both reads YAML 1.1 there. mcf-npm accepts them.

## Schema rules that mcf-npm lacks

It does not apply these rules of the published schemas: lesson paths end in `.mcf`; the forms of `estimated_duration`, `level`,
`learning_outcomes`, `relationships` and URIs; no `null` and no wrong type for optional text; unknown fields in some objects;
`minimum_score` only with `passed`; `minimum_keywords` not above the number of keywords; no repeated IDs in a multiple-select answer;
the type of a multiple-choice answer; fields of one question type on another; the form of a question bank's `id`.

## Rules that mcf-python lacks

- It requires `kind`, whose default is `course` (section 3), and refuses `evaluation: ungraded` on practice (section 13.1).
- It accepts: repeated question IDs in a bank and repeated lesson IDs (5.1), equal points within a rubric criterion (16), completion
  rules nested more than eight deep (17), a matching answer that repeats a response without `reuse_responses` (14.8), an answer
  option whose weight is not 1 (14.1), `minimum_files` above `maximum_files` (11), malformed language tags of assets (7), missing
  transcript files (8), and fields that MCF 1.0 does not have.

## Rules that the reference checker lacks

Repeated chapter, lesson and bank question IDs (5.1) and equal points within a rubric criterion (16).

## Question references

The reference checker does not look at `mcf-question-ref` fences, so malformed ones pass, and does not count them for
`question_pool_size` (audit D1 and D2). mcf-go validates and counts them, like mcf-npm.

## Links and media

- mcf-npm normalizes link targets as paths, so `http://example.org` becomes `http:/example.org` and is reported missing. mcf-npm and
  mcf-python look for links inside code spans, and do not decode `%20`.
- Targets with `javascript:`, `data:`, `file:` and similar schemes: mcf-go refuses the package with
  `MCF_SECURITY_POLICY_REJECTED`, which section 22 allows. mcf-npm reports a missing file; the other two accept.
- mcf-python does not check references in option feedback. The reference checker does not resolve links, media or `cover`
  (audit D5). mcf-npm does not check `cover`.

## Archives

Section 21. mcf-go also refuses what makes two ZIP readers see different content.

- mcf-npm accepts a local header whose name, size, checksum or method differs from the directory, wrong checksums, and entries
  marked as encrypted by WinZip AES. Matching names and unencrypted entries are required by the text.
- mcf-python and the reference checker accept names that contain NUL, which Python's `zipfile` cuts off there.
- All three accept links that are declared in an extra field, two names for one entry, names that differ only in case or Unicode
  form (a policy of mcf-go, reported as `MCF_SECURITY_POLICY_REJECTED`), names that are not UTF-8, and hidden
  bytes after the data of an entry.

## Crashes

- mcf-npm throws `Cannot use 'in' operator to search for 'anchor' in null` on an empty YAML document, for example an empty
  question fence or frontmatter with only a comment, and a `RangeError` on a damaged ZIP64 record.
- mcf-python throws `unhashable type` when `kind`, `type` or an ID is a list or mapping, and a `zlib` error on damaged compressed data.
- The reference checker throws on the same, on `chapters: null` and on a missing `chapter.yaml`.
- mcf-python needs 31 s for the largest course (68 lessons, 1.4 MB of text), mcf-npm 0.5 s, mcf-go 0.1 s.

## MCF 1.0

`language` is any non-empty string in the 1.0 schema and text. The reference checker applies the BCP 47 rule of 1.1, which section 2
of 1.1 forbids. mcf-npm and mcf-python give the general code `MCF_SCHEMA_INVALID` for most 1.0 errors.

## Codes

Codes are compared for packages that everybody refuses. A difference counts only when mcf-go has no code in common with the reference
checker. Systematic ones:

- A repeated key in frontmatter, a header or a question: mcf-go gives `MCF_YAML_DUPLICATE_KEY`, whose meaning is exactly that; the
  reference checker gives the code of the container (audit A5). mcf-npm and mcf-python differ between places.
- A malformed ID, path, rubric or completion rule inside a larger object: mcf-go gives the specific code, the reference checker
  sometimes the code of the surrounding object.
- Two faults in one package: each implementation stops at a different one.

## Models

Models are equal for all packages, except:

- mcf-python leaves out an empty `question_references`; mcf-npm writes `[]` for every 1.1 activity, and mcf-go does the same.
- mcf-go keeps `extensions` of a question reference and the header of a question bank (`bank`), which the others drop. Section 19
  requires the first and section 18 defines the second.

### Models: empty strings

`hint: ""` and `description: ""` are kept by mcf-npm and mcf-python and left out by mcf-go, which treats an empty optional text as not
given. mcf-python refuses an empty `description` in 1.0.

## Version 1.2-rc.1

mcf-npm 1.1.0 and the reference checker refuse the candidate; mcf-go accepts it. The rest of this page is about 1.0 and 1.1, the section
"The 1.2 release candidate" at the end about the candidate.

## Counting

Section 14.7. mcf-npm splits words only at white space, counts an unfinished last sentence, and does not remove Markdown characters
(audit A4). mcf-go follows the algorithm, with the list of characters and the order of steps that the 1.2 candidate gives for it.

## Numbers

Section 14.4.

- mcf-npm subtracts binary fractions, so with a tolerance of 0.001 it refuses 16.001 for 16. mcf-go compares the decimal numbers as
  written.
- mcf-npm does not accept a unit in the answer. mcf-go accepts the question's `unit` after the number, refuses another one, and takes
  a number with other text for a question without a unit as not a number.

## Incomplete answers

A matching or ordering answer with missing entries earns nothing in mcf-npm. With `scoring: partial`, mcf-go counts the entries that
are right, as sections 14.8 and 14.9 define the credit; the 1.2 candidate says so explicitly.

## Short answers

No differences in the comparison. For `ß` and similar letters mcf-go folds case and mcf-npm lower-cases, so `STRASSE` matches `Straße`
only here.

## What the comparison changed in mcf-go

- A tab on an otherwise blank YAML line was refused.
- A completion rule could name the ID of a referenced bank question. Section 17 asks for a question of the lesson, and the other three
  refuse it.
- `{"value": null}` was judged as the number 0.
- `1,5` was judged as 1 with a wrong unit instead of as not a number.
- Completion questions counted in an activity's score; mcf-npm leaves them out and the 1.2 candidate says so.

## The 1.2 release candidate

```bash
python3 scripts/compare/compare.py --candidate --npm ../mcf-npm --python ../mcf-python \
  --python-command ../mcf-python/.venv/bin/python --spec ../mcf-spec --mutations 5000 --expressions 12000 --seed 41
```

mcf-go, mcf-python (1.2.0rc1) and mcf-npm (1.2.0-rc.1) were written independently from the text and answer the same requests:
the packages of `conformance/1.2/suite.yaml`, one lesson for each figure, steps and question case, changed copies of these, answers to
every question of a 1.2 package, and random expressions. Run on 2026-12-30 with mcf-spec `ce1e649`, `--mutations 5000 --expressions 12000`:

| Compared | Seed 51, alike in all three | Seed 52, alike in all three |
|---|---|---|
| accepted or refused (262 packages undamaged) | 5,262 of 5,262 | 5,262 of 5,262 |
| question types and features of accepted packages | 633 of 633 | 592 of 592 |
| set of error codes of refused packages | 4,629 of 4,629 | 4,670 of 4,670 |
| status, fraction and feedback of answers | 5,922 of 5,922 | 5,653 of 5,653 |
| random expressions: accepted, and the value | 11,998 of 12,000 | 11,998 of 12,000 |
| downlevel report | 633 of 633 | 592 of 592 |
| downlevel files, YAML by value and Markdown exactly | 1,308 of 1,308 | 1,226 of 1,226 |

- **1.2: last digits.** Section 27.6 allows different last digits of `sin`, `pow` and others. The four expressions make them large:
  `csc(csc(pi))`, `mod(csc(pi), e)`, `sec(n/e+csc(pi))`, and a `mod` whose first argument is a quotient by 1e-8.

The three also give the result of the suite in all 704 results that can be compared through these requests. An earlier run (seeds 41 to 44,
`5ff3dd5`) had 447 packages with other codes; the text, the implementations or both were corrected since, and the last eleven open points
are settled in `ce1e649`. For those mcf-go changed five things: no value of an `answer` is tested beside a missing file, the steps of a `time` that the
schema refuses are not counted, an observation of a repeated definition is no second fault, plain text loses the spaces at its ends, and
text in an HTML comment that looks like a question fence is kept.

Not found by the comparison, because no case has it:

- mcf-npm does not report a missing file beside a repeated option ID; mcf-go, mcf-python and the reference checker report both.
- YAML nested more than 64 levels deep is refused by mcf-go and mcf-npm, more than 100 by mcf-python. Section 4 leaves this to the reader.
- In a 1.1 package, mcf-go takes a question fence inside an HTML comment for a question, as mcf-npm 1.1.0 does; the candidate branches of
  mcf-npm and mcf-python do not. A converted lesson with a commented-out question is therefore read differently.
