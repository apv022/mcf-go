// Package mcf reads, validates, evaluates, packs and renders packages in the
// Modular Curriculum Format (MCF), versions 1.0 and 1.1.
//
// Open a package with [OpenFile], [OpenDir], [OpenFS] or [OpenZip] and pass it
// to [Parse]:
//
//	src, err := mcf.OpenFile("course.mcf.zip")
//	if err != nil {
//		return err
//	}
//	defer src.Close()
//	result, err := mcf.Parse(ctx, src, mcf.Options{})
//	if err != nil {
//		return err // could not read the package
//	}
//	if !result.Valid {
//		return fmt.Errorf("%d problems", len(result.Diagnostics))
//	}
//	fmt.Println(result.Package.Title)
//
// Package content is untrusted. Parse never writes to disk, never opens a
// network connection, and bounds the work it does by [Limits].
package mcf

import (
	"context"
	"fmt"
	"slices"
)

// Version is the version of this implementation, not of the format. It changes
// whenever the same input can give a different result, so callers can use it to
// tell whether something they derived has to be derived again.
const Version = "0.2.0"

// Limits bounds the resources one package may use. Zero fields take the value
// from DefaultLimits.
type Limits struct {
	ArchiveEntries   int   // entries in one archive
	EntryBytes       int64 // expanded size of one archive entry
	TotalBytes       int64 // expanded size of all archive entries
	CompressionRatio int64 // expanded to compressed size of one entry
	SourceBytes      int64 // size of one YAML or .mcf file
	RichTextBytes    int   // size of one Markdown value or activity body
	YAMLDepth        int   // nesting of one YAML document
	YAMLNodes        int   // values in one YAML document
	Diagnostics      int   // diagnostics kept per package
	Operations       int   // work of evaluating the figures and questions of an MCF 1.2 package
}

// DefaultLimits returns the canonical package-reader profile of MCF 1.1
// section 21, plus this library's own bounds on source text.
func DefaultLimits() Limits {
	return Limits{
		ArchiveEntries:   4096,
		EntryBytes:       64 << 20,
		TotalBytes:       512 << 20,
		CompressionRatio: 200,
		SourceBytes:      8 << 20,
		RichTextBytes:    1 << 20,
		YAMLDepth:        64,
		YAMLNodes:        500_000,
		Diagnostics:      1000,
		Operations:       1_000_000_000,
	}
}

func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	setDefault(&l.ArchiveEntries, d.ArchiveEntries)
	setDefault(&l.EntryBytes, d.EntryBytes)
	setDefault(&l.TotalBytes, d.TotalBytes)
	setDefault(&l.CompressionRatio, d.CompressionRatio)
	setDefault(&l.SourceBytes, d.SourceBytes)
	setDefault(&l.RichTextBytes, d.RichTextBytes)
	setDefault(&l.YAMLDepth, d.YAMLDepth)
	setDefault(&l.YAMLNodes, d.YAMLNodes)
	setDefault(&l.Diagnostics, d.Diagnostics)
	setDefault(&l.Operations, d.Operations)
	return l
}

func setDefault[T int | int64](field *T, value T) {
	if *field <= 0 {
		*field = value
	}
}

// Options controls Parse. The zero value is ready to use.
type Options struct {
	Limits Limits

	// Packages are the other members of a closed package set. When there is at
	// least one, every required relationship and question-bank reference must
	// resolve within the set, and referenced questions are added to the model.
	Packages []Source

	// SupportedExtensions names the extensions the caller interprets. Any other
	// required extension makes the package invalid.
	SupportedExtensions []string

	// ExpectedVersion, when set, must equal the declared MCF version.
	ExpectedVersion string
}

// Severities.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
	SeverityInfo    = "info"
)

