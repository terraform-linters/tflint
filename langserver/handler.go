package langserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf16"

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/hcl/v2"
	lsp "github.com/sourcegraph/go-lsp"
	"github.com/sourcegraph/jsonrpc2"
	"github.com/spf13/afero"
	"github.com/terraform-linters/tflint-plugin-sdk/hclext"
	sdk "github.com/terraform-linters/tflint-plugin-sdk/tflint"
	"github.com/terraform-linters/tflint/plugin"
	"github.com/terraform-linters/tflint/terraform"
	"github.com/terraform-linters/tflint/tflint"
)

// NewHandler returns a new JSON-RPC handler
func NewHandler(configPath string, cliConfig *tflint.Config) (_ jsonrpc2.Handler, _ *plugin.Plugin, err error) {
	cfg, err := tflint.LoadConfig(afero.Afero{Fs: afero.NewOsFs()}, configPath)
	if err != nil {
		return nil, nil, err
	}
	if cliConfig.DisabledByDefault {
		for _, rule := range cfg.Rules {
			rule.Enabled = false
		}
	}
	cfg.Merge(cliConfig)

	rulsetPlugin, err := plugin.Discovery(cfg)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			rulsetPlugin.Clean()
		}
	}()

	rulesets := []tflint.RuleSet{}
	clientSDKVersions := map[string]*version.Version{}
	for name, ruleset := range rulsetPlugin.RuleSets {
		constraints, err := ruleset.VersionConstraints()
		if err != nil {
			if plugin.IsVersionConstraintsUnimplemented(err) {
				// VersionConstraints endpoint is available in tflint-plugin-sdk v0.14+.
				return nil, nil, fmt.Errorf(`Plugin "%s" SDK version is incompatible. Compatible versions: %s`, name, plugin.DefaultSDKVersionConstraints)
			} else {
				return nil, nil, fmt.Errorf(`Failed to get TFLint version constraints to "%s" plugin; %w`, name, err)
			}
		}
		if err := plugin.CheckTFLintVersionConstraints(name, constraints); err != nil {
			return nil, nil, err
		}

		sdkVersion, err := ruleset.SDKVersion()
		if err != nil {
			if plugin.IsSDKVersionUnimplemented(err) {
				// SDKVersion endpoint is available in tflint-plugin-sdk v0.14+.
				// Plugin is too old, treat as nil
				sdkVersion = nil
			} else {
				return nil, nil, fmt.Errorf(`Failed to get plugin "%s" SDK version; %w`, name, err)
			}
		}

		// Check if plugin SDK version meets minimum requirements for the config type
		if err := plugin.CheckSDKVersionSatisfiesConstraints(name, sdkVersion, cfg.IsJSONConfig()); err != nil {
			return nil, nil, err
		}

		clientSDKVersions[name] = sdkVersion

		rulesets = append(rulesets, ruleset)
	}
	if err := cliConfig.ValidateRules(rulesets...); err != nil {
		return nil, nil, err
	}

	return jsonrpc2.HandlerWithError((&handler{
		configPath:        configPath,
		cliConfig:         cliConfig,
		config:            cfg,
		openFiles:         afero.NewMemMapFs(),
		plugin:            rulsetPlugin,
		clientSDKVersions: clientSDKVersions,
		diagsPaths:        []string{},
	}).handle), rulsetPlugin, nil
}

type handler struct {
	configPath        string
	cliConfig         *tflint.Config
	config            *tflint.Config
	openFiles         afero.Fs // text of the files open in the client, by absolute path
	rootDir           string
	plugin            *plugin.Plugin
	clientSDKVersions map[string]*version.Version
	shutdown          bool
	diagsPaths        []string
}

func (h *handler) handle(ctx context.Context, conn *jsonrpc2.Conn, req *jsonrpc2.Request) (result any, err error) {
	log.Printf(`Received %s`, req.Method)
	if req.Params != nil {
		params, err := json.Marshal(&req.Params)
		if err != nil {
			return nil, &jsonrpc2.Error{
				Code:    jsonrpc2.CodeParseError,
				Message: err.Error(),
				Data:    req.Params,
			}
		}
		log.Printf(`[TRACE] Params for %s: %s`, req.Method, string(params))
	}

	if h.shutdown && req.Method != "exit" {
		return nil, &jsonrpc2.Error{
			Code:    jsonrpc2.CodeInvalidRequest,
			Message: "server is shutting down",
		}
	}

	switch req.Method {
	case "initialize":
		return initialize(ctx, conn, req)
	case "initialized":
		return nil, nil
	case "shutdown":
		h.shutdown = true
		return nil, nil
	case "exit":
		return nil, conn.Close()
	case "textDocument/didOpen":
		return h.textDocumentDidOpen(ctx, conn, req)
	case "textDocument/didClose":
		return h.textDocumentDidClose(ctx, conn, req)
	case "textDocument/didChange":
		return h.textDocumentDidChange(ctx, conn, req)
	case "workspace/didChangeWatchedFiles":
		return h.workspaceDidChangeWatchedFiles(ctx, conn, req)
	}

	return nil, &jsonrpc2.Error{
		Code:    jsonrpc2.CodeMethodNotFound,
		Message: fmt.Sprintf("unsupported request: %s", req.Method),
	}
}

func (h *handler) chdir(dir string) error {
	if h.rootDir != dir {
		log.Printf("Changing directory: %s", dir)
		if err := os.Chdir(dir); err != nil {
			return fmt.Errorf("Failed to chdir to %s: %s", dir, err)
		}
		h.rootDir = dir
	}
	return nil
}

