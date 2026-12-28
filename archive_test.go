package mcf

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func packed(t testing.TB, src Source) Source {
	t.Helper()
	var out bytes.Buffer
	if err := Pack(src, &out); err != nil {
		t.Fatal(err)
	}
	return OpenZip(bytes.NewReader(out.Bytes()), int64(out.Len()), "packed.mcf.zip")
}

type zipEntry struct {
	name   string
	data   string
	change func(*zip.FileHeader)
}

func buildZip(t testing.TB, entries ...zipEntry) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		if entry.change != nil {
			entry.change(header)
		}
		f, err := w.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(entry.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

var lessonEntries = []zipEntry{
	{name: "manifest.yaml", data: caseManifest},
	{name: "lesson.mcf", data: "---\nid: lesson\ntitle: Lesson\n---\n:::mcf-activity\ntype: notes\nid: a\n:::\nText.\n:::mcf-end\n"},
}

// Offsets of the parts of an archive built by buildZip.
func zipParts(t testing.TB, data []byte) (end, central int, headers []int) {
	t.Helper()
	end = bytes.LastIndex(data, []byte("PK\x05\x06"))
	central = int(binary.LittleEndian.Uint32(data[end+16:]))
	for at := central; at < end; {
		headers = append(headers, at)
		at += 46 + int(binary.LittleEndian.Uint16(data[at+28:])) + int(binary.LittleEndian.Uint16(data[at+30:])) + int(binary.LittleEndian.Uint16(data[at+32:]))
	}
	return end, central, headers
}

func TestHostileArchives(t *testing.T) {
	put16 := func(data []byte, at int, value uint16) { binary.LittleEndian.PutUint16(data[at:], value) }
	put32 := func(data []byte, at int, value uint32) { binary.LittleEndian.PutUint32(data[at:], value) }
	const invalid, limit, policy = "MCF_ARCHIVE_INVALID", "MCF_ARCHIVE_LIMIT_EXCEEDED", "MCF_SECURITY_POLICY_REJECTED"
	extra := func(name, data string, change func(*zip.FileHeader)) []zipEntry {
		return append(append([]zipEntry{}, lessonEntries...), zipEntry{name, data, change})
	}
	mode := func(m fs.FileMode) func(*zip.FileHeader) {
		return func(h *zip.FileHeader) { h.SetMode(m) }
	}
	tests := []struct {
		name    string
		want    string
		entries []zipEntry
		damage  func(data []byte) []byte
	}{
		{name: "valid"},
		{name: "directory entry", entries: extra("assets/", "", nil)},
		{name: "archive comment", damage: func(d []byte) []byte {
			end, _, _ := zipParts(t, d)
			put16(d, end+20, 5)
			return append(d, "hello"...)
		}},
		{name: "empty file", want: invalid, damage: func([]byte) []byte { return nil }},
		{name: "not a zip", want: invalid, damage: func([]byte) []byte { return []byte(strings.Repeat("x", 500)) }},
		{name: "truncated", want: invalid, damage: func(d []byte) []byte { return d[:len(d)-10] }},
		{name: "trailing data", want: invalid, damage: func(d []byte) []byte { return append(d, "tail"...) }},
		{name: "leading data", want: invalid, damage: func(d []byte) []byte { return append([]byte("#!/bin/sh\n"), d...) }},
		{name: "two archives", want: invalid, damage: func(d []byte) []byte { return append(bytes.Clone(d), d...) }},
		{name: "end record in comment", want: invalid, damage: func(d []byte) []byte {
			end, _, _ := zipParts(t, d)
			fake := bytes.Clone(d[end:])
			put16(d, end+20, uint16(len(fake)))
			return append(d, fake...)
		}},
		{name: "duplicate", want: invalid, entries: extra("manifest.yaml", caseManifest, nil)},
		{name: "case collision", want: policy, entries: extra("Lesson.mcf", "x", nil)},
		{name: "unicode collision", want: policy, entries: append(extra("caf\u00e9.txt", "x", nil), zipEntry{name: "cafe\u0301.txt"})},
		{name: "file is directory", want: invalid, entries: extra("lesson.mcf/x", "x", nil)},
		{name: "parent", want: "MCF_PATH_TRAVERSAL", entries: extra("a/../../x", "x", nil)},
		{name: "absolute", want: "MCF_PATH_INVALID", entries: extra("/etc/passwd", "x", nil)},
		{name: "drive", want: "MCF_PATH_INVALID", entries: extra("C:/x", "x", nil)},
		{name: "drive relative", want: "MCF_PATH_INVALID", entries: extra("c:x", "x", nil)},
		{name: "backslash", want: "MCF_PATH_INVALID", entries: extra("a\\b", "x", nil)},
		{name: "backslash parent", want: "MCF_PATH_INVALID", entries: extra("..\\b", "x", nil)},
		{name: "nul", want: "MCF_PATH_INVALID", entries: extra("a\x00b", "x", nil)},
		{name: "empty segment", want: "MCF_PATH_INVALID", entries: extra("a//b", "x", nil)},
		{name: "dot segment", want: "MCF_PATH_INVALID", entries: extra("./b", "x", nil)},
		{name: "empty name", want: "MCF_PATH_INVALID", entries: extra("", "x", nil)},
		{name: "slash only", want: "MCF_PATH_INVALID", entries: extra("/", "", nil)},
		{name: "not utf-8", want: invalid, entries: extra("caf\xe9.txt", "x", func(h *zip.FileHeader) { h.NonUTF8 = true })},
		{name: "long name", want: limit, entries: extra(strings.Repeat("a/", 5000)+"b", "x", nil)},
		{name: "symlink", want: invalid, entries: extra("link", "lesson.mcf", mode(fs.ModeSymlink|0o777))},
		{name: "device", want: invalid, entries: extra("dev", "", mode(fs.ModeDevice|0o600))},
		{name: "socket", want: invalid, entries: extra("sock", "", mode(fs.ModeSocket|0o600))},
		{name: "hard link", want: invalid, entries: extra("link", "", withExtra(0x000d, "\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00lesson.mcf"))},
		{name: "asi link", want: invalid, entries: extra("link", "", withExtra(0x756e, "\x00\x00\x00\x00\xff\xa1\x0a\x00\x00\x00\x00\x00\x00\x00lesson.mcf"))},
		{name: "times in extra field", entries: extra("a.txt", "x", withExtra(0x000d, "\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"))},
		{name: "second name", want: invalid, entries: extra("a.txt", "x", withExtra(0x7075, "\x01\x00\x00\x00\x00../b.txt"))},
		{name: "winzip aes", want: invalid, entries: extra("a.txt", "x", withExtra(0x9901, "\x02\x00AE\x03\x08\x00"))},
		{name: "directory with content", want: invalid, entries: extra("dir/", "", nil), damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put32(d, headers[2]+20, 1)
			put32(d, headers[2]+24, 1)
			return d
		}},
		{name: "ratio", want: limit, entries: extra("zeros", strings.Repeat("\x00", 1<<20), nil)},
		{name: "encrypted flag", want: invalid, damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put16(d, headers[0]+8, 9)
			put16(d, 6, 9)
			return d
		}},
		{name: "unknown method", want: invalid, damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put16(d, headers[0]+10, 12)
			put16(d, 8, 12)
			return d
		}},
		{name: "local name differs", want: invalid, damage: func(d []byte) []byte {
			copy(d[30:], "MANIFEST.yaml")
			return d
		}},
		{name: "local method differs", want: invalid, damage: func(d []byte) []byte { put16(d, 8, 0); return d }},
		{name: "descriptor differs", want: invalid, damage: func(d []byte) []byte {
			d[bytes.Index(d, []byte("PK\x07\x08"))+4]++
			return d
		}},
		{name: "local size differs", want: invalid, damage: func(d []byte) []byte { put32(d, 22, 7); return d }},
		{name: "declared too small", want: invalid, damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put32(d, headers[0]+24, 10)
			return d
		}},
		{name: "declared too large", want: invalid, damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put32(d, headers[0]+24, 200)
			return d
		}},
		{name: "wrong checksum", want: invalid, damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put32(d, headers[0]+16, 1)
			return d
		}},
		{name: "extra compressed bytes", want: invalid, damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put32(d, headers[0]+20, binary.LittleEndian.Uint32(d[headers[0]+20:])+4) // reaches into the descriptor
			return d
		}},
		{name: "damaged data", want: invalid, damage: func(d []byte) []byte {
			for i := 45; i < 60; i++ {
				d[i] ^= 0x55
			}
			return d
		}},
		{name: "overlap", want: invalid, damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put32(d, headers[1]+42, 0)
			return d
		}},
		{name: "overlap inside data", want: invalid, damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put32(d, headers[1]+42, 40)
			return d
		}},
		{name: "offset outside", want: invalid, damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put32(d, headers[1]+42, 0x7fffffff)
			return d
		}},
		{name: "entry count too low", want: invalid, damage: func(d []byte) []byte {
			end, _, _ := zipParts(t, d)
			put16(d, end+8, 1)
			put16(d, end+10, 1)
			return d
		}},
		{name: "entry count too high", want: invalid, damage: func(d []byte) []byte {
			end, _, _ := zipParts(t, d)
			put16(d, end+8, 3)
			put16(d, end+10, 3)
			return d
		}},
		{name: "huge count", want: limit, damage: func(d []byte) []byte {
			end, _, _ := zipParts(t, d)
			put16(d, end+8, 0xfffe)
			put16(d, end+10, 0xfffe)
			return d
		}},
		{name: "directory size", want: invalid, damage: func(d []byte) []byte {
			end, _, _ := zipParts(t, d)
			put32(d, end+12, 0x7ffffff0)
			return d
		}},
		{name: "split archive", want: invalid, damage: func(d []byte) []byte {
			end, _, _ := zipParts(t, d)
			put16(d, end+4, 1)
			return d
		}},
		{name: "missing zip64", want: invalid, damage: func(d []byte) []byte {
			end, _, _ := zipParts(t, d)
			put32(d, end+16, 0xffffffff)
			return d
		}},
		{name: "missing zip64 field", want: invalid, damage: func(d []byte) []byte {
			_, _, headers := zipParts(t, d)
			put32(d, headers[0]+24, 0xffffffff)
			return d
		}},
		{name: "zip64", damage: func(d []byte) []byte { return withZip64(t, d, nil) }},
		{name: "zip64 count lies", want: invalid, damage: func(d []byte) []byte {
			return withZip64(t, d, func(r []byte) { binary.LittleEndian.PutUint64(r[32:], 9) })
		}},
		{name: "zip64 huge offset", want: invalid, damage: func(d []byte) []byte {
			return withZip64(t, d, func(r []byte) { binary.LittleEndian.PutUint64(r[48:], 1<<63) })
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			entries := test.entries
			if entries == nil {
				entries = lessonEntries
			}
			data := buildZip(t, entries...)
			if test.damage != nil {
				data = test.damage(data)
			}
			if dir := os.Getenv("MCF_WRITE_ARCHIVES"); dir != "" { // for scripts/compare
				if err := os.WriteFile(filepath.Join(dir, strings.ReplaceAll(test.name, " ", "-")+".mcf.zip"), data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			result := mustParse(t, OpenZip(bytes.NewReader(data), int64(len(data)), "x.mcf.zip"), Options{})
			got := errorsOf(result)
			if test.want == "" {
				if !result.Valid {
					t.Fatal(result.Diagnostics)
				}
				return
			}
			if result.Valid || !strings.HasPrefix(got[0], test.want+" ") {
				t.Errorf("want %s, got %v", test.want, result.Diagnostics)
			}
		})
	}
}

