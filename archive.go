package mcf

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/flate"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// This file reads ZIP archives itself instead of using archive/zip, because the
// format's safety rules need facts that package does not expose: whether local
// and central headers agree, whether entries overlap, and whether anything
// surrounds the archive. Any disagreement between two places that describe the
// same thing makes the archive invalid, so different readers cannot see
// different content.

const (
	zipLocalSignature      = 0x04034b50
	zipDescriptorSignature = 0x08074b50
	zipCentralSignature    = 0x02014b50
	zipEndSignature        = 0x06054b50
	zip64EndSignature      = 0x06064b50
	zip64LocatorSignature  = 0x07064b50

	zipEndSize          = 22
	zip64EndSize        = 56
	zip64LocatorSize    = 20
	zipMaxDirectorySize = 16 << 20

	zipMaxNameLength = 1024

	zipStored   = 0
	zipDeflated = 8

	zipFlagEncrypted  = 1 << 0
	zipFlagDescriptor = 1 << 3
	zipFlagStrong     = 1 << 6
	zipFlagMasked     = 1 << 13
)

type archiveProblem struct{ code, message string }

func (p *archiveProblem) Error() string { return p.message }

func archiveInvalid(format string, args ...any) *archiveProblem {
	return &archiveProblem{"MCF_ARCHIVE_INVALID", fmt.Sprintf(format, args...)}
}

func archiveLimit(format string, args ...any) *archiveProblem {
	return &archiveProblem{"MCF_ARCHIVE_LIMIT_EXCEEDED", fmt.Sprintf(format, args...)}
}

type archiveEntry struct {
	name       string // without a trailing slash
	directory  bool
	method     uint16
	flags      uint16
	crc        uint32
	compressed int64
	expanded   int64
	header     int64 // local header offset
	data       int64
}

// openArchive validates the whole archive, including the real expansion of
// every entry, and returns its files. The error is for failed reads only.
func openArchive(ctx context.Context, r io.ReaderAt, size int64, limits Limits) (fs.FS, []archiveProblem, error) {
	entries, problems, err := readDirectory(r, size, limits)
	if err == nil && len(problems) == 0 {
		problems, err = checkLocalHeaders(r, entries.start, entries.list)
	}
	archive := &archiveFS{r: r, entries: map[string]*archiveEntry{}, children: map[string][]string{".": nil}}
	if err == nil && len(problems) == 0 {
		problems = append(problems, archive.build(entries.list)...)
	}
	if err == nil && len(problems) == 0 {
		var problem *archiveProblem
		for _, entry := range entries.list {
			if err = ctx.Err(); err != nil {
				break
			}
			if err = entry.expand(contextReaderAt{ctx, r}, io.Discard); errors.As(err, &problem) {
				problems, err = append(problems, *problem), nil
			}
			if err != nil {
				break
			}
		}
	}
	var problem *archiveProblem
	if errors.As(err, &problem) {
		return nil, append(problems, *problem), nil
	}
	if err != nil {
		return nil, nil, err
	}
	return archive, problems, nil
}

type directory struct {
	start int64
	list  []*archiveEntry
}

