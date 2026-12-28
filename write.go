package mcf

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// WriteSource turns a package model back into MCF source: manifest.yaml,
// chapter, lesson and question-bank files by package path. The caller copies
// asset files itself.
//
// Output is deterministic, keeps the declared MCF version, and keeps every
// field of the model including optional extensions, so parsing it again gives
// an equal model. Comments and the original YAML layout are not part of the
// model and are lost. Questions that were resolved from a bank are written as
// the references they came from.
//
// WriteSource checks only that the text can be read back. Call Parse on the
// result to validate it.
func WriteSource(p *Package) (map[string][]byte, error) {
	edition := editions[p.MCF]
	if edition == nil {
		return nil, fmt.Errorf("mcf: MCF version %q is not supported", p.MCF)
	}
	out := map[string][]byte{}
	add := func(file string, data []byte) error {
		if problem := pathProblem(file); problem != "" {
			return fmt.Errorf("mcf: %q is not a permitted package path", file)
		}
		if _, ok := out[file]; ok {
			return fmt.Errorf("mcf: two parts of the package use the file %s", file)
		}
		out[file] = data
		return nil
	}
	manifest, err := fieldsOf(p, "entry", "chapters", "lessons", "lesson", "bank", "questions")
	if err != nil {
		return nil, err
	}
	if edition.legacy { // which has only courses and no kind field
		manifest.remove("kind")
	}
	sources := func(list []string) *node {
		n := &node{kind: kindList}
		for _, source := range list {
			n.items = append(n.items, mapping("source", source))
		}
		return n
	}
	switch p.Kind {
	case KindCourse:
		var directories []string
		for i := range p.Chapters {
			c := &p.Chapters[i]
			directories = append(directories, c.Source)
			fields, err := fieldsOf(c, "source", "lessons")
			if err != nil {
				return nil, err
			}
			lessons := &node{kind: kindList}
			for j := range c.Lessons {
				relative, ok := strings.CutPrefix(c.Lessons[j].Source, path.Clean(c.Source)+"/")
				if !ok {
					return nil, fmt.Errorf("mcf: lesson %s is not inside chapter directory %s", c.Lessons[j].Source, c.Source)
				}
				lessons.items = append(lessons.items, &node{kind: kindString, str: relative})
			}
			fields.set("lessons", lessons)
			if err := add(path.Clean(c.Source)+"/chapter.yaml", formatYAML(fields)); err != nil {
				return nil, err
			}
		}
		manifest.set("chapters", sources(directories))
	case KindModule:
		var list []string
		for i := range p.Lessons {
			list = append(list, p.Lessons[i].Source)
		}
		manifest.set("lessons", sources(list))
	case KindLesson, KindQuestionBank:
		manifest.set("entry", &node{kind: kindString, str: p.Entry})
	}
	if p.Kind == KindQuestionBank {
		if p.Bank == nil {
			return nil, errors.New("mcf: the question bank has no header")
		}
		bank, err := fieldsOf(p.Bank)
		if err != nil {
			return nil, err
		}
		questions := &node{kind: kindList}
		for i := range p.Questions {
			q, err := questionFields(&p.Questions[i], edition)
			if err != nil {
				return nil, err
			}
			questions.items = append(questions.items, q)
		}
		bank.set("questions", questions)
		if err := add(p.Entry, formatYAML(bank)); err != nil {
			return nil, err
		}
	}
	for _, lesson := range p.AllLessons() {
		data, err := writeLesson(lesson, edition)
		if err != nil {
			return nil, err
		}
		if err := add(lesson.Source, data); err != nil {
			return nil, err
		}
	}
	return out, add(manifestFile, formatYAML(manifest))
}

func questionFields(q *Question, edition *edition) (*node, error) {
	fields, err := fieldsOf(q, "source_reference")
	if err != nil {
		return nil, err
	}
	if edition.legacy {
		fields.remove("evaluation")
	}
	return fields, nil
}