func (h *handler) inspect() (map[string][]lsp.Diagnostic, error) {
	ret := map[string][]lsp.Diagnostic{}

	fs := afero.NewCopyOnWriteFs(afero.NewOsFs(), &openFilesFs{Fs: h.openFiles, dir: h.rootDir})
	loader, err := terraform.NewLoader(afero.Afero{Fs: fs}, h.rootDir)
	if err != nil {
		return ret, fmt.Errorf("Failed to prepare loading: %w", err)
	}

	runner, runners, err := tflint.BuildRunners(loader, h.config, h.rootDir, ".")
	if err != nil {
		return ret, err
	}
	runners = append(runners, runner) // langserver iterates a single slice incl. root

	config := h.config.ToPluginConfig()
	for name, ruleset := range h.plugin.RuleSets {
		if err := ruleset.ApplyGlobalConfig(config); err != nil {
			return ret, fmt.Errorf(`Failed to apply global config to "%s" plugin`, name)
		}
		configSchema, err := ruleset.ConfigSchema()
		if err != nil {
			return ret, fmt.Errorf(`Failed to fetch config schema from "%s" plugin`, name)
		}
		content := &hclext.BodyContent{}
		if plugin, exists := h.config.Plugins[name]; exists {
			var diags hcl.Diagnostics
			content, diags = plugin.Content(configSchema)
			if diags.HasErrors() {
				return ret, fmt.Errorf(`Failed to parse "%s" plugin config`, name)
			}
		}
		err = ruleset.ApplyConfig(content, h.config.Sources())
		if err != nil {
			return ret, fmt.Errorf(`Failed to apply config to "%s" plugin`, name)
		}
		for _, runner := range runners {
			err = ruleset.Check(plugin.NewGRPCServer(runner, runners[len(runners)-1], loader.Files(), h.clientSDKVersions[name]))
			if err != nil {
				return ret, fmt.Errorf("Failed to check ruleset: %w", err)
			}
		}
	}

	// In order to publish that the issue has been fixed,
	// notify also the path where the past diagnostics were published.
	for _, path := range h.diagsPaths {
		ret[path] = []lsp.Diagnostic{}
	}
	h.diagsPaths = []string{}

	issues := tflint.Issues{}
	for _, runner := range runners {
		issues = append(issues, runner.LookupIssues()...)
	}

	files := loader.Files()
	for _, issue := range issues.Unique() {
		path := filepath.Join(h.rootDir, issue.Range.Filename)
		h.diagsPaths = append(h.diagsPaths, path)

		// Issues reported through module calls carry no source, so read it from the loader.
		src := issue.Source
		if src == nil {
			if file, exists := files[issue.Range.Filename]; exists {
				src = file.Bytes
			}
		}

		diag := lsp.Diagnostic{
			Message:  issue.Message,
			Severity: toLSPSeverity(issue.Rule.Severity()),
			Range: lsp.Range{
				Start: toLSPPosition(src, issue.Range.Start),
				End:   toLSPPosition(src, issue.Range.End),
			},
		}

		if ret[path] == nil {
			ret[path] = []lsp.Diagnostic{diag}
		} else {
			ret[path] = append(ret[path], diag)
		}
	}

	return ret, nil
}

// openFilesFs resolves the relative paths read by the loader against dir,
// because openFiles is keyed by absolute path. It is only used for reading.
type openFilesFs struct {
	afero.Fs
	dir string
}

func (f *openFilesFs) abs(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(f.dir, name)
}

func (f *openFilesFs) Open(name string) (afero.File, error) {
	return f.Fs.Open(f.abs(name))
}

func (f *openFilesFs) Stat(name string) (os.FileInfo, error) {
	return f.Fs.Stat(f.abs(name))
}

// toLSPPosition counts UTF-16 code units as LSP expects, not the grapheme clusters HCL columns count.
func toLSPPosition(src []byte, pos hcl.Pos) lsp.Position {
	if pos.Byte < 0 || pos.Byte > len(src) || bytes.Count(src[:pos.Byte], []byte{'\n'}) != pos.Line-1 {
		return lsp.Position{Line: pos.Line - 1, Character: pos.Column - 1}
	}

	lineStart := bytes.LastIndexByte(src[:pos.Byte], '\n') + 1
	character := 0
	for _, r := range string(src[lineStart:pos.Byte]) {
		character += utf16.RuneLen(r)
	}
	return lsp.Position{Line: pos.Line - 1, Character: character}
}

func uriToPath(uri lsp.DocumentURI) (string, error) {
	u, err := url.Parse(string(uri))
	if err != nil {
		return "", err
	}
	if u.Scheme != "file" || u.Host != "" {
		return "", fmt.Errorf("not a local file URI: %s", uri)
	}

	if runtime.GOOS == "windows" {
		return strings.TrimPrefix(u.Path, "/"), nil
	}
	return u.Path, nil
}

func pathToURI(path string) lsp.DocumentURI {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	uri := url.URL{Scheme: "file", Path: path}
	return lsp.DocumentURI(uri.String())
}

func toLSPSeverity(severity tflint.Severity) lsp.DiagnosticSeverity {
	switch severity {
	case sdk.ERROR:
		return lsp.Error
	case sdk.WARNING:
		return lsp.Warning
	case sdk.NOTICE:
		return lsp.Information
	default:
		panic(fmt.Sprintf("Unexpected severity: %s", severity))
	}
}