// readDirectory reads the central directory and applies every check that needs
// no other part of the file. Per-entry problems are collected.
func readDirectory(r io.ReaderAt, size int64, limits Limits) (directory, []archiveProblem, error) {
	start, length, count, err := findDirectory(r, size)
	if err != nil {
		return directory{}, nil, err
	}
	if count > uint64(limits.ArchiveEntries) {
		return directory{}, nil, archiveLimit("the archive has %d entries; the limit is %d", count, limits.ArchiveEntries)
	}
	if length > zipMaxDirectorySize {
		return directory{}, nil, archiveLimit("the archive directory is %d bytes", length)
	}
	data := make([]byte, length)
	if err := readAt(r, data, start); err != nil {
		return directory{}, nil, err
	}
	result := directory{start: start}
	var problems []archiveProblem
	report := func(p *archiveProblem) { problems = append(problems, *p) }
	names := map[string]bool{}
	folded := map[string]string{}
	var total int64
	for range count {
		entry, rest, special, err := readCentralHeader(data)
		if err != nil {
			return directory{}, nil, err
		}
		data = rest
		name := entry.name
		if !utf8.ValidString(name) {
			report(archiveInvalid("an entry name is not valid UTF-8: %q", clip(name)))
			continue
		}
		if len(name) > zipMaxNameLength {
			report(archiveLimit("an entry name is longer than %d bytes: %q", zipMaxNameLength, clip(name)))
			continue
		}
		plain := strings.TrimSuffix(name, "/")
		entry.directory = plain != name
		entry.name = plain
		if code := pathProblem(plain); code != "" {
			report(&archiveProblem{code, fmt.Sprintf("unsafe entry name %q", clip(name))})
		}
		canonical := foldName(plain)
		switch other, exists := folded[canonical]; {
		case names[plain]:
			report(archiveInvalid("entry %q occurs more than once", clip(name)))
		case exists:
			report(&archiveProblem{"MCF_SECURITY_POLICY_REJECTED", fmt.Sprintf("entries %q and %q differ only in letter case or Unicode form", clip(other), clip(name))})
		}
		names[plain] = true
		folded[canonical] = plain
		if special != "" {
			report(archiveInvalid("entry %q is %s", clip(name), special))
		}
		if entry.flags&(zipFlagEncrypted|zipFlagStrong|zipFlagMasked) != 0 {
			report(archiveInvalid("entry %q is encrypted", clip(name)))
		}
		if entry.method != zipStored && entry.method != zipDeflated {
			report(archiveInvalid("entry %q uses unsupported compression method %d", clip(name), entry.method))
		}
		if entry.method == zipStored && entry.compressed != entry.expanded {
			report(archiveInvalid("stored entry %q declares two different sizes", clip(name)))
		}
		if entry.directory && entry.expanded != 0 {
			report(archiveInvalid("directory entry %q has content", clip(name)))
		}
		total += min(entry.expanded, limits.TotalBytes+1)
		switch {
		case entry.expanded > limits.EntryBytes:
			report(archiveLimit("entry %q expands to %d bytes; the limit is %d", clip(name), entry.expanded, limits.EntryBytes))
		case entry.expanded/limits.CompressionRatio > max(entry.compressed, 1),
			entry.expanded > limits.CompressionRatio*max(entry.compressed, 1):
			report(archiveLimit("entry %q is compressed more than %d to 1", clip(name), limits.CompressionRatio))
		case total > limits.TotalBytes:
			return directory{}, append(problems, *archiveLimit("the archive expands to more than %d bytes", limits.TotalBytes)), nil
		}
		result.list = append(result.list, entry)
	}
	if len(data) != 0 {
		report(archiveInvalid("the archive directory holds more than its declared %d entries", count))
	}
	return result, problems, nil
}

// foldName maps names that a case-insensitive or normalizing file system would
// treat as one to the same string.
func foldName(name string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(name)))
}

func readAt(r io.ReaderAt, data []byte, offset int64) error {
	n, err := r.ReadAt(data, offset)
	if n == len(data) {
		return nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		return archiveInvalid("the archive is truncated")
	}
	return err
}

