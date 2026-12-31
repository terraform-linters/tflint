package cmd

import (
	"os"
	"path/filepath"
	"testing"
)

func Test_trimWorkingDir(t *testing.T) {
	root := t.TempDir()
	wd := filepath.Join(root, "module")
	link := filepath.Join(root, "link")
	if err := os.MkdirAll(filepath.Join(wd, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	symlinkErr := os.Symlink(wd, link)

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "relative", path: "main.tf", want: "main.tf"},
		{name: "relative with directory", path: filepath.Join("nested", "main.tf"), want: filepath.Join("nested", "main.tf")},
		// The file does not need to exist, rules can report files that are missing
		{name: "absolute", path: filepath.Join(wd, "main.tf"), want: "main.tf"},
		{name: "absolute through a symlink", path: filepath.Join(link, "main.tf"), want: "main.tf"},
		{name: "absolute in a nested directory", path: filepath.Join(wd, "nested", "main.tf"), want: filepath.Join(wd, "nested", "main.tf")},
		{name: "absolute in the parent directory", path: filepath.Join(root, "main.tf"), want: filepath.Join(root, "main.tf")},
		{name: "absolute in a missing directory", path: filepath.Join(root, "missing", "main.tf"), want: filepath.Join(root, "missing", "main.tf")},
	}

	for _, dir := range []string{wd, link} {
		for _, test := range tests {
			t.Run(filepath.Base(dir)+"/"+test.name, func(t *testing.T) {
				if symlinkErr != nil && (dir == link || test.name == "absolute through a symlink") {
					t.Skipf("symlinks are not available: %s", symlinkErr)
				}
				t.Chdir(dir)

				if got := trimWorkingDir(test.path); got != test.want {
					t.Errorf("want: %s, got: %s", test.want, got)
				}
			})
		}
	}
}
