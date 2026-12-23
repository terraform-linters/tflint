package formatter

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	hcl "github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hcled"
)

// EscapeControl replaces control characters other than tabs, and bytes that
// are not valid UTF-8, with Go escape sequences so the result stays on one line.
func EscapeControl(s string) string {
	return escapeControl(s, "\t")
}

func escapeControl(s string, keep string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case unicode.IsControl(r) && !strings.ContainsRune(keep, r):
			b.WriteString(strings.Trim(strconv.QuoteRune(r), "'"))
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

// maskControl replaces each byte of a control character or invalid UTF-8
// sequence with "?", keeping tabs and line endings, so byte offsets still apply.
func maskControl(src []byte) []byte {
	ret := make([]byte, 0, len(src))
	for i := 0; i < len(src); {
		r, size := utf8.DecodeRune(src[i:])
		crlf := r == '\r' && i+1 < len(src) && src[i+1] == '\n'
		invalid := r == utf8.RuneError && size == 1
		if invalid || (unicode.IsControl(r) && r != '\n' && r != '\t' && !crlf) {
			ret = append(ret, strings.Repeat("?", size)...)
		} else {
			ret = append(ret, src[i:i+size]...)
		}
		i += size
	}
	return ret
}

func escapeDiagnostics(diags hcl.Diagnostics) hcl.Diagnostics {
	ret := make(hcl.Diagnostics, len(diags))
	for i, diag := range diags {
		escaped := *diag
		escaped.Summary = EscapeControl(diag.Summary)
		escaped.Detail = escapeControl(diag.Detail, "\t\n")
		if diag.Subject != nil {
			subject := *diag.Subject
			subject.Filename = EscapeControl(subject.Filename)
			escaped.Subject = &subject
		}
		ret[i] = &escaped
	}
	return ret
}

// escapedNav escapes the block header that HCL prints as a diagnostic's context.
type escapedNav struct {
	nav any
}

func (n escapedNav) ContextString(offset int) string {
	return EscapeControl(hcled.ContextString(&hcl.File{Nav: n.nav}, offset))
}