func writeLesson(lesson *Lesson, edition *edition) ([]byte, error) {
	front, err := fieldsOf(lesson, "source", "activities")
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteString("---\n")
	out.Write(formatYAML(front))
	out.WriteString("---\n")
	for i := range lesson.Activities {
		a := &lesson.Activities[i]
		header, err := fieldsOf(a, "content", "questions", "question_references", "blocks")
		if err != nil {
			return nil, err
		}
		body, err := activityBody(a, edition)
		if err != nil {
			return nil, fmt.Errorf("mcf: %s: activity %s: %w", lesson.Source, a.ID, err)
		}
		out.WriteString("\n:::mcf-activity\n")
		out.Write(formatYAML(header))
		out.WriteString(":::\n")
		if body != "" {
			out.WriteString(body + "\n")
		}
		out.WriteString(":::mcf-end\n")
	}
	strict := *edition
	strict.legacy = false
	lexed, problems := lexLesson(out.String(), &strict)
	if len(problems) > 0 {
		return nil, fmt.Errorf("mcf: %s: line %d: %s", lesson.Source, problems[0].line, problems[0].message)
	}
	if len(lexed.activities) != len(lesson.Activities) {
		return nil, fmt.Errorf("mcf: %s: an activity's content contains a line that starts or ends an activity", lesson.Source)
	}
	return out.Bytes(), nil
}

// activityBody replaces the placeholders in Content with question fences.
func activityBody(a *Activity, edition *edition) (string, error) {
	fences := map[string]string{}
	add := func(line, info string, fields *node) error {
		if _, ok := fences[line]; ok {
			return fmt.Errorf("a question occurs twice: %s", line)
		}
		fences[line] = formatFence(info, fields)
		return nil
	}
	for i := range a.Questions {
		q := &a.Questions[i]
		if q.SourceReference != nil {
			continue
		}
		fields, err := questionFields(q, edition)
		if err == nil {
			err = add(questionPlaceholder(q), "mcf-question", fields)
		}
		if err != nil {
			return "", err
		}
	}
	for _, reference := range a.QuestionReferences {
		if edition.blocks && fences[referencePlaceholder(reference)] != "" {
			continue // the same question may be referred to twice
		}
		fields, err := fieldsOf(reference)
		if err == nil {
			err = add(referencePlaceholder(reference), "mcf-question-ref", fields)
		}
		if err != nil {
			return "", err
		}
	}
	if edition.blocks {
		return blocksBody(a, fences)
	}
	if a.Content == "" && len(fences) == 0 {
		return "", nil
	}
	lines := strings.Split(a.Content, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		fence, ok := fences[lines[i]]
		if !ok {
			out = append(out, lines[i])
			continue
		}
		delete(fences, lines[i])
		if edition.legacy { // the model adds a blank line on each side
			if len(out) > 0 && out[len(out)-1] == "" {
				out = out[:len(out)-1]
			}
			if i+1 < len(lines) && lines[i+1] == "" {
				i++
			}
		}
		out = append(out, fence)
	}
	if len(fences) > 0 {
		return "", fmt.Errorf("the content has no placeholder line %s", sortedKeys(fences)[0])
	}
	return strings.Join(out, "\n"), nil
}

// formatFence writes a value as an MCF fence, with enough backticks for its text.
func formatFence(info string, fields *node) string {
	text := string(formatYAML(fields))
	length := 3
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		length = max(length, len(l)-len(strings.TrimLeft(l, "`"))+1)
	}
	fence := strings.Repeat("`", length)
	return fence + info + "\n" + text + fence
}

