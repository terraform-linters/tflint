package langserver

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/spf13/afero"
)

// newLangServerFS returns a filesystem that serves the contents of open
// documents from a store keyed by their full normalized path. The rest of the
// filesystem is read from disk.
func newLangServerFS() *langServerFS {
	return &langServerFS{
		Fs:        afero.NewReadOnlyFs(afero.NewOsFs()),
		documents: map[string][]byte{},
	}
}

func normalizePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

type langServerFS struct {
	afero.Fs

	mu        sync.RWMutex
	documents map[string][]byte
}

// SetDocument stores the text of an open document under its full normalized
// path so that files with the same base name in different modules stay distinct.
func (f *langServerFS) SetDocument(path string, content []byte) error {
	path, err := normalizePath(path)
	if err != nil {
		return err
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.documents[path] = content
	return nil
}

func (f *langServerFS) document(path string) ([]byte, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	content, ok := f.documents[path]
	return content, ok
}

func (f *langServerFS) documentsInDir(dir string) map[string][]byte {
	f.mu.RLock()
	defer f.mu.RUnlock()

	docs := map[string][]byte{}
	for path, content := range f.documents {
		if filepath.Dir(path) == dir {
			docs[filepath.Base(path)] = content
		}
	}
	return docs
}

func (f *langServerFS) Open(name string) (afero.File, error) {
	path, err := normalizePath(name)
	if err != nil {
		return nil, err
	}

	if content, ok := f.document(path); ok {
		return memFile(filepath.Base(path), content)
	}
	if info, err := f.Fs.Stat(path); err == nil && info.IsDir() {
		if docs := f.documentsInDir(path); len(docs) != 0 {
			return f.openDir(path, docs)
		}
	}
	return f.Fs.Open(path)
}

func (f *langServerFS) openDir(path string, docs map[string][]byte) (afero.File, error) {
	entries, err := afero.ReadDir(f.Fs, path)
	if err != nil {
		return nil, err
	}

	mem := afero.NewMemMapFs()
	for _, entry := range entries {
		if entry.IsDir() {
			if err := mem.MkdirAll(entry.Name(), 0o755); err != nil {
				return nil, err
			}
			continue
		}
		if err := afero.WriteFile(mem, entry.Name(), []byte{}, 0o644); err != nil {
			return nil, err
		}
	}
	for name, content := range docs {
		if err := afero.WriteFile(mem, name, content, 0o644); err != nil {
			return nil, err
		}
	}
	return mem.Open(".")
}

func (f *langServerFS) Stat(name string) (os.FileInfo, error) {
	path, err := normalizePath(name)
	if err != nil {
		return nil, err
	}

	if content, ok := f.document(path); ok {
		file, err := memFile(filepath.Base(path), content)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return file.Stat()
	}
	return f.Fs.Stat(path)
}

func (f *langServerFS) OpenFile(name string, flag int, perm os.FileMode) (afero.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_APPEND|os.O_CREATE|os.O_TRUNC) == 0 {
		return f.Open(name)
	}
	return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrPermission}
}

func (f *langServerFS) Create(name string) (afero.File, error) {
	return nil, &os.PathError{Op: "create", Path: name, Err: os.ErrPermission}
}

func memFile(name string, content []byte) (afero.File, error) {
	mem := afero.NewMemMapFs()
	if err := afero.WriteFile(mem, name, content, 0o644); err != nil {
		return nil, err
	}
	return mem.Open(name)
}
