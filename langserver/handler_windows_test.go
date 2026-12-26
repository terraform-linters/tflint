package langserver

import lsp "github.com/sourcegraph/go-lsp"

var uriToPathTests = []struct {
	name     string
	uri      lsp.DocumentURI
	expected string
}{
	{
		name:     "encoded colon and space",
		uri:      "file:///c%3A/example%20directory",
		expected: "c:/example directory",
	},
}

var pathToURITests = []struct {
	name     string
	path     string
	expected lsp.DocumentURI
}{
	{
		name:     "plain",
		path:     `c:\example\main.tf`,
		expected: "file:///c:/example/main.tf",
	},
	{
		name:     "space",
		path:     `c:\example directory\main.tf`,
		expected: "file:///c:/example%20directory/main.tf",
	},
	{
		name:     "hash",
		path:     `c:\example#1\main.tf`,
		expected: "file:///c:/example%231/main.tf",
	},
	{
		name:     "percent sign",
		path:     `c:\100%\main.tf`,
		expected: "file:///c:/100%25/main.tf",
	},
}
