package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	lsp "github.com/sourcegraph/go-lsp"
)

func Test_textDocumentDidOpen(t *testing.T) {
	withinFixtureDir(t, "workdir", func(dir string) {
		src, err := os.ReadFile(dir + "/main.tf")
		if err != nil {
			t.Fatal(err)
		}
		uri := pathToURI(dir + "/main.tf")

		stdin, stdout, plugin := startServer(t, dir+"/.tflint.hcl")
		defer plugin.Clean()

		go func() {
			fmt.Fprint(stdin, initializeRequest())
			fmt.Fprint(stdin, didOpenRequest(uri, string(src), t))
			fmt.Fprint(stdin, shutdownRequest())
			fmt.Fprint(stdin, exitRequest())
		}()

		buf := new(bytes.Buffer)
		if _, err := buf.ReadFrom(stdout); err != nil {
			t.Fatal(err)
		}

		expected := initializeResponse() + didOpenResponse(uri, t) + emptyResponse()
		if !cmp.Equal(expected, buf.String()) {
			t.Fatalf("Diff: %s", cmp.Diff(expected, buf.String()))
		}
	})
}

func didOpenRequest(uri lsp.DocumentURI, src string, t *testing.T) string {
	req, err := json.Marshal(jsonrpcMessage{
		ID:     0,
		Method: "textDocument/didOpen",
		Params: lsp.DidOpenTextDocumentParams{
			TextDocument: lsp.TextDocumentItem{
				URI:        uri,
				LanguageID: "terraform",
				Version:    1,
				Text:       src,
			},
		},
		JSONRPC: "2.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	return toJSONRPC2(string(req))
}

func didOpenResponse(uri lsp.DocumentURI, t *testing.T) string {
	res, err := json.Marshal(jsonrpcMessage{
		Method: "textDocument/publishDiagnostics",
		Params: lsp.PublishDiagnosticsParams{
			URI: uri,
			Diagnostics: []lsp.Diagnostic{
				{
					Message:  `instance type is t1.2xlarge`,
					Severity: lsp.Error,
					Range: lsp.Range{
						Start: lsp.Position{Line: 1, Character: 20},
						End:   lsp.Position{Line: 1, Character: 32},
					},
				},
			},
		},
		JSONRPC: "2.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	return toJSONRPC2(string(res))
}

func Test_textDocumentDidOpen_pathFunctions(t *testing.T) {
	withinFixtureDir(t, "path_functions", func(dir string) {
		src, err := os.ReadFile(dir + "/main.tf")
		if err != nil {
			t.Fatal(err)
		}
		uri := pathToURI(dir + "/main.tf")

		stdin, stdout, plugin := startServer(t, dir+"/.tflint.hcl")
		defer plugin.Clean()

		go func() {
			fmt.Fprint(stdin, initializeRequest())
			fmt.Fprint(stdin, didOpenRequest(uri, string(src), t))
			fmt.Fprint(stdin, shutdownRequest())
			fmt.Fprint(stdin, exitRequest())
		}()

		buf := new(bytes.Buffer)
		if _, err := buf.ReadFrom(stdout); err != nil {
			t.Fatal(err)
		}

		didOpenResponse, err := json.Marshal(jsonrpcMessage{
			Method: "textDocument/publishDiagnostics",
			Params: lsp.PublishDiagnosticsParams{
				URI: uri,
				Diagnostics: []lsp.Diagnostic{
					{
						Message:  `instance type is t1.2xlarge`,
						Severity: lsp.Error,
						Range: lsp.Range{
							Start: lsp.Position{Line: 1, Character: 20},
							End:   lsp.Position{Line: 1, Character: 53},
						},
					},
				},
			},
			JSONRPC: "2.0",
		})
		if err != nil {
			t.Fatal(err)
		}

		expected := initializeResponse() + toJSONRPC2(string(didOpenResponse)) + emptyResponse()
		if !cmp.Equal(expected, buf.String()) {
			t.Fatalf("Diff: %s", cmp.Diff(expected, buf.String()))
		}
	})
}

func Test_textDocumentDidOpen_sameFileNameInAnotherModule(t *testing.T) {
	withinTempDir(t, func(dir string) {
		first := `resource "aws_instance" "foo" {
    instance_type = "t1.2xlarge"
}`
		writeFiles(t, dir, map[string]string{
			".tflint.hcl":       "plugin \"testing\" {\n  enabled = true\n}",
			"first/main.tf":     first,
			"second/main.tf":    `locals {}`,
			"second/outputs.tf": `output "foo" {}`,
		})
		firstURI := pathToURI(dir + "/first/main.tf")

		stdin, stdout, plugin := startServer(t, dir+"/.tflint.hcl")
		defer plugin.Clean()

		go func() {
			fmt.Fprint(stdin, initializeRequest())
			fmt.Fprint(stdin, didOpenRequest(firstURI, first, t))
			fmt.Fprint(stdin, didOpenRequest(pathToURI(dir+"/second/outputs.tf"), `output "foo" {}`, t))
			fmt.Fprint(stdin, shutdownRequest())
			fmt.Fprint(stdin, exitRequest())
		}()

		buf := new(bytes.Buffer)
		if _, err := buf.ReadFrom(stdout); err != nil {
			t.Fatal(err)
		}

		expected := initializeResponse() + didOpenResponse(firstURI, t) + noDiagnosticsResponse(firstURI, t) + emptyResponse()
		if !cmp.Equal(expected, buf.String()) {
			t.Fatalf("Diff: %s", cmp.Diff(expected, buf.String()))
		}
	})
}

func Test_textDocumentDidOpen_expandedModule(t *testing.T) {
	withinTempDir(t, func(dir string) {
		// Same position as in didOpenResponse
		app := `module "foo" {
    instance_type = "t1.2xlarge"
    source        = "../module"
    count         = 2
}`
		writeFiles(t, dir, map[string]string{
			".tflint.hcl": "plugin \"testing\" {\n  enabled = true\n}",
			"app/main.tf": app,
			"module/main.tf": `variable "instance_type" {}
resource "aws_instance" "foo" {
  instance_type = var.instance_type
}`,
		})
		appURI := pathToURI(dir + "/app/main.tf")

		stdin, stdout, plugin := startServer(t, dir+"/.tflint.hcl")
		defer plugin.Clean()

		go func() {
			fmt.Fprint(stdin, initializeRequest())
			fmt.Fprint(stdin, didOpenRequest(appURI, app, t))
			fmt.Fprint(stdin, shutdownRequest())
			fmt.Fprint(stdin, exitRequest())
		}()

		buf := new(bytes.Buffer)
		if _, err := buf.ReadFrom(stdout); err != nil {
			t.Fatal(err)
		}

		expected := initializeResponse() + didOpenResponse(appURI, t) + emptyResponse()
		if !cmp.Equal(expected, buf.String()) {
			t.Fatalf("Diff: %s", cmp.Diff(expected, buf.String()))
		}
	})
}

func Test_textDocumentDidOpen_unsavedCalledModule(t *testing.T) {
	withinTempDir(t, func(dir string) {
		app := callModule("../module")
		writeFiles(t, dir, map[string]string{
			".tflint.hcl":         "plugin \"testing\" {\n  enabled = true\n}",
			"app/main.tf":         app,
			"module/variables.tf": `variable "instance_type" {}`,
		})
		appURI := pathToURI(dir + "/app/main.tf")

		stdin, stdout, plugin := startServer(t, dir+"/.tflint.hcl")
		defer plugin.Clean()

		go func() {
			fmt.Fprint(stdin, initializeRequest())
			// This file does not exist on disk yet
			fmt.Fprint(stdin, didOpenRequest(pathToURI(dir+"/module/main.tf"), `resource "aws_instance" "foo" {
  instance_type = var.instance_type
}`, t))
			fmt.Fprint(stdin, didOpenRequest(appURI, app, t))
			fmt.Fprint(stdin, shutdownRequest())
			fmt.Fprint(stdin, exitRequest())
		}()

		buf := new(bytes.Buffer)
		if _, err := buf.ReadFrom(stdout); err != nil {
			t.Fatal(err)
		}

		expected := initializeResponse() + didOpenResponse(appURI, t) + emptyResponse()
		if !cmp.Equal(expected, buf.String()) {
			t.Fatalf("Diff: %s", cmp.Diff(expected, buf.String()))
		}
	})
}

// callModule returns a module call with instance_type in the position expected by didOpenResponse.
func callModule(source string) string {
	return fmt.Sprintf(`module "foo" {
    instance_type = "t1.2xlarge"
    source        = "%s"
}`, source)
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
