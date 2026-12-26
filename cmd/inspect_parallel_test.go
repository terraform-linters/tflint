package cmd

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	hcl "github.com/hashicorp/hcl/v2"
	"github.com/terraform-linters/tflint/tflint"
)

func TestFillNoRangeIssueFilenames(t *testing.T) {
	issues := tflint.Issues{
		{
			Range: hcl.Range{},
			Callers: []hcl.Range{
				{},
				{Filename: "main.tf"},
			},
		},
		{
			Range: hcl.Range{Filename: "subdir/main.tf"},
		},
	}

	fillNoRangeIssueFilenames("subdir", issues)

	expected := tflint.Issues{
		{
			Range: hcl.Range{Filename: "subdir"},
			Callers: []hcl.Range{
				{Filename: "subdir"},
				{Filename: "main.tf"},
			},
		},
		{
			Range: hcl.Range{Filename: "subdir/main.tf"},
		},
	}

	if diff := cmp.Diff(expected, issues); diff != "" {
		t.Fatal(diff)
	}
}

func TestFillIssueSources(t *testing.T) {
	issues := tflint.Issues{
		{
			Range:  hcl.Range{Filename: "main.tf"},
			Source: []byte("fixed = 1"),
		},
		{
			Range: hcl.Range{Filename: "main.tf"},
			Callers: []hcl.Range{
				{Filename: "main.tf"},
				{Filename: "module/main.tf"},
			},
		},
		{
			Range: hcl.Range{},
		},
	}

	fillIssueSources(issues, map[string][]byte{
		"main.tf":        []byte("original = 1"),
		"module/main.tf": []byte("module = 1"),
	})

	expected := tflint.Issues{
		{
			Range:  hcl.Range{Filename: "main.tf"},
			Source: []byte("fixed = 1"),
		},
		{
			Range: hcl.Range{Filename: "main.tf"},
			Callers: []hcl.Range{
				{Filename: "main.tf"},
				{Filename: "module/main.tf"},
			},
			Source: []byte("original = 1"),
		},
		{
			Range: hcl.Range{},
		},
	}

	if diff := cmp.Diff(expected, issues); diff != "" {
		t.Fatal(diff)
	}
}