// findDirectory locates the central directory from the end record.
func findDirectory(r io.ReaderAt, size int64) (start, length int64, count uint64, err error) {
	tail := make([]byte, min(size, zipEndSize+0xffff))
	if err := readAt(r, tail, size-int64(len(tail))); err != nil {
		return 0, 0, 0, err
	}
	at := -1
	for i := len(tail) - zipEndSize; i >= 0; i-- {
		if binary.LittleEndian.Uint32(tail[i:]) != zipEndSignature {
			continue
		}
		// A record whose comment does not reach the end of the file means
		// trailing data, or a signature that is only part of the comment.
		if i+zipEndSize+int(binary.LittleEndian.Uint16(tail[i+20:])) != len(tail) {
			continue
		}
		if at >= 0 {
			return 0, 0, 0, archiveInvalid("the archive has two possible end records")
		}
		at = i
	}
	if at < 0 {
		return 0, 0, 0, archiveInvalid("this is not a complete ZIP archive, or data follows its end")
	}
	end := tail[at:]
	endOffset := size - int64(len(tail)) + int64(at)
	u16 := func(i int) uint64 { return uint64(binary.LittleEndian.Uint16(end[i:])) }
	u32 := func(i int) uint64 { return uint64(binary.LittleEndian.Uint32(end[i:])) }
	disk, startDisk, diskCount := u16(4), u16(6), u16(8)
	count = u16(10)
	directoryLength, directoryStart := u32(12), u32(16)
	limit := endOffset
	needs64 := disk == 0xffff || startDisk == 0xffff || diskCount == 0xffff || count == 0xffff || directoryLength == 0xffffffff || directoryStart == 0xffffffff
	locator := make([]byte, zip64LocatorSize)
	has64 := false
	if endOffset >= zip64LocatorSize {
		if err := readAt(r, locator, endOffset-zip64LocatorSize); err != nil {
			return 0, 0, 0, err
		}
		has64 = binary.LittleEndian.Uint32(locator) == zip64LocatorSignature
	}
	if needs64 && !has64 && (count != 0xffff || directoryLength == 0xffffffff || directoryStart == 0xffffffff || disk != 0) {
		return 0, 0, 0, archiveInvalid("the archive refers to a ZIP64 record that is missing")
	}
	if has64 {
		if binary.LittleEndian.Uint32(locator[4:]) != 0 || binary.LittleEndian.Uint32(locator[16:]) != 1 {
			return 0, 0, 0, archiveInvalid("archives split over several files are not supported")
		}
		offset := binary.LittleEndian.Uint64(locator[8:])
		if offset > uint64(endOffset-zip64LocatorSize) || uint64(endOffset-zip64LocatorSize)-offset != zip64EndSize {
			return 0, 0, 0, archiveInvalid("the ZIP64 end record is misplaced")
		}
		record := make([]byte, zip64EndSize)
		if err := readAt(r, record, int64(offset)); err != nil {
			return 0, 0, 0, err
		}
		if binary.LittleEndian.Uint32(record) != zip64EndSignature || binary.LittleEndian.Uint64(record[4:]) != zip64EndSize-12 {
			return 0, 0, 0, archiveInvalid("the ZIP64 end record is malformed")
		}
		agree := func(small *uint64, sentinel, wide uint64) bool {
			if *small == sentinel {
				*small = wide
			}
			return *small == wide
		}
		if !agree(&disk, 0xffff, uint64(binary.LittleEndian.Uint32(record[16:]))) ||
			!agree(&startDisk, 0xffff, uint64(binary.LittleEndian.Uint32(record[20:]))) ||
			!agree(&diskCount, 0xffff, binary.LittleEndian.Uint64(record[24:])) ||
			!agree(&count, 0xffff, binary.LittleEndian.Uint64(record[32:])) ||
			!agree(&directoryLength, 0xffffffff, binary.LittleEndian.Uint64(record[40:])) ||
			!agree(&directoryStart, 0xffffffff, binary.LittleEndian.Uint64(record[48:])) {
			return 0, 0, 0, archiveInvalid("the ZIP and ZIP64 end records disagree")
		}
		limit = int64(offset)
	}
	if disk != 0 || startDisk != 0 || diskCount != count {
		return 0, 0, 0, archiveInvalid("archives split over several files are not supported")
	}
	if directoryStart > uint64(limit) || directoryLength != uint64(limit)-directoryStart {
		return 0, 0, 0, archiveInvalid("the archive directory is not where the end record says it is")
	}
	return int64(directoryStart), int64(directoryLength), count, nil
}

func readCentralHeader(data []byte) (entry *archiveEntry, rest []byte, special string, err error) {
	const fixed = 46
	if len(data) < fixed || binary.LittleEndian.Uint32(data) != zipCentralSignature {
		return nil, nil, "", archiveInvalid("the archive directory is malformed")
	}
	u16 := func(i int) uint16 { return binary.LittleEndian.Uint16(data[i:]) }
	u32 := func(i int) uint32 { return binary.LittleEndian.Uint32(data[i:]) }
	nameLength, extraLength, commentLength := int(u16(28)), int(u16(30)), int(u16(32))
	total := fixed + nameLength + extraLength + commentLength
	if len(data) < total {
		return nil, nil, "", archiveInvalid("the archive directory is malformed")
	}
	entry = &archiveEntry{
		flags: u16(8), method: u16(10), crc: u32(16),
		name: string(data[fixed : fixed+nameLength]),
	}
	extra, err := parseExtra(data[fixed+nameLength:fixed+nameLength+extraLength], entry.name)
	if err != nil {
		return nil, nil, "", err
	}
	compressed, expanded, header, disk := uint64(u32(20)), uint64(u32(24)), uint64(u32(42)), uint64(u16(34))
	if err := extra.widen(&expanded, &compressed, &header); err != nil {
		return nil, nil, "", err
	}
	const huge = 1 << 62
	if compressed > huge || expanded > huge || header > huge {
		return nil, nil, "", archiveInvalid("entry %q declares an impossible size", clip(entry.name))
	}
	if disk != 0 && disk != 0xffff {
		return nil, nil, "", archiveInvalid("archives split over several files are not supported")
	}
	entry.compressed, entry.expanded, entry.header = int64(compressed), int64(expanded), int64(header)

	const dosDirectory = 0x10
	if u32(38)&dosDirectory != 0 && !strings.HasSuffix(entry.name, "/") {
		special = "a directory whose name does not end in a slash"
	}
	mode := u32(38) >> 16
	switch mode & 0o170000 {
	case 0, 0o100000:
	case 0o040000:
		if !strings.HasSuffix(entry.name, "/") {
			special = "a directory whose name does not end in a slash"
		}
	case 0o120000:
		special = "a symbolic link"
	default:
		special = "a special file"
	}
	return entry, data[total:], special, nil
}

