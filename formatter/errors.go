package formatter

import (
	"errors"

	hcl "github.com/hashicorp/hcl/v2"
)

type errorMapper[T any] struct {
	diagnostics func(error, hcl.Diagnostics) []T
	error       func(error) T
}

// diagRange returns the diagnostic's source range. hcl permits a nil Subject
// ("some diagnostics have no source ranges at all"), in which case a zero range
// is returned so formatters can render it without dereferencing nil.
func diagRange(diag *hcl.Diagnostic) hcl.Range {
	if diag.Subject == nil {
		return hcl.Range{}
	}
	return *diag.Subject
}

// diagMessage returns the diagnostic's detail text, falling back to its summary
// when Detail is empty. hcl treats Detail as optional, so formatters that
// render a primary message field use this to avoid emitting an empty message.
func diagMessage(diag *hcl.Diagnostic) string {
	if diag.Detail != "" {
		return diag.Detail
	}
	return diag.Summary
}

func mapErrors[T any](err error, mapper errorMapper[T]) []T {
	if err == nil {
		return []T{}
	}

	if errs, ok := err.(interface{ Unwrap() []error }); ok {
		var results []T
		for _, e := range errs.Unwrap() {
			results = append(results, mapErrors(e, mapper)...)
		}
		return results
	}

	if diags, ok := errors.AsType[hcl.Diagnostics](err); ok {
		return mapper.diagnostics(err, diags)
	}

	return []T{mapper.error(err)}
}
