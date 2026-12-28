package mcf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// Source is an unparsed package: a directory tree or an .mcf.zip archive.
// Create one with OpenFile, OpenDir, OpenFS or OpenZip. The zero Source is not
// usable.
type Source struct {
	name    string
	fsys    fs.FS       // directory form
	zip     io.ReaderAt // archive form
	size    int64
	closer  io.Closer
	written map[string][]byte // see files
}

// OpenDir returns the package in a directory. Symbolic links that leave the
// directory are not followed.
func OpenDir(dir string) (Source, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Source{}, err
	}
	return Source{name: filepath.Base(dir), fsys: root.FS(), closer: root}, nil
}

// OpenFS returns the package at the root of fsys. The name appears in messages.
func OpenFS(fsys fs.FS, name string) Source {
	return Source{name: name, fsys: fsys}
}

// OpenZip returns the package in a ZIP archive of the given size. Entries are
// read in memory and never written to disk. A malformed archive is reported by
// Parse, not here.
func OpenZip(r io.ReaderAt, size int64, name string) Source {
	return Source{name: name, zip: r, size: size}
}

// OpenFile returns the package at a path, which is a directory or an archive.
func OpenFile(name string) (Source, error) {
	info, err := os.Stat(name)
	if err != nil {
		return Source{}, err
	}
	if info.IsDir() {
		return OpenDir(name)
	}
	if !info.Mode().IsRegular() {
		return Source{}, fmt.Errorf("%s is not a directory or regular file", name)
	}
	f, err := os.Open(name)
	if err != nil {
		return Source{}, err
	}
	src := OpenZip(f, info.Size(), filepath.Base(name))
	src.closer = f
	return src, nil
}

// Name returns the name used for the source in messages.
func (s Source) Name() string { return s.name }

// IsArchive reports whether the source is a ZIP archive.
func (s Source) IsArchive() bool { return s.zip != nil }

// Close releases what OpenDir or OpenFile opened. It does nothing for the other
// kinds of source.
func (s Source) Close() error {
	if s.closer == nil {
		return nil
	}
	return s.closer.Close()
}

// FS returns the package's files, for example to serve its assets. An archive
// is checked against the limits first; if it is unsafe, the error is an
// *ArchiveError. The files stay usable until the Source is closed.
func (s Source) FS(ctx context.Context, limits Limits) (fs.FS, error) {
	var problems []Diagnostic
	opened, err := s.open(ctx, limits.withDefaults(), func(d Diagnostic) { problems = append(problems, d) })
	if err != nil {
		return nil, err
	}
	if opened == nil {
		return nil, &ArchiveError{problems}
	}
	return opened.fsys, nil
}

// ArchiveError says why an archive was refused.
type ArchiveError struct{ Diagnostics []Diagnostic }

func (e *ArchiveError) Error() string {
	if len(e.Diagnostics) == 0 {
		return "archive refused"
	}
	return e.Diagnostics[0].String()
}

// open returns the files, or nil after reporting why an archive is unusable.
func (s Source) open(ctx context.Context, limits Limits, report func(Diagnostic)) (*files, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch {
	case s.zip != nil:
		archive, problems, err := openArchive(ctx, s.zip, s.size, limits)
		if err != nil {
			return nil, err
		}
		for _, problem := range problems {
			report(Diagnostic{Code: problem.code, Message: problem.message, File: s.name})
		}
		if len(problems) > 0 {
			return nil, nil
		}
		return &files{fsys: archive}, nil
	case s.fsys != nil:
		return &files{fsys: s.fsys, written: s.written}, nil
	}
	return nil, errors.New("mcf: Source was not opened")
}

// files looks up package paths. Names are compared exactly even when the
// underlying file system ignores case.
type files struct {
	fsys    fs.FS
	written map[string][]byte // files that replace or join those of fsys
	listing map[string]map[string]bool
}

func (f *files) stat(name string) (directory, found bool, err error) {
	if !fs.ValidPath(name) {
		return false, false, nil
	}
	if _, ok := f.written[name]; ok {
		return false, true, nil
	}
	if name != "." {
		for dir, base := path.Split(name); ; dir, base = path.Split(strings.TrimSuffix(dir, "/")) {
			parent := path.Clean("./" + dir)
			names, ok := f.listing[parent]
			if !ok {
				entries, err := fs.ReadDir(f.fsys, parent)
				if err != nil && !missing(err) {
					return false, false, lookupError(err)
				}
				names = make(map[string]bool, len(entries))
				for _, entry := range entries {
					names[entry.Name()] = true
				}
				if f.listing == nil {
					f.listing = map[string]map[string]bool{}
				}
				f.listing[parent] = names
			}
			if !names[base] {
				return false, false, nil
			}
			if dir == "" {
				break
			}
		}
	}
	info, err := fs.Stat(f.fsys, name)
	if err != nil {
		if missing(err) {
			return false, false, nil
		}
		return false, false, lookupError(err)
	}
	return info.IsDir(), info.IsDir() || info.Mode().IsRegular(), nil
}

// missing reports errors that mean the package has no such file.
func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP)
}

// errEscapes marks a symbolic link that leaves the package directory.
var errEscapes = errors.New("the path leaves the package through a symbolic link")

func lookupError(err error) error {
	if strings.Contains(err.Error(), "path escapes from parent") { // os.Root has no exported error for this
		return errEscapes
	}
	return err
}

var errTooLarge = errors.New("file is too large")

func (f *files) read(name string, limit int64) ([]byte, error) {
	if data, ok := f.written[name]; ok {
		return data, nil
	}
	directory, found, err := f.stat(name)
	if err != nil {
		return nil, err
	}
	if !found || directory {
		return nil, fs.ErrNotExist
	}
	file, err := f.fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errTooLarge
	}
	return data, nil
}