// blocksBody writes the body of an MCF 1.2 activity. Blocks says what comes
// where and Content how many blank lines are in between; they must agree.
func blocksBody(a *Activity, fences map[string]string) (string, error) {
	lines := strings.Split(a.Content, "\n")
	var out []string
	at := 0
	blanks := func() {
		for at < len(lines) && strings.Trim(lines[at], " \t") == "" {
			out = append(out, lines[at])
			at++
		}
	}
	for i := range a.Blocks {
		b := &a.Blocks[i]
		blanks()
		text, fence := b.Content, ""
		switch b.Kind {
		case BlockMarkdown:
		case BlockQuestion:
			text = questionPlaceholder(&Question{ID: b.ID})
			fence = fences[text]
			delete(fences, text)
		case BlockQuestionReference:
			text = referencePlaceholder(Reference{Bank: b.Bank, Question: b.Question})
			fence = fences[text] // which may occur more than once
		case BlockFigure, BlockSteps:
			source := b.Figure
			if b.Kind == BlockSteps {
				source = b.Steps
			}
			n, err := blockNode(source)
			if err != nil {
				return "", fmt.Errorf("a %s block cannot be read: %w", b.Kind, err)
			}
			text, fence = blockPlaceholder(b.Kind, n.get("id").text()), formatFence("mcf-"+b.Kind, n)
		default:
			return "", fmt.Errorf("unknown block kind %q", b.Kind)
		}
		expected := strings.Split(text, "\n")
		if at+len(expected) > len(lines) || !slices.Equal(lines[at:at+len(expected)], expected) {
			return "", fmt.Errorf("the content does not have %q where the blocks have it", clip(expected[0]))
		}
		at += len(expected)
		if b.Kind == BlockMarkdown {
			out = append(out, expected...)
		} else if fence == "" {
			return "", fmt.Errorf("the question of a block does not exist: %s", text)
		} else {
			out = append(out, fence)
		}
	}
	blanks()
	if at < len(lines) {
		return "", fmt.Errorf("the content goes on after the last block: %q", clip(lines[at]))
	}
	for line := range fences {
		if !strings.HasPrefix(line, "<div data-mcf-question-ref=") {
			return "", fmt.Errorf("no block stands for a question: %s", line)
		}
	}
	return strings.Join(out, "\n"), nil
}

// fieldsOf converts a model value to a YAML mapping in field order.
func fieldsOf(value any, skip ...string) (*node, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	n, err := nodeFromJSON(decoder)
	if err != nil {
		return nil, err
	}
	for _, name := range skip {
		n.remove(name)
	}
	return n, nil
}

func nodeFromJSON(decoder *json.Decoder) (*node, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token := token.(type) {
	case nil:
		return &node{kind: kindNull}, nil
	case bool:
		return &node{kind: kindBool, bool: token}, nil
	case float64:
		return &node{kind: kindNumber, num: token}, nil
	case string:
		return &node{kind: kindString, str: token}, nil
	}
	n := &node{kind: kindMap}
	if token == json.Delim('[') {
		n.kind = kindList
	}
	for decoder.More() {
		if n.kind == kindMap {
			name, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			n.keys = append(n.keys, key{name: name.(string)})
		}
		item, err := nodeFromJSON(decoder)
		if err != nil {
			return nil, err
		}
		n.items = append(n.items, item)
	}
	_, err = decoder.Token() // the closing bracket
	return n, err
}

func mapping(name, value string) *node {
	return &node{kind: kindMap, keys: []key{{name: name}}, items: []*node{{kind: kindString, str: value}}}
}

func (n *node) set(name string, value *node) {
	n.remove(name)
	n.keys = append(n.keys, key{name: name})
	n.items = append(n.items, value)
}

func (n *node) remove(name string) {
	if i := slices.IndexFunc(n.keys, func(k key) bool { return k.name == name }); i >= 0 {
		n.keys = slices.Delete(n.keys, i, i+1)
		n.items = slices.Delete(n.items, i, i+1)
	}
}

// formatYAML writes a value as block-style YAML. Any reader of the MCF YAML
// profile gets the same value back. Strings follow the advice of MCF 1.1
// section 4.1: single quotes for one line, a literal block for several.
func formatYAML(n *node) []byte {
	var out bytes.Buffer
	writeBlock(&out, n, 0)
	return out.Bytes()
}