// zip64Extra is the ZIP64 extended-information field, when present.
type zip64Extra struct {
	present bool
	data    []byte
}

// parseExtra walks the extra fields. It rejects a Unicode Path field that gives
// the entry a second, different name.
func parseExtra(extra []byte, name string) (zip64Extra, error) {
	var found zip64Extra
	for len(extra) >= 4 {
		id, length := binary.LittleEndian.Uint16(extra), int(binary.LittleEndian.Uint16(extra[2:]))
		if len(extra) < 4+length {
			break // padding, as some tools write; nothing here is trusted
		}
		value := extra[4 : 4+length]
		switch id {
		case 0x0001:
			if found.present {
				return found, archiveInvalid("entry %q has two ZIP64 fields", clip(name))
			}
			found = zip64Extra{true, value}
		case 0x7075:
			if len(value) >= 5 && string(value[5:]) != name {
				return found, archiveInvalid("entry %q has a second name", clip(name))
			}
		case 0x000d:
			if len(value) > 12 { // times and owners, then the target of a link
				return found, archiveInvalid("entry %q is a link", clip(name))
			}
		case 0x756e:
			if len(value) >= 14 && binary.LittleEndian.Uint32(value[6:]) != 0 { // the length of a link target
				return found, archiveInvalid("entry %q is a link", clip(name))
			}
		case 0x9901:
			return found, archiveInvalid("entry %q is encrypted", clip(name))
		}
		extra = extra[4+length:]
	}
	return found, nil
}

// widen replaces 32-bit sentinels with their ZIP64 values, in field order.
func (z zip64Extra) widen(fields ...*uint64) error {
	for _, field := range fields {
		if *field != 0xffffffff {
			continue
		}
		if len(z.data) < 8 {
			if !z.present {
				return archiveInvalid("an entry refers to a ZIP64 field that is missing")
			}
			return archiveInvalid("an entry has a short ZIP64 field")
		}
		*field = binary.LittleEndian.Uint64(z.data)
		z.data = z.data[8:]
	}
	return nil
}

