package langserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/logutils"
	lsp "github.com/sourcegraph/go-lsp"
	"github.com/sourcegraph/jsonrpc2"
)

func Test_uriToPath_windows(t *testing.T) {
	if runtime.GOOS != "windows" {
		return
	}

	uri := lsp.DocumentURI("file:///c%3A/example%20directory")
	value, _ := uriToPath(uri)
	expected := "c:/example directory"

	if !cmp.Equal(expected, value) {
		t.Fatalf("Diff: %s", cmp.Diff(expected, value))
	}
}

func Test_uriToPath_others(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}

	uri := lsp.DocumentURI("file:///example%20directory")
	value, _ := uriToPath(uri)
	expected := "/example directory"

	if !cmp.Equal(expected, value) {
		t.Fatalf("Diff: %s", cmp.Diff(expected, value))
	}
}

func Test_uriToPath_plusSign(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}

	uri := lsp.DocumentURI("file:///example/c++/main.tf")
	value, _ := uriToPath(uri)
	expected := "/example/c++/main.tf"

	if !cmp.Equal(expected, value) {
		t.Fatalf("Diff: %s", cmp.Diff(expected, value))
	}
}

func Test_pathToURI_windows(t *testing.T) {
	if runtime.GOOS != "windows" {
		return
	}

	path := `c:\example directory\main.tf`
	uri := pathToURI(path)
	expected := lsp.DocumentURI("file:///c:/example%20directory/main.tf")

	if !cmp.Equal(expected, uri) {
		t.Fatalf("Diff: %s", cmp.Diff(expected, uri))
	}

	value, err := uriToPath(uri)
	if err != nil {
		t.Fatal(err)
	}
	if !cmp.Equal(filepath.ToSlash(path), value) {
		t.Fatalf("Round trip diff: %s", cmp.Diff(filepath.ToSlash(path), value))
	}
}

func Test_pathToURI_others(t *testing.T) {
	if runtime.GOOS == "windows" {
		return
	}

	tests := []struct {
		name     string
		path     string
		expected lsp.DocumentURI
	}{
		{
			name:     "plain",
			path:     "/example/main.tf",
			expected: "file:///example/main.tf",
		},
		{
			name:     "space",
			path:     "/example directory/main.tf",
			expected: "file:///example%20directory/main.tf",
		},
		{
			name:     "hash",
			path:     "/example#1/main.tf",
			expected: "file:///example%231/main.tf",
		},
		{
			name:     "question mark",
			path:     "/example?/main.tf",
			expected: "file:///example%3F/main.tf",
		},
		{
			name:     "percent sign",
			path:     "/100%/main.tf",
			expected: "file:///100%25/main.tf",
		},
		{
			name:     "plus sign",
			path:     "/example/c++/main.tf",
			expected: "file:///example/c++/main.tf",
		},
		{
			name:     "non-ASCII",
			path:     "/příklad/main.tf",
			expected: "file:///p%C5%99%C3%ADklad/main.tf",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			uri := pathToURI(test.path)
			if !cmp.Equal(test.expected, uri) {
				t.Fatalf("Diff: %s", cmp.Diff(test.expected, uri))
			}

			value, err := uriToPath(uri)
			if err != nil {
				t.Fatal(err)
			}
			if !cmp.Equal(test.path, value) {
				t.Fatalf("Round trip diff: %s", cmp.Diff(test.path, value))
			}
		})
	}
}

func Test_toLSPPosition(t *testing.T) {
	tests := []struct {
		name string
		src  string
		pos  hcl.Pos
		want lsp.Position
	}{
		{
			name: "ASCII",
			src:  "variable \"example\" {}\n",
			pos:  hcl.Pos{Line: 1, Column: 10, Byte: 9},
			want: lsp.Position{Line: 0, Character: 9},
		},
		{
			name: "after emoji",
			src:  "/*😀*/ variable \"example\" {}\n",
			pos:  hcl.Pos{Line: 1, Column: 7, Byte: 9},
			want: lsp.Position{Line: 0, Character: 7},
		},
		{
			name: "end after emoji",
			src:  "/*😀*/ variable \"example\" {}\n",
			pos:  hcl.Pos{Line: 1, Column: 25, Byte: 27},
			want: lsp.Position{Line: 0, Character: 25},
		},
		{
			name: "after combining mark on second line",
			src:  "locals {}\n/*é*/ x\n",
			pos:  hcl.Pos{Line: 2, Column: 7, Byte: 18},
			want: lsp.Position{Line: 1, Character: 7},
		},
		{
			name: "after multibyte BMP character",
			src:  "/*한*/ x\n",
			pos:  hcl.Pos{Line: 1, Column: 7, Byte: 8},
			want: lsp.Position{Line: 0, Character: 6},
		},
		{
			name: "after emoji with CRLF",
			src:  "a {}\r\n/*😀*/ x\r\n",
			pos:  hcl.Pos{Line: 2, Column: 7, Byte: 15},
			want: lsp.Position{Line: 1, Character: 7},
		},
		{
			name: "end of file",
			src:  "/*😀*/ x",
			pos:  hcl.Pos{Line: 1, Column: 8, Byte: 10},
			want: lsp.Position{Line: 0, Character: 8},
		},
		{
			name: "byte offset on another line",
			src:  "a {}\nb {}\n",
			pos:  hcl.Pos{Line: 2, Column: 3, Byte: 0},
			want: lsp.Position{Line: 1, Character: 2},
		},
		{
			name: "without source",
			src:  "",
			pos:  hcl.Pos{Line: 3, Column: 5, Byte: 0},
			want: lsp.Position{Line: 2, Character: 4},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := toLSPPosition([]byte(test.src), test.pos)
			if diff := cmp.Diff(test.want, got); diff != "" {
				t.Errorf("Diff: %s", diff)
			}
		})
	}
}

func Test_handle_logsParamsOnlyAtTraceLevel(t *testing.T) {
	secret := "example-sensitive-value"
	source := fmt.Sprintf("locals {\n  api_token = %q\n}\n", secret)
	params := json.RawMessage(fmt.Sprintf(`{"contentChanges":[{"text":%q}]}`, source))
	req := &jsonrpc2.Request{Method: "textDocument/didChange", Params: &params}

	handler := &handler{shutdown: true}

	tests := []struct {
		name       string
		level      string
		wantParams bool
	}{
		{
			name:       "unset",
			level:      "",
			wantParams: false,
		},
		{
			name:       "debug",
			level:      "debug",
			wantParams: false,
		},
		{
			name:       "trace",
			level:      "trace",
			wantParams: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("TFLINT_LOG", test.level)

			logs := captureLogs(t, func() {
				_, _ = handler.handle(context.Background(), nil, req)
			})

			if !strings.Contains(logs, "Received textDocument/didChange") {
				t.Errorf("Expected the method to be logged, but got: %s", logs)
			}
			if logged := strings.Contains(logs, secret); logged != test.wantParams {
				t.Errorf("Expected params logged to be %t, but got %t: %s", test.wantParams, logged, logs)
			}
		})
	}
}

func captureLogs(t *testing.T, f func()) string {
	t.Helper()

	buf := new(bytes.Buffer)
	writer := log.Writer()
	t.Cleanup(func() { log.SetOutput(writer) })
	log.SetOutput(&logutils.LevelFilter{
		Levels:   []logutils.LogLevel{"TRACE", "DEBUG", "INFO", "WARN", "ERROR"},
		MinLevel: logutils.LogLevel(strings.ToUpper(os.Getenv("TFLINT_LOG"))),
		Writer:   buf,
	})

	f()

	return buf.String()
}