// writeBlock writes n starting at the current column, which is indent, and ends
// with a line feed.
func writeBlock(out *bytes.Buffer, n *node, indent int) {
	margin := strings.Repeat(" ", indent)
	switch {
	case n.kind == kindMap && len(n.items) > 0:
		for i, k := range n.keys {
			if i > 0 {
				out.WriteString(margin)
			}
			out.WriteString(formatString(k.name))
			out.WriteByte(':')
			writeValue(out, n.items[i], indent)
		}
	case n.kind == kindList && len(n.items) > 0:
		for i, item := range n.items {
			if i > 0 {
				out.WriteString(margin)
			}
			out.WriteString("- ")
			writeBlock(out, item, indent+2)
		}
	case n.kind == kindString:
		writeText(out, n.str, indent)
	default:
		out.WriteString(formatScalar(n) + "\n")
	}
}

func writeValue(out *bytes.Buffer, n *node, indent int) {
	if (n.kind == kindMap || n.kind == kindList) && len(n.items) > 0 {
		out.WriteString("\n" + strings.Repeat(" ", indent+2))
		writeBlock(out, n, indent+2)
		return
	}
	out.WriteByte(' ')
	writeBlock(out, n, indent+2)
}

func formatScalar(n *node) string {
	switch n.kind {
	case kindMap:
		return "{}"
	case kindList:
		return "[]"
	case kindBool:
		return strconv.FormatBool(n.bool)
	case kindNumber:
		return formatNumber(n.num)
	}
	return "null"
}

func formatNumber(value float64) string {
	if value == math.Trunc(value) && math.Abs(value) < 1e15 {
		return strconv.FormatFloat(value, 'f', -1, 64)
	}
	s := strconv.FormatFloat(value, 'g', -1, 64)
	// YAML 1.1 parsers take a number with an exponent but no point for a string.
	if mantissa, exponent, ok := strings.Cut(s, "e"); ok && !strings.Contains(mantissa, ".") {
		s = mantissa + ".0e" + exponent
	}
	return s
}

// writeText writes a string value whose continuation lines, if any, are
// indented by indent spaces.
func writeText(out *bytes.Buffer, s string, indent int) {
	trimmed := strings.TrimRight(s, "\n")
	if !strings.Contains(s, "\n") || trimmed == "" || needsEscape(strings.ReplaceAll(s, "\t", "")) {
		out.WriteString(formatString(s) + "\n")
		return
	}
	out.WriteByte('|')
	if first := strings.TrimLeft(s, "\n")[0]; first == ' ' || first == '\t' {
		out.WriteByte('2') // the indentation cannot be detected from this line
	}
	switch len(s) - len(trimmed) {
	case 0:
		out.WriteByte('-')
	case 1:
	default:
		out.WriteByte('+')
	}
	out.WriteByte('\n')
	margin := strings.Repeat(" ", max(indent, 2))
	for _, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		if line != "" {
			out.WriteString(margin + line)
		}
		out.WriteByte('\n')
	}
}

