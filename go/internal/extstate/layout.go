package extstate

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Layout is an extension's private state directory, <data root>/<subtree>,
// holding only declared file names (native tmt-extension-state Layout).
type Layout struct {
	Directory string
	files     []string
}

// Layout admission failures, as the native Error kinds.
var (
	errRootNotAbsolute  = errors.New("root not absolute")
	errInvalidFileName  = errors.New("invalid file name")
	errUnsafeDirectory  = errors.New("unsafe directory")
	errUnsafeFile       = errors.New("unsafe file")
	errDirectoryMissing = errors.New("directory missing")
)

func singleName(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name && !filepath.IsAbs(name)
}

func checkRootAndNames(root, subtree string, files []string) error {
	if !filepath.IsAbs(root) {
		return errRootNotAbsolute
	}
	if !singleName(subtree) || slices.ContainsFunc(files, func(name string) bool { return !singleName(name) }) {
		return errInvalidFileName
	}
	return nil
}

// OpenLayout creates the data root and private subtree as needed.
func OpenLayout(dataRoot, subtree string, files []string) (*Layout, error) {
	if err := checkRootAndNames(dataRoot, subtree, files); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dataRoot, 0o700); err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(dataRoot)
	if err != nil {
		return nil, err
	}
	directory := filepath.Join(root, subtree)
	if err := os.Mkdir(directory, 0o700); err == nil {
		parent, err := os.Open(root)
		if err != nil {
			return nil, err
		}
		defer parent.Close()
		if err := parent.Sync(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	return admitLayout(directory, files)
}

// ExistingLayout admits the subtree without creating anything; nil if absent.
func ExistingLayout(dataRoot, subtree string, files []string) (*Layout, error) {
	if err := checkRootAndNames(dataRoot, subtree, files); err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(dataRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	layout, err := admitLayout(filepath.Join(root, subtree), files)
	if errors.Is(err, errDirectoryMissing) {
		return nil, nil
	}
	return layout, err
}

func admitLayout(directory string, files []string) (*Layout, error) {
	link, err := os.Lstat(directory)
	if err == nil && link.Mode()&fs.ModeSymlink != 0 {
		return nil, errUnsafeDirectory
	}
	info, err := sys.FingerprintPath(directory)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.Join(errDirectoryMissing, err)
	}
	if err != nil {
		return nil, err
	}
	if info.Mode&0o170000 != 0o040000 || !owned(info, 0o700) {
		return nil, errUnsafeDirectory
	}
	return &Layout{Directory: directory, files: files}, nil
}

func owned(info sys.FileFingerprint, mode uint32) bool {
	return info.UID == uint32(os.Geteuid()) && info.Mode&0o777 == mode
}

func (l *Layout) path(name string) (string, error) {
	if !slices.Contains(l.files, name) {
		return "", errInvalidFileName
	}
	return filepath.Join(l.Directory, name), nil
}

// createFile creates or opens a declared file 0600, refusing anything else.
func (l *Layout) createFile(name string) (*os.File, error) {
	path, err := l.path(name)
	if err != nil {
		return nil, err
	}
	parent, err := os.Open(l.Directory)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	// Concurrent O_CREATE opens of a missing entry can return ENOENT on
	// Darwin. Elect one creator, then admit the winner through the same
	// no-follow descriptor and ownership checks.
	file, err := sys.OpenEntryNoFollow(parent, name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		file, err = sys.OpenEntryNoFollow(parent, name, os.O_RDWR, 0)
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	info, err := sys.FingerprintFile(file)
	if err != nil || info.Mode&0o170000 != 0o100000 || !owned(info, 0o600) {
		file.Close()
		return nil, errUnsafeFile
	}
	return file, nil
}

// admission maps a layout failure to the native StateError wording.
func admission(path string, err error) *Error {
	switch {
	case errors.Is(err, errRootNotAbsolute), errors.Is(err, errInvalidFileName):
		return &Error{Path: path, Reason: "an absolute admitted state path is required"}
	case errors.Is(err, errUnsafeDirectory), errors.Is(err, errUnsafeFile):
		return &Error{Path: path, Reason: "state must have the required owner, mode and regular-file type"}
	case errors.Is(err, errDirectoryMissing):
		return ioError(path, "admit state path", errors.Unwrap(errors.Join(err)))
	}
	return ioError(path, "admit state path", err)
}

// symlinkRefusal is the error a no-follow open of path gives (ELOOP).
func symlinkRefusal(path string) error {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err == nil {
		file.Close()
		return errors.New("too many levels of symbolic links")
	}
	return err
}

func fingerprintPath(path string) (sys.FileFingerprint, error) { return sys.FingerprintPath(path) }
