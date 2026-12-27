package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
	lsp "github.com/sourcegraph/go-lsp"
)

func Test_textDocumentDidClose(t *testing.T) {
	withinTempDir(t, func(dir string) {
		root := callModule("./module")
		writeFiles(t, dir, map[string]string{
			".tflint.hcl": "plugin \"testing\" {\n  enabled = true\n}",
			"main.tf":     root,
			"module/main.tf": `variable "instance_type" {}
resource "aws_instance" "foo" {
  instance_type = var.instance_type
}`,
		})
		rootURI := pathToURI(dir + "/main.tf")
		moduleURI := pathToURI(dir + "/module/main.tf")

		stdin, stdout, plugin := startServer(t, dir+"/.tflint.hcl")
		defer plugin.Clean()

		go func() {
			fmt.Fprint(stdin, initializeRequest())
			// Closed without saving
			fmt.Fprint(stdin, didOpenRequest(moduleURI, `resource {{{`, t))
			fmt.Fprint(stdin, didCloseRequest(moduleURI, t))
			fmt.Fprint(stdin, didOpenRequest(rootURI, root, t))
			fmt.Fprint(stdin, shutdownRequest())
			fmt.Fprint(stdin, exitRequest())
		}()

		buf := new(bytes.Buffer)
		if _, err := buf.ReadFrom(stdout); err != nil {
			t.Fatal(err)
		}

		expected := initializeResponse() + didOpenResponse(rootURI, t) + emptyResponse()
		if !cmp.Equal(expected, buf.String()) {
			t.Fatalf("Diff: %s", cmp.Diff(expected, buf.String()))
		}
	})
}

func didCloseRequest(uri lsp.DocumentURI, t *testing.T) string {
	req, err := json.Marshal(jsonrpcMessage{
		Method: "textDocument/didClose",
		Params: lsp.DidCloseTextDocumentParams{
			TextDocument: lsp.TextDocumentIdentifier{
				URI: uri,
			},
		},
		JSONRPC: "2.0",
	})
	if err != nil {
		t.Fatal(err)
	}

	return toJSONRPC2(string(req))
}