var (
	plainText   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_./-]*(?: [A-Za-z0-9_./(),-]+)*$`)
	yamlKeyword = regexp.MustCompile(`^(?i:null|true|false|yes|no|on|off|y|n)$`)
)

// formatString writes a string on one line.
func formatString(s string) string {
	if plainText.MatchString(s) && !yamlKeyword.MatchString(s) {
		return s
	}
	if !strings.Contains(s, "\n") && !needsEscape(s) {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\t':
			out.WriteString(`\t`)
		case printable(r):
			out.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(&out, `\x%02X`, r)
		case r <= 0xffff:
			fmt.Fprintf(&out, `\u%04X`, r)
		default:
			fmt.Fprintf(&out, `\U%08X`, r)
		}
	}
	out.WriteByte('"')
	return out.String()
}

// needsEscape reports whether s has characters other than line feeds that only
// a double-quoted string can hold.
func needsEscape(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r != '\n' && !printable(r) })
}

func printable(r rune) bool {
	return r != '\ufeff' && r != '\u2028' && r != '\u2029' && (unicode.IsPrint(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) || unicode.Is(unicode.Zs, r)) && r != utf8.RuneError
}

// packTime is the timestamp of every packed entry, the earliest ZIP can hold.
var packTime = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

// Pack writes src as an .mcf.zip archive. The same files always give the same
// bytes with the same Go release: entries are sorted by name and carry no real
// timestamps, owners or permissions.
//
// Names that begin with a dot, such as .git, are left out. Pack does not
// validate the content; parse the result, or the source, for that.
func Pack(src Source, w io.Writer) error {
	limits := DefaultLimits()
	fsys, err := src.FS(context.Background(), limits)
	if err != nil {
		return err
	}
	var names []string
	folded := map[string]string{}
	err = fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name != "." && strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		info, err := fs.Stat(fsys, name) // follows links that stay inside
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("mcf: %s is not a regular file", name)
		}
		if pathProblem(name) != "" || !utf8.ValidString(name) {
			return fmt.Errorf("mcf: %q is not a permitted package path", name)
		}
		if other, ok := folded[foldName(name)]; ok {
			return fmt.Errorf("mcf: %s and %s differ only in letter case or Unicode form", other, name)
		}
		folded[foldName(name)] = name
		names = append(names, name)
		if len(names) > limits.ArchiveEntries {
			return fmt.Errorf("mcf: the package has more than %d files", limits.ArchiveEntries)
		}
		return nil
	})
	if err != nil {
		return err
	}
	slices.Sort(names)
	archive := zip.NewWriter(w)
	total := int64(0)
	var compressed bytes.Buffer
	deflater, err := flate.NewWriter(&compressed, flate.BestCompression)
	if err != nil {
		return err
	}
	for _, name := range names {
		data, err := (&files{fsys: fsys}).read(name, limits.EntryBytes)
		if err != nil {
			return fmt.Errorf("mcf: %s: %w", name, err)
		}
		if total += int64(len(data)); total > limits.TotalBytes {
			return fmt.Errorf("mcf: the package is larger than %d bytes", limits.TotalBytes)
		}
		compressed.Reset()
		deflater.Reset(&compressed)
		if _, err := deflater.Write(data); err != nil {
			return err
		}
		if err := deflater.Close(); err != nil {
			return err
		}
		header := &zip.FileHeader{
			Name:               name,
			Method:             zip.Deflate,
			Modified:           packTime,
			CreatorVersion:     3<<8 | 20,
			ReaderVersion:      20,
			CRC32:              crc32.ChecksumIEEE(data),
			UncompressedSize64: uint64(len(data)),
			ExternalAttrs:      0o100644 << 16,
		}
		header.ModifiedDate = 1<<5 | 1 // 1980-01-01; CreateRaw ignores Modified
		if !isASCII(name) {
			header.Flags = 1 << 11
		}
		content := compressed.Bytes()
		// Store what does not shrink, and what would shrink so much that readers
		// take it for a decompression bomb.
		if len(content) >= len(data) || int64(len(data)) > limits.CompressionRatio*int64(len(content)) {
			header.Method, content = zip.Store, data
		}
		header.CompressedSize64 = uint64(len(content))
		entry, err := archive.CreateRaw(header)
		if err != nil {
			return err
		}
		if _, err := entry.Write(content); err != nil {
			return err
		}
	}
	return archive.Close()
}

func isASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r >= utf8.RuneSelf })
}

// Unpack writes the files of src into dir, which must not exist yet. An unsafe
// archive is refused before anything is written, and a failure leaves no
// directory behind.
func Unpack(ctx context.Context, src Source, dir string, limits Limits) error {
	fsys, err := src.FS(ctx, limits)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("mcf: %s already exists", dir)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	staging, err := os.MkdirTemp(filepath.Dir(dir), ".mcf-unpack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	root, err := os.OpenRoot(staging)
	if err != nil {
		return err
	}
	defer root.Close()
	err = fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		if entry.IsDir() {
			return root.Mkdir(name, 0o755)
		}
		from, err := fsys.Open(name)
		if err != nil {
			return err
		}
		defer from.Close()
		to, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(to, from); err != nil {
			to.Close()
			return err
		}
		return to.Close()
	})
	if err != nil {
		return err
	}
	if err := root.Close(); err != nil { // Windows does not rename an open directory
		return err
	}
	if err := os.Chmod(staging, 0o755); err != nil {
		return err
	}
	return os.Rename(staging, dir)
}