// withExtra adds one extra field to both headers of an entry.
func withExtra(id uint16, value string) func(*zip.FileHeader) {
	field := binary.LittleEndian.AppendUint16(nil, id)
	field = binary.LittleEndian.AppendUint16(field, uint16(len(value)))
	return func(h *zip.FileHeader) { h.Extra = append(field, value...) }
}

// withZip64 adds a ZIP64 end record and moves the directory offset into it.
func withZip64(t testing.TB, data []byte, damage func(record []byte)) []byte {
	end, central, headers := zipParts(t, data)
	record := make([]byte, zip64EndSize+zip64LocatorSize)
	le := binary.LittleEndian
	le.PutUint32(record, zip64EndSignature)
	le.PutUint64(record[4:], zip64EndSize-12)
	le.PutUint64(record[24:], uint64(len(headers)))
	le.PutUint64(record[32:], uint64(len(headers)))
	le.PutUint64(record[40:], uint64(end-central))
	le.PutUint64(record[48:], uint64(central))
	le.PutUint32(record[zip64EndSize:], zip64LocatorSignature)
	le.PutUint64(record[zip64EndSize+8:], uint64(end))
	le.PutUint32(record[zip64EndSize+16:], 1)
	if damage != nil {
		damage(record)
	}
	tail := bytes.Clone(data[end:])
	le.PutUint32(tail[16:], 0xffffffff)
	return append(append(bytes.Clone(data[:end]), record...), tail...)
}

