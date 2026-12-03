package formatter

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/owenrumney/go-sarif/v2/sarif"
	sdk "github.com/terraform-linters/tflint-plugin-sdk/tflint"
	"github.com/terraform-linters/tflint/tflint"
)

type sarifFormat struct{ bufferedFormat }

func sarifArtifactLocation(filename string) *sarif.ArtifactLocation {
	path := filepath.ToSlash(filename)
	if filepath.VolumeName(filename) == "" {
		uri := url.URL{Path: path}
		return sarif.NewSimpleArtifactLocation(uri.String())
	}

	// A path with a volume needs the file scheme, or its drive letter parses as a URI scheme.
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path}
	return sarif.NewSimpleArtifactLocation(uri.String())
}

func (sarifFormat) print(f *Formatter, issues tflint.Issues, appErr error, _ map[string][]byte) {
	report, initErr := sarif.New(sarif.Version210)
	if initErr != nil {
		panic(initErr)
	}

	run := sarif.NewRunWithInformationURI("tflint", "https://github.com/terraform-linters/tflint")

	version := tflint.Version.String()
	run.Tool.Driver.Version = &version

	report.AddRun(run)

	for _, issue := range issues.Sort() {
		rule := run.AddRule(issue.Rule.Name()).
			WithDescription("")
		if link := issue.Rule.Link(); link != "" {
			rule.WithHelpURI(link)
		}

		var level string
		switch issue.Rule.Severity() {
		case sdk.ERROR:
			level = "error"
		case sdk.NOTICE:
			level = "note"
		case sdk.WARNING:
			level = "warning"
		default:
			panic(fmt.Errorf("Unexpected lint type: %s", issue.Rule.Severity()))
		}

		var location *sarif.PhysicalLocation
		if issue.Range.Filename != "" {
			location = sarif.NewPhysicalLocation().
				WithArtifactLocation(sarifArtifactLocation(issue.Range.Filename))

			if !issue.Range.Empty() {
				location.WithRegion(
					sarif.NewRegion().
						WithStartLine(issue.Range.Start.Line).
						WithStartColumn(issue.Range.Start.Column).
						WithEndLine(issue.Range.End.Line).
						WithEndColumn(issue.Range.End.Column),
				)
			}
		}

		result := run.CreateResultForRule(rule.ID).
			WithLevel(level).
			WithMessage(sarif.NewTextMessage(issue.Message))

		if location != nil {
			result.AddLocation(sarif.NewLocationWithPhysicalLocation(location))
		}
	}

	errRun := sarif.NewRunWithInformationURI("tflint-errors", "https://github.com/terraform-linters/tflint")
	errRun.Tool.Driver.Version = &version

	report.AddRun(errRun)
	f.sarifAddErrors(errRun, appErr)

	stdoutErr := report.PrettyWrite(f.Stdout)
	if stdoutErr != nil {
		panic(stdoutErr)
	}
}

func (f *Formatter) sarifAddErrors(errRun *sarif.Run, err error) {
	mapErrors(err, errorMapper[struct{}]{
		diagnostics: func(_ error, diags hcl.Diagnostics) []struct{} {
			for _, diag := range diags {
				rule := errRun.AddRule(diag.Summary).WithDescription("")

				result := errRun.CreateResultForRule(rule.ID).
					WithLevel(fromHclSeverity(diag.Severity)).
					WithMessage(sarif.NewTextMessage(diag.Detail))

				// hcl permits a nil Subject. Emit the result without a location
				// in that case, mirroring how issues without a source are handled.
				if diag.Subject != nil {
					location := sarif.NewPhysicalLocation().
						WithArtifactLocation(sarifArtifactLocation(diag.Subject.Filename)).
						WithRegion(
							sarif.NewRegion().
								WithByteOffset(diag.Subject.Start.Byte).
								WithByteLength(diag.Subject.End.Byte - diag.Subject.Start.Byte).
								WithStartLine(diag.Subject.Start.Line).
								WithStartColumn(diag.Subject.Start.Column).
								WithEndLine(diag.Subject.End.Line).
								WithEndColumn(diag.Subject.End.Column),
						)

					result.AddLocation(sarif.NewLocationWithPhysicalLocation(location))
				}
			}
			return nil
		},
		error: func(err error) struct{} {
			rule := errRun.AddRule("application_error").WithDescription("")

			errRun.CreateResultForRule(rule.ID).
				WithLevel("error").
				WithMessage(sarif.NewTextMessage(err.Error()))
			return struct{}{}
		},
	})
}
