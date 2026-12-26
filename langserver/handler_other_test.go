//go:build !windows

package langserver

import lsp "github.com/sourcegraph/go-lsp"

var uriToPathTests = []struct {
	name     string
	uri      lsp.DocumentURI
	expected string
}{
	{
		name:     "space",
		uri:      "file:///example%20directory",
		expected: "/example directory",
	},
	{
		name:     "plus sign",
		uri:      "file:///example/c++/main.tf",
		expected: "/example/c++/main.tf",
	},
}

var pathToURITests = []struct {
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