// checkLocalHeaders compares each local header with the directory and finds
// where the entry's data starts. Entries may not overlap each other or the
// directory.
func checkLocalHeaders(r io.ReaderAt, directoryStart int64, entries []*archiveEntry) ([]archiveProblem, error) {
	const fixed = 30
	var problems []archiveProblem
	ordered := slices.SortedFunc(slices.Values(entries), func(a, b *archiveEntry) int { return cmp.Compare(a.header, b.header) })
	var previousEnd int64
	for _, entry := range ordered {
		rawName := entry.name
		if entry.directory {
			rawName += "/"
		}
		invalid := func(format string, args ...any) {
			problems = append(problems, *archiveInvalid("entry %q %s", clip(rawName), fmt.Sprintf(format, args...)))
		}
		if entry.header < previousEnd {
			invalid("overlaps another entry")
			continue
		}
		if entry.header > directoryStart-fixed {
			invalid("lies outside the archive")
			continue
		}
		data := make([]byte, fixed)
		if err := readAt(r, data, entry.header); err != nil {
			return nil, err
		}
		if binary.LittleEndian.Uint32(data) != zipLocalSignature {
			invalid("has no local header")
			continue
		}
		flags, method := binary.LittleEndian.Uint16(data[6:]), binary.LittleEndian.Uint16(data[8:])
		crc := binary.LittleEndian.Uint32(data[14:])
		compressed, expanded := uint64(binary.LittleEndian.Uint32(data[18:])), uint64(binary.LittleEndian.Uint32(data[22:]))
		nameLength, extraLength := int64(binary.LittleEndian.Uint16(data[26:])), int64(binary.LittleEndian.Uint16(data[28:]))
		variable := make([]byte, nameLength+extraLength)
		if err := readAt(r, variable, entry.header+fixed); err != nil {
			return nil, err
		}
		if string(variable[:nameLength]) != rawName {
			invalid("has a different name in its local header (%q)", clip(strings.ToValidUTF8(string(variable[:nameLength]), "?")))
			continue
		}
		const compared = zipFlagEncrypted | zipFlagDescriptor | zipFlagStrong | zipFlagMasked
		if flags&compared != entry.flags&compared || method != entry.method {
			invalid("has a different method or flags in its local header")
			continue
		}
		extra, err := parseExtra(variable[nameLength:], rawName)
		if err != nil {
			return nil, err
		}
		if err := extra.widen(&expanded, &compressed); err != nil {
			return nil, err
		}
		// With a data descriptor the local header may leave these fields zero.
		same := crc == entry.crc && compressed == uint64(entry.compressed) && expanded == uint64(entry.expanded)
		blank := flags&zipFlagDescriptor != 0 && (crc == 0 || crc == entry.crc) &&
			(compressed == 0 || compressed == uint64(entry.compressed)) && (expanded == 0 || expanded == uint64(entry.expanded))
		if !same && !blank {
			invalid("has a different size or checksum in its local header")
			continue
		}
		entry.data = entry.header + fixed + nameLength + extraLength
		if entry.data > directoryStart || entry.compressed > directoryStart-entry.data {
			invalid("runs past the end of the archive's data")
			continue
		}
		previousEnd = entry.data + entry.compressed
		if flags&zipFlagDescriptor != 0 {
			length, err := entry.descriptor(r, directoryStart)
			if err != nil {
				return nil, err
			}
			if length == 0 {
				invalid("has a different size or checksum after its data")
			}
			previousEnd += length
		}
	}
	return problems, nil
}

// descriptor returns the length of the data descriptor behind the entry's data,
// or 0 when there is none that agrees with the directory. It may begin with a
// signature, and its sizes may have 4 or 8 bytes.
func (e *archiveEntry) descriptor(r io.ReaderAt, limit int64) (int64, error) {
	start := e.data + e.compressed
	found := make([]byte, min(24, limit-start))
	if err := readAt(r, found, start); err != nil {
		return 0, err
	}
	for _, signature := range [][]byte{binary.LittleEndian.AppendUint32(nil, zipDescriptorSignature), nil} {
		short := binary.LittleEndian.AppendUint32(bytes.Clone(signature), e.crc)
		long := binary.LittleEndian.AppendUint64(bytes.Clone(short), uint64(e.compressed))
		long = binary.LittleEndian.AppendUint64(long, uint64(e.expanded))
		short = binary.LittleEndian.AppendUint32(short, uint32(e.compressed))
		short = binary.LittleEndian.AppendUint32(short, uint32(e.expanded))
		for _, want := range [][]byte{long, short} {
			if bytes.HasPrefix(found, want) {
				return int64(len(want)), nil
			}
		}
	}
	return 0, nil
}

// expand decompresses the entry into w. It fails unless the data is exactly as
// long as declared, the checksum matches and no compressed bytes are left over.
func (e *archiveEntry) expand(r io.ReaderAt, w io.Writer) error {
	raw := bufio.NewReader(io.NewSectionReader(r, e.data, e.compressed))
	var content io.Reader = raw
	if e.method == zipDeflated {
		inflater := flate.NewReader(raw)
		defer inflater.Close()
		content = inflater
	}
	checksum := crc32.NewIEEE()
	n, err := io.Copy(io.MultiWriter(w, checksum), io.LimitReader(content, e.expanded+1))
	var corrupt flate.CorruptInputError
	switch {
	case errors.As(err, &corrupt), errors.Is(err, io.ErrUnexpectedEOF):
		return archiveInvalid("entry %q has damaged compressed data", clip(e.name))
	case err != nil:
		return err
	case n != e.expanded:
		return archiveInvalid("entry %q does not expand to its declared size", clip(e.name))
	case checksum.Sum32() != e.crc:
		return archiveInvalid("entry %q does not match its checksum", clip(e.name))
	}
	if e.method == zipDeflated {
		// Reading one byte past the content makes sure the final block ended.
		if n, _ := content.Read(make([]byte, 1)); n != 0 {
			return archiveInvalid("entry %q does not expand to its declared size", clip(e.name))
		}
	}
	if _, err := raw.ReadByte(); err != io.EOF {
		return archiveInvalid("entry %q has extra compressed data", clip(e.name))
	}
	return nil
}

