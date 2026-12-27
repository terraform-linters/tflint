package langserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"

	lsp "github.com/sourcegraph/go-lsp"
	"github.com/sourcegraph/jsonrpc2"
)

func (h *handler) textDocumentDidChange(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) (result any, err error) {
	if req.Params == nil {
		return nil, &jsonrpc2.Error{
			Code:    jsonrpc2.CodeInvalidRequest,
			Message: "request params are nil",
		}
	}

	var params lsp.DidChangeTextDocumentParams
	if err := json.Unmarshal(*req.Params, &params); err != nil {
		return nil, &jsonrpc2.Error{
			Code:    jsonrpc2.CodeParseError,
			Message: err.Error(),
			Data:    req.Params,
		}
	}

	changedPath, err := uriToPath(params.TextDocument.URI)
	if err != nil {
		return nil, err
	}
	changedPath, err = normalizePath(changedPath)
	if err != nil {
		return nil, err
	}

	if err := h.chdir(filepath.Dir(changedPath)); err != nil {
		return nil, err
	}

	for idx, contentChange := range params.ContentChanges {
		if err := h.fs.SetDocument(changedPath, []byte(contentChange.Text)); err != nil {
			return nil, fmt.Errorf("Failed to synchronize contentChanges[%d].Text: %s", idx, err)
		}
	}

	diagnostics, err := h.inspect()
	if err != nil {
		return nil, err
	}

	log.Printf("Notify textDocument/publishDiagnostics with %#v", diagnostics)
	for path, diags := range diagnostics {
		err = conn.Notify(
			ctx,
			"textDocument/publishDiagnostics",
			lsp.PublishDiagnosticsParams{
				URI:         pathToURI(path),
				Diagnostics: diags,
			},
		)
		if err != nil {
			return nil, fmt.Errorf("Failed to notify textDocument/publishDiagnostics: %s", err)
		}
	}

	return nil, nil
}
