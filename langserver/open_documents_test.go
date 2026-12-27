package langserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	lsp "github.com/sourcegraph/go-lsp"
	"github.com/sourcegraph/jsonrpc2"
	"github.com/spf13/afero"
	"github.com/terraform-linters/tflint/plugin"
	"github.com/terraform-linters/tflint/tflint"
)

func Test_open_documents_same_file_name_in_different_modules(t *testing.T) {
	dir := t.TempDir()
	appDir := filepath.Join(dir, "app")
	networkDir := filepath.Join(dir, "network")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(networkDir, 0o755); err != nil {
		t.Fatal(err)
	}

	appMain := `output "region" {
  value = var.region
}
`
	appVariables := `variable "region" {
  type = string
}
`
	networkMain := `output "region" {
  value = "eu"
}
`
	for path, content := range map[string]string{
		filepath.Join(appDir, "main.tf"):      appMain,
		filepath.Join(appDir, "variables.tf"): appVariables,
		filepath.Join(networkDir, "main.tf"):  networkMain,
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(oldwd); err != nil {
			t.Fatal(err)
		}
	})

	h := &handler{
		config: tflint.EmptyConfig(),
		fs:     newLangServerFS(),
		plugin: &plugin.Plugin{},
	}

	didOpen := func(path, text string) {
		t.Helper()
		raw, err := json.Marshal(lsp.DidOpenTextDocumentParams{
			TextDocument: lsp.TextDocumentItem{
				URI:        pathToURI(path),
				LanguageID: "terraform",
				Version:    1,
				Text:       text,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		params := json.RawMessage(raw)
		req := &jsonrpc2.Request{Method: "textDocument/didOpen", Params: &params}
		if _, err := h.textDocumentDidOpen(context.Background(), nil, req); err != nil {
			t.Fatal(err)
		}
	}

	// Open the same-named main.tf files in both modules, then app/variables.tf.
	// The network module has no variables.tf; the app module's file must not leak
	// into it.
	didOpen(filepath.Join(appDir, "main.tf"), appMain)
	didOpen(filepath.Join(appDir, "variables.tf"), appVariables)
	didOpen(filepath.Join(networkDir, "main.tf"), networkMain)
	if _, err := h.fs.Stat("variables.tf"); err == nil {
		t.Fatalf("network module sees app/variables.tf as a file in its own directory")
	}

	// Editing app/variables.tf must not replace app/main.tf with network/main.tf.
	edited := appVariables + "# edited\n"
	raw, err := json.Marshal(lsp.DidChangeTextDocumentParams{
		TextDocument: lsp.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: lsp.TextDocumentIdentifier{URI: pathToURI(filepath.Join(appDir, "variables.tf"))},
			Version:                2,
		},
		ContentChanges: []lsp.TextDocumentContentChangeEvent{{Text: edited}},
	})
	if err != nil {
		t.Fatal(err)
	}
	params := json.RawMessage(raw)
	req := &jsonrpc2.Request{Method: "textDocument/didChange", Params: &params}
	if _, err := h.textDocumentDidChange(context.Background(), nil, req); err != nil {
		t.Fatal(err)
	}

	src, err := afero.ReadFile(h.fs, "main.tf")
	if err != nil {
		t.Fatal(err)
	}
	if string(src) != appMain {
		t.Fatalf("app/main.tf content: got %q, want %q", string(src), appMain)
	}
	vars, err := afero.ReadFile(h.fs, "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	if string(vars) != edited {
		t.Fatalf("app/variables.tf content: got %q, want %q", string(vars), edited)
	}
}
