package langserver

import (
	"os"
	"path/filepath"
	"testing"
)

func Test_normalizePath_resolves_symlinked_directories(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "modules")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}

	appDir := filepath.Join(real, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "main.tf"), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}

	// An existing file, a file that does not exist yet, and a path whose
	// directory does not exist must all normalize to the same key whether they
	// are reached through the symlink or directly.
	for _, rel := range []string{
		filepath.Join("app", "main.tf"),
		filepath.Join("app", "new.tf"),
		filepath.Join("other", "main.tf"),
	} {
		viaLink, err := normalizePath(filepath.Join(link, rel))
		if err != nil {
			t.Fatalf("normalizePath(%q): %v", filepath.Join(link, rel), err)
		}
		direct, err := normalizePath(filepath.Join(real, rel))
		if err != nil {
			t.Fatalf("normalizePath(%q): %v", filepath.Join(real, rel), err)
		}
		if viaLink != direct {
			t.Fatalf("normalizePath(%q) = %q, want %q", filepath.Join(link, rel), viaLink, direct)
		}
		if !filepath.IsAbs(viaLink) {
			t.Fatalf("normalizePath(%q) = %q, want an absolute path", filepath.Join(link, rel), viaLink)
		}
	}
}
