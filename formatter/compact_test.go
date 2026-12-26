package formatter

import (
	"bytes"
	"errors"
	"testing"

	hcl "github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/terraform-linters/tflint/tflint"
)

func Test_compactPrint(t *testing.T) {
	cases := []struct {
		Name   string
		Issues tflint.Issues
		Error  error
		Stdout string
		Stderr string
	}{
		{
			Name:   "no issues",
			Issues: tflint.Issues{},
			Stdout: "",
		},
		{
			Name: "issues",
			Issues: tflint.Issues{
				{
					Rule:    &testRule{},
					Message: "test",
					Range: hcl.Range{
						Filename: "test.tf",
						Start:    hcl.Pos{Line: 1, Column: 1, Byte: 0},
						End:      hcl.Pos{Line: 1, Column: 4, Byte: 3},
					},
				},
			},
			Stdout: `1 issue(s) found:

test.tf:1:1: Error - test (test_rule)
`,
		},
		{
			Name: "issues are sorted by position",
			Issues: tflint.Issues{
				{
					Rule:    &testRule{},
					Message: "second file",
					Range: hcl.Range{
						Filename: "b.tf",
						Start:    hcl.Pos{Line: 1, Column: 1, Byte: 0},
						End:      hcl.Pos{Line: 1, Column: 4, Byte: 3},
					},
				},
				{
					Rule:    &testRule{},
					Message: "later line",
					Range: hcl.Range{
						Filename: "a.tf",
						Start:    hcl.Pos{Line: 3, Column: 1, Byte: 20},
						End:      hcl.Pos{Line: 3, Column: 4, Byte: 23},
					},
				},
				{
					Rule:    &testRule{},
					Message: "first",
					Range: hcl.Range{
						Filename: "a.tf",
						Start:    hcl.Pos{Line: 1, Column: 1, Byte: 0},
						End:      hcl.Pos{Line: 1, Column: 4, Byte: 3},
					},
				},
			},
			Stdout: `3 issue(s) found:

a.tf:1:1: Error - first (test_rule)
a.tf:3:1: Error - later line (test_rule)
b.tf:1:1: Error - second file (test_rule)
`,
		},
		{
			Name: "issue with control characters",
			Issues: tflint.Issues{
				{
					Rule:    &testRule{},
					Message: "variable \"a\nb\x1b[2J\" is unused",
					Range: hcl.Range{
						Filename: "a\rb.tf",
						Start:    hcl.Pos{Line: 1, Column: 1, Byte: 0},
						End:      hcl.Pos{Line: 1, Column: 4, Byte: 3},
					},
				},
			},
			Stdout: `1 issue(s) found:

a\rb.tf:1:1: Error - variable "a\nb\x1b[2J" is unused (test_rule)
`,
		},
		{
			Name:   "error",
			Error:  errors.New("an error occurred"),
			Stderr: "an error occurred\n",
		},
		{
			Name:   "diagnostics",
			Error:  hclDiags(`resource "foo" "bar" {`),
			Stdout: "main.tf:1:22: error - Unclosed configuration block. There is no closing brace for this block before the end of the file. This may be caused by incorrect brace nesting elsewhere in this file.\n",
		},
		{
			Name: "diagnostics without subject",
			Error: hcl.Diagnostics{
				&hcl.Diagnostic{
					Severity: hcl.DiagError,
					Summary:  "summary",
					Detail:   "detail",
					Subject:  nil,
				},
			},
			Stdout: ":0:0: error - summary. detail\n",
		},
		{
			Name: "diagnostics with control characters",
			Error: hcl.Diagnostics{
				&hcl.Diagnostic{
					Severity: hcl.DiagError,
					Summary:  "a\nb\x1b[2J",
					Detail:   "first\nsecond\x1b[2J",
					Subject: &hcl.Range{
						Filename: "a\rb.tf",
						Start:    hcl.Pos{Line: 1, Column: 1, Byte: 0},
						End:      hcl.Pos{Line: 1, Column: 4, Byte: 3},
					},
				},
			},
			Stdout: `a\rb.tf:1:1: error - a\nb\x1b[2J. first\nsecond\x1b[2J` + "\n",
		},
		{
			Name: "diagnostics with empty detail",
			Error: hcl.Diagnostics{
				&hcl.Diagnostic{
					Severity: hcl.DiagError,
					Summary:  "summary",
					Detail:   "",
					Subject: &hcl.Range{
						Filename: "test.tf",
						Start:    hcl.Pos{Line: 1, Column: 1, Byte: 0},
						End:      hcl.Pos{Line: 1, Column: 4, Byte: 3},
					},
				},
			},
			Stdout: "test.tf:1:1: error - summary\n",
		},
		{
			Name: "joined errors",
			Error: errors.Join(
				errors.New("an error occurred"),
				errors.New("failed"),
				hclDiags(`resource "foo" "bar" {`),
			),
			Stdout: "main.tf:1:22: error - Unclosed configuration block. There is no closing brace for this block before the end of the file. This may be caused by incorrect brace nesting elsewhere in this file.\n",
			Stderr: "an error occurred\nfailed\n",
		},
	}

	for _, tc := range cases {
		stdout := &bytes.Buffer{}
		stderr := &bytes.Buffer{}
		formatter := &Formatter{Stdout: stdout, Stderr: stderr, Format: "compact"}

		formatter.Print(tc.Issues, tc.Error, map[string][]byte{})

		if stdout.String() != tc.Stdout {
			t.Errorf("Failed %s test: expected=%s, stdout=%s", tc.Name, tc.Stdout, stdout.String())
		}

		if stderr.String() != tc.Stderr {
			t.Errorf("Failed %s test: expected=%s, stderr=%s", tc.Name, tc.Stderr, stderr.String())
		}
	}
}

func hclDiags(src string) hcl.Diagnostics {
	parser := hclparse.NewParser()
	_, diags := parser.ParseHCL([]byte(src), "main.tf")
	return diags
}
