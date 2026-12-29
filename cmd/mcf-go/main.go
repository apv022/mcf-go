// Command mcf-go validates, inspects, compiles, exports, packs and evaluates
// packages in the Modular Curriculum Format.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"

	mcf "github.com/apv022/mcf-go"
)

const usage = `Usage: mcf-go COMMAND [flags] ARGUMENT...

Commands:
  validate PACKAGE              report every problem in a package
  inspect PACKAGE               show identity, structure, dependencies and contents
  compile PACKAGE               write the normalized model as JSON
  export PACKAGE -o OUTPUT      write an offline HTML course: a folder, or one
                                file when OUTPUT ends in .html
  pack PACKAGE -o FILE.mcf.zip  write a deterministic archive
  unpack ARCHIVE -o DIRECTORY   extract an archive into a new directory
  downlevel PACKAGE -o DIRECTORY
                                write a package of MCF 1.2-rc.1 as MCF 1.1 and
                                list what is lost; with --draw, figures without
                                an image get a drawing
  evaluate PACKAGE ID JSON      judge one response; ID is LESSON/QUESTION, or
                                QUESTION for a question bank
  capabilities                  print the capability declaration
  conformance SPEC_DIRECTORY    run the canonical corpus of an mcf-spec checkout
  version                       print the version and the commit it was built from

capabilities and conformance speak of MCF 1.1, or of the release candidate with
--expected-version 1.2-rc.1.

A PACKAGE is a directory or an .mcf.zip archive.

Flags for commands that read a package:
  --format text|json            output format (default text)
  --package PATH                another member of a closed package set; repeatable
  --expected-version VERSION    fail unless the package declares this MCF version
  --supported-extension NAME    treat a required extension as supported; repeatable
  -o, --output PATH             where to write (compile: default standard output)

With --format json, validate writes one report to standard output:
  {"valid": BOOL, "diagnostics": [{"code", "severity", "message", "file",
   "line", "column", "object_id"}], "mcf", "kind", "id", "title"}
Every other command writes {"diagnostics": [...]} to standard error when there is
something to report, and any command writes {"error": TEXT} there when it cannot
do its work.

Exit status: 0 success, 1 operational failure, 2 invalid package, 3 unsupported
or unexpected MCF version, 4 unsupported required extension, 5 refused by
security policy.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

type list []string

func (l *list) String() string         { return strings.Join(*l, ",") }
func (l *list) Set(value string) error { *l = append(*l, value); return nil }

type command struct {
	ctx            context.Context
	stdout, stderr io.Writer
	format         string
	output         string
	expected       string
	packages       list
	extensions     list
	draw           bool
	arguments      []string
}

// exit carries a status whose explanation has already been printed.
type exit int

func (e exit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 1
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, usage)
		return 0
	}
	commands := map[string]struct {
		arguments int
		run       func(*command) error
	}{
		"validate": {1, (*command).validate}, "inspect": {1, (*command).inspect}, "compile": {1, (*command).compile},
		"export": {1, (*command).export}, "pack": {1, (*command).pack}, "unpack": {1, (*command).unpack},
		"downlevel": {1, (*command).downlevel},
		"evaluate":  {3, (*command).evaluate}, "capabilities": {0, (*command).capabilities}, "conformance": {1, (*command).conformance},
		"version": {0, (*command).version},
	}
	chosen, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "mcf-go: unknown command %q\n\n%s", args[0], usage)
		return 1
	}
	c := &command{ctx: ctx, stdout: stdout, stderr: stderr}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&c.format, "format", "text", "")
	flags.StringVar(&c.output, "output", "", "")
	flags.StringVar(&c.output, "o", "", "")
	flags.StringVar(&c.expected, "expected-version", "", "")
	flags.BoolVar(&c.draw, "draw", false, "")
	flags.Var(&c.packages, "package", "")
	flags.Var(&c.extensions, "supported-extension", "")
	// Flags may come before, between or after the arguments. "--" ends them.
	rest := args[1:]
	for {
		if err := flags.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				fmt.Fprint(stdout, usage)
				return 0
			}
			fmt.Fprintf(stderr, "mcf-go: %v\n", err)
			return 1
		}
		ended := len(rest) > flags.NArg() && rest[len(rest)-flags.NArg()-1] == "--"
		rest = flags.Args()
		if len(rest) == 0 {
			break
		}
		if ended {
			c.arguments = append(c.arguments, rest...)
			break
		}
		c.arguments = append(c.arguments, rest[0])
		rest = rest[1:]
	}
	if len(c.arguments) != chosen.arguments {
		fmt.Fprintf(stderr, "mcf-go: %s takes %d argument(s), got %d\n", args[0], chosen.arguments, len(c.arguments))
		return 1
	}
	if c.format != "text" && c.format != "json" {
		fmt.Fprintf(stderr, "mcf-go: --format must be text or json\n")
		return 1
	}
	err := chosen.run(c)
	var status exit
	switch {
	case err == nil:
		return 0
	case errors.As(err, &status):
		return int(status)
	}
	if c.format == "json" {
		c.stdout = stderr
		_ = c.json(map[string]string{"error": err.Error()})
	} else {
		fmt.Fprintf(stderr, "mcf-go: %v\n", err)
	}
	return 1
}

func (c *command) json(value any) error {
	encoder := json.NewEncoder(c.stdout)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

// opened holds the sources of one command so that they can be closed together.
type opened struct {
	main   mcf.Source
	others []mcf.Source
}

func (o *opened) close() {
	o.main.Close()
	for _, src := range o.others {
		src.Close()
	}
}

// parse opens and parses the command's package. The caller closes the sources.
func (c *command) parse() (*mcf.Result, *opened, error) {
	o := &opened{}
	var err error
	if o.main, err = mcf.OpenFile(c.arguments[0]); err != nil {
		return nil, nil, err
	}
	for _, name := range c.packages {
		src, err := mcf.OpenFile(name)
		if err != nil {
			o.close()
			return nil, nil, err
		}
		o.others = append(o.others, src)
	}
	result, err := mcf.Parse(c.ctx, o.main, mcf.Options{Packages: o.others, SupportedExtensions: c.extensions, ExpectedVersion: c.expected})
	if err != nil {
		o.close()
		return nil, nil, err
	}
	return result, o, nil
}

// valid parses the package, reports what was found and stops the command when
// the package is invalid. The caller closes the sources.
func (c *command) valid() (*mcf.Package, *opened, error) {
	result, o, err := c.parse()
	if err != nil {
		return nil, nil, err
	}
	c.report(result.Diagnostics)
	if !result.Valid {
		o.close()
		return nil, nil, status(result.Diagnostics)
	}
	return result.Package, o, nil
}

func (c *command) report(diagnostics []mcf.Diagnostic) {
	if len(diagnostics) == 0 {
		return
	}
	if c.format == "json" {
		encoder := json.NewEncoder(c.stderr)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(map[string]any{"diagnostics": diagnostics})
		return
	}
	for _, d := range diagnostics {
		fmt.Fprintln(c.stderr, d)
	}
}

// status chooses the exit status for an invalid package.
func status(diagnostics []mcf.Diagnostic) exit {
	for _, s := range []struct {
		code string
		exit exit
	}{{"MCF_VERSION_UNSUPPORTED", 3}, {"MCF_EXTENSION_REQUIRED_UNSUPPORTED", 4}, {"MCF_SECURITY_POLICY_REJECTED", 5}} {
		if slices.ContainsFunc(diagnostics, func(d mcf.Diagnostic) bool { return d.Code == s.code && d.Severity == mcf.SeverityError }) {
			return s.exit
		}
	}
	return 2
}

func (c *command) validate() error {
	result, o, err := c.parse()
	if err != nil {
		return err
	}
	defer o.close()
	if c.format == "json" {
		report := map[string]any{"valid": result.Valid, "diagnostics": result.Diagnostics}
		if p := result.Package; p != nil {
			report["mcf"], report["kind"], report["id"], report["title"] = p.MCF, p.Kind, p.ID, p.Title
		}
		if err := c.json(report); err != nil {
			return err
		}
	} else {
		c.report(result.Diagnostics)
		if p := result.Package; p != nil {
			fmt.Fprintf(c.stdout, "Valid MCF %s %s: %s (%s)\n", p.MCF, strings.ReplaceAll(p.Kind, "_", " "), p.Title, p.ID)
		}
	}
	if !result.Valid {
		return status(result.Diagnostics)
	}
	return nil
}

type inspection struct {
	MCF           string             `json:"mcf"`
	Kind          string             `json:"kind"`
	ID            string             `json:"id"`
	Version       string             `json:"version,omitempty"`
	Title         string             `json:"title"`
	Language      string             `json:"language"`
	License       string             `json:"license,omitempty"`
	Source        string             `json:"source"` // directory or archive
	Structure     []inspectedGroup   `json:"structure"`
	Dependencies  []mcf.Relationship `json:"dependencies"`
	Extensions    []string           `json:"extensions"`
	Assets        int                `json:"assets"`
	ActivityTypes map[string]int     `json:"activity_types"`
	QuestionTypes map[string]int     `json:"question_types"`
}

type inspectedGroup struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Lessons []string `json:"lessons"`
}

func (c *command) inspect() error {
	p, o, err := c.valid()
	if err != nil {
		return err
	}
	defer o.close()
	report := inspection{
		MCF: p.MCF, Kind: p.Kind, ID: p.ID, Version: p.Version, Title: p.Title, Language: p.Language, License: p.License,
		Source: "directory", Structure: []inspectedGroup{}, Dependencies: []mcf.Relationship{}, Extensions: []string{}, Assets: len(p.Assets),
		ActivityTypes: map[string]int{}, QuestionTypes: map[string]int{},
	}
	if o.main.IsArchive() {
		report.Source = "archive"
	}
	for _, relationship := range p.Relationships {
		if relationship.Type == "requires" {
			report.Dependencies = append(report.Dependencies, relationship)
		}
	}
	addExtensions := func(e mcf.Extensions) {
		for name := range e {
			if !slices.Contains(report.Extensions, name) {
				report.Extensions = append(report.Extensions, name)
			}
		}
	}
	addExtensions(p.Extensions)
	for _, chapter := range p.Chapters {
		group := inspectedGroup{ID: chapter.ID, Title: chapter.Title, Lessons: []string{}}
		for _, lesson := range chapter.Lessons {
			group.Lessons = append(group.Lessons, lesson.ID)
		}
		report.Structure = append(report.Structure, group)
		addExtensions(chapter.Extensions)
	}
	if lessons := p.AllLessons(); len(p.Chapters) == 0 && len(lessons) > 0 {
		group := inspectedGroup{ID: p.ID, Title: p.Title}
		for _, lesson := range lessons {
			group.Lessons = append(group.Lessons, lesson.ID)
		}
		report.Structure = append(report.Structure, group)
	}
	count := func(questions []mcf.Question) {
		for _, q := range questions {
			report.QuestionTypes[q.Type]++
			addExtensions(q.Extensions)
		}
	}
	count(p.Questions)
	for _, lesson := range p.AllLessons() {
		addExtensions(lesson.Extensions)
		for _, activity := range lesson.Activities {
			report.ActivityTypes[activity.Type]++
			addExtensions(activity.Extensions)
			count(activity.Questions)
		}
	}
	slices.Sort(report.Extensions)
	if c.format == "json" {
		return c.json(report)
	}
	fmt.Fprintf(c.stdout, "%s\nMCF %s %s, id %s", p.Title, p.MCF, strings.ReplaceAll(p.Kind, "_", " "), p.ID)
	if p.Version != "" {
		fmt.Fprintf(c.stdout, ", version %s", p.Version)
	}
	fmt.Fprintf(c.stdout, "\nLanguage: %s\nSource: %s\n", p.Language, report.Source)
	for _, group := range report.Structure {
		fmt.Fprintf(c.stdout, "%s (%s): %s\n", group.Title, group.ID, strings.Join(group.Lessons, ", "))
	}
	for _, dependency := range report.Dependencies {
		fmt.Fprintf(c.stdout, "Requires: %s %s\n", dependency.Package, dependency.Version)
	}
	fmt.Fprintf(c.stdout, "Activities: %s\nQuestions: %s\nAssets: %d\n", counts(report.ActivityTypes), counts(report.QuestionTypes), report.Assets)
	if len(report.Extensions) > 0 {
		fmt.Fprintf(c.stdout, "Extensions: %s\n", strings.Join(report.Extensions, ", "))
	}
	return nil
}

func counts(byType map[string]int) string {
	var parts []string
	for name, n := range byType {
		parts = append(parts, fmt.Sprintf("%d %s", n, name))
	}
	if len(parts) == 0 {
		return "none"
	}
	slices.SortFunc(parts, func(a, b string) int { return strings.Compare(a[strings.Index(a, " "):], b[strings.Index(b, " "):]) })
	return strings.Join(parts, ", ")
}

func (c *command) compile() error {
	p, o, err := c.valid()
	if err != nil {
		return err
	}
	defer o.close()
	if c.output == "" {
		return c.json(p)
	}
	var out bytes.Buffer
	c.stdout = &out
	if err := c.json(p); err != nil {
		return err
	}
	return writeNew(c.output, func(w io.Writer) error { _, err := w.Write(out.Bytes()); return err })
}

// writeNew creates a file that must not exist and removes it again on failure.
func writeNew(name string, write func(io.Writer) error) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	err = write(f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(name)
	}
	return err
}

func (c *command) needOutput() error {
	if c.output == "" {
		return errors.New("-o OUTPUT is required")
	}
	return nil
}

func (c *command) export() error {
	if err := c.needOutput(); err != nil {
		return err
	}
	result, o, err := c.parse()
	if err != nil {
		return err
	}
	defer o.close()
	if !result.Valid {
		c.report(result.Diagnostics)
		return status(result.Diagnostics)
	}
	p := result.Package
	files, err := o.main.FS(c.ctx, mcf.Limits{})
	if err != nil {
		return err
	}
	var diagnostics []mcf.Diagnostic
	if strings.EqualFold(filepath.Ext(c.output), ".html") {
		err = writeNew(c.output, func(w io.Writer) (err error) {
			diagnostics, err = mcf.Export(c.ctx, p, files, w)
			return err
		})
	} else {
		diagnostics, err = mcf.ExportSite(c.ctx, p, files, c.output)
	}
	if err != nil {
		return err
	}
	c.report(append(result.Diagnostics, diagnostics...))
	return nil
}

func (c *command) pack() error {
	if err := c.needOutput(); err != nil {
		return err
	}
	if !strings.HasSuffix(c.output, ".mcf.zip") {
		return errors.New("the output name must end in .mcf.zip")
	}
	// Check the archive that was made, not only its source, so that the command
	// never leaves a package behind that a reader would refuse.
	src, err := mcf.OpenFile(c.arguments[0])
	if err != nil {
		return err
	}
	defer src.Close()
	var archive bytes.Buffer
	if err := mcf.Pack(src, &archive); err != nil {
		return err
	}
	options := mcf.Options{SupportedExtensions: c.extensions, ExpectedVersion: c.expected}
	result, err := mcf.Parse(c.ctx, mcf.OpenZip(bytes.NewReader(archive.Bytes()), int64(archive.Len()), filepath.Base(c.output)), options)
	if err != nil {
		return err
	}
	c.report(result.Diagnostics)
	if !result.Valid {
		return status(result.Diagnostics)
	}
	return writeNew(c.output, func(w io.Writer) error { _, err := w.Write(archive.Bytes()); return err })
}

func (c *command) downlevel() error {
	if err := c.needOutput(); err != nil {
		return err
	}
	if _, err := os.Lstat(c.output); err == nil {
		return fmt.Errorf("%s already exists", c.output)
	}
	result, o, err := c.parse()
	if err != nil {
		return err
	}
	defer o.close()
	if !result.Valid {
		c.report(result.Diagnostics)
		return status(result.Diagnostics)
	}
	files, err := o.main.FS(c.ctx, mcf.Limits{})
	if err != nil {
		return err
	}
	out, err := mcf.Downlevel(c.ctx, result.Package, files, mcf.DownlevelOptions{Draw: c.draw})
	if err != nil {
		return err
	}
	staging, err := os.MkdirTemp(filepath.Dir(c.output), ".mcf-downlevel-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	if err := os.CopyFS(staging, files); err != nil {
		return err
	}
	for name, data := range out.Files {
		target := filepath.Join(staging, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
	if err := os.Chmod(staging, 0o755); err != nil {
		return err
	}
	if err := os.Rename(staging, c.output); err != nil {
		return err
	}
	if c.format == "json" {
		encoder := json.NewEncoder(c.stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(map[string]any{"changes": out.Report})
	}
	for _, loss := range out.Report {
		fmt.Fprintf(c.stdout, "%s: %s %s: lost %s\n", loss.File, loss.Type, loss.Object, loss.Lost)
	}
	fmt.Fprintf(c.stdout, "%d changes. The content differs, so choose a new package version before publishing.\n", len(out.Report))
	return nil
}

func (c *command) unpack() error {
	if err := c.needOutput(); err != nil {
		return err
	}
	src, err := mcf.OpenFile(c.arguments[0])
	if err != nil {
		return err
	}
	defer src.Close()
	if !src.IsArchive() {
		return fmt.Errorf("%s is not an archive", c.arguments[0])
	}
	err = mcf.Unpack(c.ctx, src, c.output, mcf.Limits{})
	var refused *mcf.ArchiveError
	if errors.As(err, &refused) {
		c.report(refused.Diagnostics)
		return status(refused.Diagnostics)
	}
	return err
}

func (c *command) evaluate() error {
	p, o, err := c.valid()
	if err != nil {
		return err
	}
	defer o.close()
	question, err := findQuestion(p, c.arguments[1])
	if err != nil {
		return err
	}
	response := json.RawMessage(c.arguments[2])
	if !json.Valid(response) {
		return errors.New("the response is not valid JSON; quote text as '\"text\"'")
	}
	result, err := mcf.Evaluate(question, response)
	if err != nil {
		return err
	}
	return c.json(result)
}

func findQuestion(p *mcf.Package, id string) (*mcf.Question, error) {
	for i := range p.Questions {
		if p.Questions[i].ID == id {
			return &p.Questions[i], nil
		}
	}
	for _, lesson := range p.AllLessons() {
		key, ok := strings.CutPrefix(id, lesson.ID+"/")
		if !ok {
			continue
		}
		for i := range lesson.Activities {
			for j := range lesson.Activities[i].Questions {
				if q := &lesson.Activities[i].Questions[j]; q.ID == key || q.Key() == key {
					return q, nil
				}
			}
		}
	}
	return nil, fmt.Errorf("no question %q; name it as LESSON/QUESTION", id)
}

// commit is set by scripts/build.sh. Other builds from a checkout get it from
// the build information that Go records.
var commit string

func (c *command) version() error {
	built := struct {
		Version  string   `json:"version"`
		Commit   string   `json:"commit,omitempty"`
		Modified bool     `json:"modified,omitempty"` // built with uncommitted changes
		Go       string   `json:"go"`
		Reads    []string `json:"mcf_versions"`
	}{mcf.Version, commit, false, runtime.Version(), mcf.Capabilities().MCFVersions}
	if info, ok := debug.ReadBuildInfo(); ok && commit == "" {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				built.Commit = setting.Value
			case "vcs.modified":
				built.Modified = setting.Value == "true"
			}
		}
	}
	if c.format == "json" {
		return c.json(built)
	}
	fmt.Fprintf(c.stdout, "mcf-go %s", built.Version)
	if built.Commit != "" {
		fmt.Fprintf(c.stdout, " (commit %s", built.Commit)
		if built.Modified {
			fmt.Fprint(c.stdout, " with changes")
		}
		fmt.Fprint(c.stdout, ")")
	}
	fmt.Fprintf(c.stdout, ", reads MCF %s\n", strings.Join(built.Reads, " and "))
	return nil
}

func (c *command) capabilities() error {
	if c.expected == mcf.Candidate {
		return c.json(mcf.CandidateCapabilities())
	}
	return c.json(mcf.Capabilities())
}

func (c *command) conformance() error {
	root, err := os.OpenRoot(c.arguments[0])
	if err != nil {
		return err
	}
	defer root.Close()
	var spec fs.FS = root.FS()
	runner := mcf.Conformance
	if c.expected == mcf.Candidate {
		runner = mcf.ConformanceCandidate
	}
	report, err := runner(c.ctx, spec)
	if err != nil {
		return err
	}
	if c.format == "json" {
		if err := c.json(report); err != nil {
			return err
		}
	} else {
		var groups []string
		passed, failed := map[string]int{}, map[string]int{}
		for _, item := range report.Cases {
			if !slices.Contains(groups, item.Group) {
				groups = append(groups, item.Group)
			}
			if item.Problem == "" {
				passed[item.Group]++
				continue
			}
			failed[item.Group]++
			fmt.Fprintf(c.stderr, "FAIL %s: %s: %s\n", item.File, item.Name, item.Problem)
		}
		for _, group := range groups {
			fmt.Fprintf(c.stdout, "%-20s %3d passed, %d failed\n", group, passed[group], failed[group])
		}
		fmt.Fprintf(c.stdout, "%-20s %3d passed, %d failed\n", "total", report.Passed, report.Failed)
	}
	if report.Failed > 0 {
		return exit(1)
	}
	return nil
}