type contextReaderAt struct {
	ctx context.Context
	r   io.ReaderAt
}

func (c contextReaderAt) ReadAt(b []byte, offset int64) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.ReadAt(b, offset)
}

// archiveFS is a read-only fs.FS over a validated archive. Opening a file
// expands it in memory.
type archiveFS struct {
	r        io.ReaderAt
	entries  map[string]*archiveEntry
	children map[string][]string // sorted names; one key per directory
}

func (a *archiveFS) build(entries []*archiveEntry) []archiveProblem {
	var problems []archiveProblem
	var addDirectory func(name string)
	addDirectory = func(name string) {
		if _, ok := a.children[name]; ok {
			return
		}
		a.children[name] = nil
		parent := path.Dir(name)
		addDirectory(parent)
		a.children[parent] = append(a.children[parent], path.Base(name))
	}
	for _, entry := range entries {
		if entry.directory {
			addDirectory(entry.name)
			continue
		}
		parent := path.Dir(entry.name)
		addDirectory(parent)
		a.entries[entry.name] = entry
		a.children[parent] = append(a.children[parent], path.Base(entry.name))
	}
	for _, name := range sortedKeys(a.entries) {
		if _, ok := a.children[name]; ok {
			problems = append(problems, *archiveInvalid("%q is both a file and a directory", clip(name)))
		}
	}
	for _, names := range a.children {
		slices.Sort(names)
	}
	return problems
}

func (a *archiveFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if entry, ok := a.entries[name]; ok {
		var content bytes.Buffer
		content.Grow(int(entry.expanded))
		if err := entry.expand(a.r, &content); err != nil {
			return nil, &fs.PathError{Op: "open", Path: name, Err: err}
		}
		return &archiveFile{archiveInfo{path.Base(name), entry.expanded, false}, bytes.NewReader(content.Bytes())}, nil
	}
	if _, ok := a.children[name]; ok {
		return &archiveDir{archiveInfo: archiveInfo{path.Base(name), 0, true}, entries: a.list(name)}, nil
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

// Stat implements fs.StatFS without expanding the file.
func (a *archiveFS) Stat(name string) (fs.FileInfo, error) {
	if entry, ok := a.entries[name]; ok {
		return archiveInfo{path.Base(name), entry.expanded, false}, nil
	}
	if _, ok := a.children[name]; ok {
		return archiveInfo{path.Base(name), 0, true}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
}

func (a *archiveFS) list(directory string) []fs.DirEntry {
	var list []fs.DirEntry
	for _, name := range a.children[directory] {
		if info, err := a.Stat(path.Join(directory, name)); err == nil {
			list = append(list, fs.FileInfoToDirEntry(info))
		}
	}
	return list
}

type archiveInfo struct {
	name      string
	size      int64
	directory bool
}

func (i archiveInfo) Name() string       { return i.name }
func (i archiveInfo) Size() int64        { return i.size }
func (i archiveInfo) ModTime() time.Time { return time.Time{} }
func (i archiveInfo) IsDir() bool        { return i.directory }
func (i archiveInfo) Sys() any           { return nil }
func (i archiveInfo) Mode() fs.FileMode {
	if i.directory {
		return fs.ModeDir | 0o555
	}
	return 0o444
}

type archiveFile struct {
	archiveInfo
	*bytes.Reader
}

func (f *archiveFile) Size() int64                { return f.archiveInfo.size }
func (f *archiveFile) Stat() (fs.FileInfo, error) { return f.archiveInfo, nil }
func (f *archiveFile) Close() error               { return nil }

type archiveDir struct {
	archiveInfo
	entries []fs.DirEntry
}

func (d *archiveDir) Stat() (fs.FileInfo, error) { return d.archiveInfo, nil }
func (d *archiveDir) Close() error               { return nil }
func (d *archiveDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.name, Err: errors.New("is a directory")}
}

func (d *archiveDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if n <= 0 || n > len(d.entries) {
		if n > 0 && len(d.entries) == 0 {
			return nil, io.EOF
		}
		n = len(d.entries)
	}
	list := d.entries[:n]
	d.entries = d.entries[n:]
	return list, nil
}
