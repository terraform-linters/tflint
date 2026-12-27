package langserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	lsp "github.com/sourcegraph/go-lsp"
	"github.com/sourcegraph/jsonrpc2"
)

func (h *handler) textDocumentDidClose(_ context.Context, _ *jsonrpc2.Conn, req *jsonrpc2.Request) (result any, err error) {
	if req.Params == nil {
		return nil, &jsonrpc2.Error{
			Code:    jsonrpc2.CodeInvalidRequest,
			Message: "request params are nil",
		}
	}

	var params lsp.DidCloseTextDocumentParams
	if err := json.Unmarshal(*req.Params, &params); err != nil {
		return nil, &jsonrpc2.Error{
			Code:    jsonrpc2.CodeParseError,
			Message: err.Error(),
			Data:    req.Params,
		}
	}

	closedPath, err := uriToPath(params.TextDocument.URI)
	if err != nil {
		return nil, err
	}

	// The file on disk is used from now on. The text may already be gone after workspace/didChangeWatchedFiles.
	if err := h.openFiles.Remove(closedPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("Failed to close %s: %s", closedPath, err)
	}

	return nil, nil
}