func TestArchiveLimits(t *testing.T) {
	data := buildZip(t, append([]zipEntry{{name: "a.txt", data: strings.Repeat("a", 1000)}}, lessonEntries...)...)
	for name, limits := range map[string]Limits{
		"entries": {ArchiveEntries: 1}, "entry size": {EntryBytes: 50}, "total size": {TotalBytes: 100}, "ratio": {CompressionRatio: 20},
	} {
		result := mustParse(t, OpenZip(bytes.NewReader(data), int64(len(data)), "x"), Options{Limits: limits})
		if result.Valid || !strings.HasPrefix(errorsOf(result)[0], "MCF_ARCHIVE_LIMIT_EXCEEDED") {
			t.Errorf("%s: %v", name, result.Diagnostics)
		}
	}
	// A nested archive is an ordinary asset: it is never opened.
	nested := append(append([]zipEntry{}, lessonEntries...), zipEntry{name: "inner.mcf.zip", data: string(buildZip(t, zipEntry{name: "../x", data: strings.Repeat("\x00", 1<<20)}))})
	data = buildZip(t, nested...)
	if result := mustParse(t, OpenZip(bytes.NewReader(data), int64(len(data)), "x"), Options{}); !result.Valid {
		t.Error(result.Diagnostics)
	}
}

