package formatter

import (
	"bytes"
	"fmt"
	"testing"

	hcl "github.com/hashicorp/hcl/v2"
	"github.com/terraform-linters/tflint/tflint"
)

func Test_checkstylePrint(t *testing.T) {
	cases := []struct {
		Name   string
		Issues tflint.Issues
		Error  error
		Stdout string
	}{
		{
			Name:   "no issues",
			Issues: tflint.Issues{},
			Stdout: `<?xml version="1.0" encoding="UTF-8"?>
<checkstyle></checkstyle>`,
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
			Stdout: `<?xml version="1.0" encoding="UTF-8"?>
<checkstyle>
  <file name="test.tf">
    <error source="test_rule" line="1" column="1" severity="error" message="test" link="https://github.com" rule="test_rule"></error>
  </file>
</checkstyle>`,
		},
		{
			Name: "issues are sorted by position within a file",
			Issues: tflint.Issues{
				{
					Rule:    &testRule{},
					Message: "later line",
					Range: hcl.Range{
						Filename: "test.tf",
						Start:    hcl.Pos{Line: 3, Column: 1, Byte: 20},
						End:      hcl.Pos{Line: 3, Column: 4, Byte: 23},
					},
				},
				{
					Rule:    &testRule{},
					Message: "first",
					Range: hcl.Range{
						Filename: "test.tf",
						Start:    hcl.Pos{Line: 1, Column: 1, Byte: 0},
						End:      hcl.Pos{Line: 1, Column: 4, Byte: 3},
					},
				},
			},
			Stdout: `<?xml version="1.0" encoding="UTF-8"?>
<checkstyle>
  <file name="test.tf">
    <error source="test_rule" line="1" column="1" severity="error" message="first" link="https://github.com" rule="test_rule"></error>
    <error source="test_rule" line="3" column="1" severity="error" message="later line" link="https://github.com" rule="test_rule"></error>
  </file>
</checkstyle>`,
		},
		{
			Name:   "error only",
			Issues: tflint.Issues{},
			Error:  fmt.Errorf("Failed to check ruleset"),
			Stdout: `<?xml version="1.0" encoding="UTF-8"?>
<checkstyle>
  <file name="(application)">
    <error source="(application)" line="0" column="0" severity="error" message="Failed to check ruleset" link="" rule="(application)"></error>
  </file>
</checkstyle>`,
		},
		{
			Name: "issues and errors",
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
			Error: fmt.Errorf("Failed to check ruleset"),
			Stdout: `<?xml version="1.0" encoding="UTF-8"?>
<checkstyle>
  <file name="(application)">
    <error source="(application)" line="0" column="0" severity="error" message="Failed to check ruleset" link="" rule="(application)"></error>
  </file>
  <file name="test.tf">
    <error source="test_rule" line="1" column="1" severity="error" message="test" link="https://github.com" rule="test_rule"></error>
  </file>
</checkstyle>`,
		},
		{
			Name:   "diagnostics group under the subject filename",
			Issues: tflint.Issues{},
			Error: hcl.Diagnostics{
				&hcl.Diagnostic{
					Severity: hcl.DiagError,
					Summary:  "summary",
					Detail:   "detail",
					Subject: &hcl.Range{
						Filename: "test.tf",
						Start:    hcl.Pos{Line: 1, Column: 1, Byte: 0},
						End:      hcl.Pos{Line: 1, Column: 4, Byte: 3},
					},
				},
			},
			Stdout: `<?xml version="1.0" encoding="UTF-8"?>
<checkstyle>
  <file name="test.tf">
    <error source="summary" line="1" column="1" severity="error" message="detail" link="" rule=""></error>
  </file>
</checkstyle>`,
		},
		{
			Name:   "diagnostics without subject group under the application source",
			Issues: tflint.Issues{},
			Error: hcl.Diagnostics{
				&hcl.Diagnostic{
					Severity: hcl.DiagError,
					Summary:  "summary",
					Detail:   "detail",
					Subject:  nil,
				},
			},
			Stdout: `<?xml version="1.0" encoding="UTF-8"?>
<checkstyle>
  <file name="(application)">
    <error source="summary" line="0" column="0" severity="error" message="detail" link="" rule=""></error>
  </file>
</checkstyle>`,
		},
		{
			Name:   "diagnostics with empty detail fall back to summary",
			Issues: tflint.Issues{},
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
			Stdout: `<?xml version="1.0" encoding="UTF-8"?>
<checkstyle>
  <file name="test.tf">
    <error source="summary" line="1" column="1" severity="error" message="summary" link="" rule=""></error>
  </file>
</checkstyle>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			stdout := &bytes.Buffer{}
			stderr := &bytes.Buffer{}
			formatter := &Formatter{Stdout: stdout, Stderr: stderr, Format: "checkstyle"}

			formatter.Print(tc.Issues, tc.Error, map[string][]byte{})

			if stdout.String() != tc.Stdout {
				t.Fatalf("expected=%s, stdout=%s", tc.Stdout, stdout.String())
			}
		})
	}
}