// Diagnostic is one finding about a package. Code and Severity are portable
// between implementations; Message is not. Line and Column count from 1 and are
// 0 when unknown.
type Diagnostic struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	File     string `json:"file"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
	ObjectID string `json:"object_id,omitempty"`
}

// String formats the diagnostic as "file:line:column: severity CODE: message".
func (d Diagnostic) String() string {
	where := d.File
	if d.Line > 0 {
		where += fmt.Sprintf(":%d", d.Line)
		if d.Column > 0 {
			where += fmt.Sprintf(":%d", d.Column)
		}
	}
	return fmt.Sprintf("%s: %s %s: %s", where, d.Severity, d.Code, d.Message)
}

// Result is the outcome of Parse. Package is nil unless Valid is true.
type Result struct {
	Package     *Package     `json:"package,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics"`
	Valid       bool         `json:"valid"`
}

// collector gathers diagnostics up to a limit. Errors past the limit still make
// the package invalid.
type collector struct {
	list   []Diagnostic
	limit  int
	failed bool
	full   bool
}

func severityOf(code string) string {
	switch code {
	case "MCF_REMOTE_RESOURCE_UNAVAILABLE", "MCF_RAW_HTML_SANITIZED":
		return SeverityWarning
	case "MCF_EXTENSION_OPTIONAL_UNSUPPORTED", "MCF_FEATURE_FALLBACK":
		return SeverityInfo
	}
	return SeverityError
}

func (c *collector) add(d Diagnostic) {
	if d.Severity == "" {
		d.Severity = severityOf(d.Code)
	}
	if d.Severity == SeverityError {
		c.failed = true
	}
	switch {
	case len(c.list) < c.limit:
		if !slices.Contains(c.list[max(0, len(c.list)-16):], d) {
			c.list = append(c.list, d)
		}
	case !c.full:
		c.full = true
		c.list = append(c.list, Diagnostic{
			Code: "MCF_SECURITY_POLICY_REJECTED", Severity: SeverityWarning,
			Message: "more problems were found than are listed", File: d.File,
		})
	}
}

// has reports whether a diagnostic with this code exists at this position.
func (c *collector) has(code, file string, line, column int) bool {
	return slices.ContainsFunc(c.list, func(d Diagnostic) bool {
		return d.Code == code && d.File == file && d.Line == line && d.Column == column
	})
}

// Parse reads and validates one package and returns its normalized model.
//
// Problems with the package itself are reported as diagnostics in the result.
// The error is non-nil only when the operation could not be completed, for
// example because the context ended or a disk read failed.
func Parse(ctx context.Context, src Source, opt Options) (*Result, error) {
	diags := &collector{limit: opt.Limits.withDefaults().Diagnostics, list: []Diagnostic{}}
	pkg, err := parseSet(ctx, src, opt, diags)
	if err != nil {
		return nil, err
	}
	if diags.failed {
		pkg = nil
	}
	return &Result{Package: pkg, Diagnostics: diags.list, Valid: !diags.failed}, nil
}

// parseSet parses src and resolves it against opt.Packages.
func parseSet(ctx context.Context, src Source, opt Options, diags *collector) (*Package, error) {
	p := &parser{ctx: ctx, limits: opt.Limits.withDefaults(), supported: opt.SupportedExtensions, diags: diags}
	pkg, err := p.parse(src, opt.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	if len(opt.Packages) == 0 {
		if pkg != nil && !diags.failed {
			reportUnresolved(member{pkg, p})
		}
		return pkg, nil
	}
	set := []member{{pkg, p}}
	for i, other := range opt.Packages {
		// Problems in another member are reported under its name.
		name := other.name
		if name == "" {
			name = fmt.Sprintf("package %d", i+1)
		}
		q := &parser{ctx: ctx, limits: p.limits, supported: opt.SupportedExtensions, diags: diags, prefix: name + "/"}
		parsed, err := q.parse(other, "")
		if err != nil {
			return nil, err
		}
		set = append(set, member{parsed, q})
	}
	if !diags.failed {
		resolveSet(set)
	}
	return pkg, nil
}