func TestArchiveFS(t *testing.T) {
	data := buildZip(t, zipEntry{name: "a/b/c.txt", data: "c"}, zipEntry{name: "a/d.txt", data: "d"}, zipEntry{name: "z/"}, zipEntry{name: "top", data: "t"})
	files, err := OpenZip(bytes.NewReader(data), int64(len(data)), "x").FS(context.Background(), Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if err := fstest.TestFS(files, "a/b/c.txt", "a/d.txt", "z", "top"); err != nil {
		t.Error(err)
	}
}

func TestPackIsDeterministic(t *testing.T) {
	files := fstest.MapFS{
		"manifest.yaml": {Data: []byte(caseManifest)},
		"lesson.mcf":    {Data: []byte(lessonEntries[1].data)},
		"zeros.bin":     {Data: make([]byte, 1<<20)}, // would exceed the ratio limit if compressed
		"é.txt":         {Data: []byte("x")},
		".git/config":   {Data: []byte("x")},
		".DS_Store":     {Data: []byte("x")},
	}
	var first, second bytes.Buffer
	if err := Pack(OpenFS(files, "a"), &first); err != nil {
		t.Fatal(err)
	}
	if err := Pack(OpenZip(bytes.NewReader(first.Bytes()), int64(first.Len()), "a"), &second); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Error("packing the archive again changed its bytes")
	}
	r, err := zip.NewReader(bytes.NewReader(first.Bytes()), int64(first.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range r.File {
		names = append(names, f.Name)
		if !f.Modified.IsZero() && f.Modified.Year() != 1980 {
			t.Errorf("%s is dated %v", f.Name, f.Modified)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		rc.Close()
	}
	if got := strings.Join(names, " "); got != "lesson.mcf manifest.yaml zeros.bin é.txt" {
		t.Error(got)
	}
	if result := mustParse(t, OpenZip(bytes.NewReader(first.Bytes()), int64(first.Len()), "a"), Options{}); !result.Valid {
		t.Error(result.Diagnostics)
	}
}

func TestUnpack(t *testing.T) {
	ctx := context.Background()
	data := buildZip(t, append([]zipEntry{{name: "assets/a.txt", data: "a"}}, lessonEntries...)...)
	src := OpenZip(bytes.NewReader(data), int64(len(data)), "x")
	parent := t.TempDir()
	target := filepath.Join(parent, "out")
	if err := Unpack(ctx, src, target, Limits{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "assets", "a.txt")); string(got) != "a" {
		t.Errorf("read %q", got)
	}
	if err := Unpack(ctx, src, target, Limits{}); err == nil {
		t.Error("an existing directory was overwritten")
	}
	bad := buildZip(t, zipEntry{name: "../evil", data: "x"})
	if err := Unpack(ctx, OpenZip(bytes.NewReader(bad), int64(len(bad)), "x"), filepath.Join(parent, "bad"), Limits{}); err == nil {
		t.Error("an unsafe archive was unpacked")
	}
	entries, _ := os.ReadDir(parent)
	if len(entries) != 1 {
		t.Errorf("left behind: %v", entries)
	}
}
