package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/google/go-github/v81/github"
	"github.com/klauspost/compress/snappy"
	"github.com/terraform-linters/tflint/tflint"
	"golang.org/x/net/idna"
	"golang.org/x/oauth2"
)

const defaultSourceHost = "github.com"

type SignatureMode string

const (
	SignatureModeAuto        SignatureMode = "auto"
	SignatureModeAttestation SignatureMode = "attestation"
	SignatureModePGP         SignatureMode = "pgp"
	SignatureModeNone        SignatureMode = "none"
)

// InstallConfig is a config for plugin installation.
// This is a wrapper for PluginConfig and manages naming conventions
// and directory names for installation.
// Note that need a global config to manage installation directory.
type InstallConfig struct {
	globalConfig *tflint.Config

	*tflint.PluginConfig
}

// NewInstallConfig returns a new InstallConfig from passed PluginConfig.
func NewInstallConfig(config *tflint.Config, pluginCfg *tflint.PluginConfig) *InstallConfig {
	return &InstallConfig{globalConfig: config, PluginConfig: pluginCfg}
}

// ManuallyInstalled returns whether the plugin should be installed manually.
// If source or version is omitted, you will have to install it manually.
func (c *InstallConfig) ManuallyInstalled() bool {
	return c.Version == "" || c.Source == ""
}

// InstallPath returns an installation path from the plugin directory.
func (c *InstallConfig) InstallPath() string {
	return filepath.Join(c.Source, c.Version, fmt.Sprintf("tflint-ruleset-%s", c.Name))
}

// TagName returns a tag name that the GitHub release should meet.
// The version must not contain leading "v", as the prefix "v" is added here,
// and the release tag must be in a format similar to `v1.1.1`.
func (c *InstallConfig) TagName() string {
	return fmt.Sprintf("v%s", c.Version)
}

// AssetName returns a name that the asset contained in the release should meet.
// The name must be in a format similar to `tflint-ruleset-aws_darwin_amd64.zip`.
func (c *InstallConfig) AssetName() string {
	return fmt.Sprintf("tflint-ruleset-%s_%s_%s.zip", c.Name, runtime.GOOS, runtime.GOARCH)
}

// CertificateIdentitySANRegex returns a regular expression that matches
// the Subject Alternative Name in the certificate in keyless signing.
// Typically the SAN will be a value like https://github.com/terraform-linters/tflint-ruleset-aws/.github/workflows/release.yml@refs/tags/v0.35.0
// This ensures that the installed plugin was indeed built from that source repository.
func (c *InstallConfig) CertificateIdentitySANRegex() string {
	return fmt.Sprintf("^https://%s/%s/%s/", regexp.QuoteMeta(c.SourceHost), regexp.QuoteMeta(c.SourceOwner), regexp.QuoteMeta(c.SourceRepo))
}

// CertificateIdentityIssuer returns the iss field of the OIDC token for keyless signing.
// This ensures that the OIDC token was indeed issued by GitHub.
func (c *InstallConfig) CertificateIdentityIssuer() string {
	// https://docs.github.com/en/actions/security-for-github-actions/security-hardening-your-deployments/about-security-hardening-with-openid-connect#understanding-the-oidc-token
	return "https://token.actions.githubusercontent.com"
}

var (
	ErrPluginNotVerified    = errors.New("plugin not verified")
	ErrLegacySigningKeyUsed = errors.New("legacy signing key used")
)

// Install fetches the release from GitHub and puts the binary in the plugin directory.
// This is a shorthand for FetchRelease and Release.Install without a lockfile.
// If the signature is not fully verified, the plugin is installed and
// ErrPluginNotVerified or ErrLegacySigningKeyUsed is returned.
func (c *InstallConfig) Install() (string, error) {
	release, err := c.FetchRelease(nil)
	if err != nil {
		return "", err
	}
	defer release.Close()

	path, err := release.Install()
	if err != nil {
		return "", err
	}
	return path, release.Warning
}

// Release is a plugin release fetched from GitHub and verified by FetchRelease.
// It holds the lock entry of the release and the resources needed to install it.
// It is the caller's responsibility to call Close to remove temporary files.
type Release struct {
	// Entry is the lock entry of the release that should be recorded in the lockfile.
	// It always contains the binary hash for the current platform.
	Entry *LockedPlugin
	// Warning is ErrPluginNotVerified or ErrLegacySigningKeyUsed if the signature
	// of the release is not fully verified. Otherwise, it is nil.
	Warning error

	config      *InstallConfig
	client      *github.Client
	assets      map[string]*github.ReleaseAsset
	checksummer *Checksummer
	// zipFile is the downloaded and verified zip file. nil if not downloaded yet.
	zipFile *os.File
}

// FetchRelease fetches the release from GitHub, verifies it, and returns
// the lock entry of the release. It does not install anything.
// The release must always contain a checksum file and meet the following conventions:
//
//   - The release must be tagged with a name like v1.1.1
//   - The release must contain an asset with a name like tflint-ruleset-{name}_{GOOS}_{GOARCH}.zip
//   - The zip file must contain a binary named tflint-ruleset-{name} (tflint-ruleset-{name}.exe in Windows)
//   - The release must contain a checksum file for the zip file with the name checksums.txt
//   - The checksum file must contain a sha256 hash and filename
//
// If possible, verify the signature to ensure that the checksum file has not been tampered with.
//
// Binary hashes for all platforms are taken from checksums.txt if available.
// Otherwise, the zip file for the current platform is downloaded to calculate
// the binary hash, and it is reused by Release.Install.
//
// If a lock entry is passed, the release is verified against it:
//
//   - The source repository ID must match the locked one
//   - If the version matches, the binary hashes must match the locked ones.
//     Locked hashes for other platforms are kept in the returned entry.
func (c *InstallConfig) FetchRelease(locked *LockedPlugin) (*Release, error) {
	ctx := context.Background()
	client, err := newGitHubClient(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("Failed to create GitHub client: %s", err)
	}

	// Verify the repository ID before downloading anything
	repo, err := c.fetchRepository(ctx, client)
	if err != nil {
		return nil, fmt.Errorf("Failed to get GitHub repository metadata: %s", err)
	}
	if err := locked.verifyRepositoryID(repo.GetID()); err != nil {
		return nil, err
	}

	assets, checksum, attestations, err := c.fetchFromGitHub(ctx, client)
	if err != nil {
		return nil, err
	}
	release := &Release{config: c, client: client, assets: assets}

	sigchecker := NewSignatureChecker(c)
	sigMode := c.signatureMode(repo, attestations, sigchecker)
	switch sigMode {
	case SignatureModeAttestation:
		log.Printf("[DEBUG] Verifying using artifact attestations")
		if err := sigchecker.VerifyAttestations(bytes.NewReader(checksum), attestations); err != nil {
			return nil, fmt.Errorf("Failed to check checksums.txt signature: %s", err)
		}
		log.Printf("[DEBUG] Verified signature successfully")

	case SignatureModePGP:
		log.Printf("[DEBUG] Download checksums.txt.sig")
		signatureFile, err := c.downloadToTempFile(ctx, client, assets["checksums.txt.sig"])
		if signatureFile != nil {
			defer os.Remove(signatureFile.Name())
		}
		if err != nil {
			return nil, fmt.Errorf("Failed to download checksums.txt.sig: %s", err)
		}

		log.Printf("[DEBUG] Verifying using PGP signing key")
		if err := sigchecker.VerifyPGPSignature(bytes.NewReader(checksum), signatureFile); err != nil {
			return nil, fmt.Errorf("Failed to check checksums.txt signature: %s", err)
		}
		log.Printf("[DEBUG] Verified signature successfully")

		// If using built-in signing key, a warning will be shown.
		if sigchecker.GetSigningKey() == builtinSigningKey {
			release.Warning = ErrLegacySigningKeyUsed
		}

	case SignatureModeNone:
		log.Printf("[DEBUG] Skipping signature verification")
		release.Warning = ErrPluginNotVerified

	default:
		panic(fmt.Sprintf("never happened. signature=%s", sigMode))
	}

	release.checksummer, err = NewChecksummer(bytes.NewReader(checksum))
	if err != nil {
		return nil, fmt.Errorf("Failed to parse checksums file: %s", err)
	}

	hashes := release.checksummer.binaryHashes(c.Name)
	platform := currentPlatform()
	if _, exists := hashes[platform]; !exists {
		log.Printf("[DEBUG] No binary hash for %s found in checksums.txt. Calculate the hash from the downloaded binary", platform)
		binaryHash, err := release.hashBinary()
		if err != nil {
			release.Close()
			return nil, err
		}
		hashes[platform] = binaryHash
	}

	release.Entry, err = c.newLockedPlugin(locked, repo.GetID(), hashes)
	if err != nil {
		release.Close()
		return nil, err
	}
	return release, nil
}

// newLockedPlugin returns a new lock entry with the given hashes.
// If the passed lock entry has the same version, the hashes must match
// the locked ones. Locked hashes for other platforms are kept.
func (c *InstallConfig) newLockedPlugin(locked *LockedPlugin, repositoryID int64, hashes map[string]string) (*LockedPlugin, error) {
	if locked != nil && locked.Version == c.Version {
		for _, platform := range slices.Sorted(maps.Keys(locked.Hashes)) {
			lockedHash := locked.Hashes[platform]
			hash, exists := hashes[platform]
			if !exists {
				hashes[platform] = lockedHash
				continue
			}
			if hash != lockedHash {
				return nil, fmt.Errorf(`The hash of the "%s" plugin binary for %s does not match the lockfile: locked=%s, actual=%s. The release may have been tampered with`, c.Source, platform, lockedHash, hash)
			}
		}
	}

	return &LockedPlugin{
		Source:       c.Source,
		Version:      c.Version,
		RepositoryID: repositoryID,
		Hashes:       hashes,
	}, nil
}

// verifyRepositoryID checks that the given repository ID matches the locked one.
// If the receiver is nil (not locked), it always succeeds.
func (p *LockedPlugin) verifyRepositoryID(id int64) error {
	if p == nil || p.RepositoryID == id {
		return nil
	}
	return fmt.Errorf(`The repository ID of "%s" does not match the lockfile: locked=%d, actual=%d. The repository may have been deleted and recreated by someone else. If this change is expected, remove the plugin entry from the lockfile and run "tflint --init" again`, p.Source, p.RepositoryID, id)
}

// Install puts the plugin binary in the plugin directory.
// The binary is extracted to a temporary file first, and moved to the install path
// only after verifying the binary hash against the lock entry, so that binaries
// failing the verification are never installed.
func (r *Release) Install() (string, error) {
	c := r.config
	dir, err := getPluginDir(c.globalConfig)
	if err != nil {
		return "", fmt.Errorf("Failed to get plugin dir: %w", err)
	}

	path := filepath.Join(dir, c.InstallPath()+fileExt())
	log.Printf("[DEBUG] Mkdir plugin dir: %s", filepath.Dir(path))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("Failed to mkdir to %s: %w", filepath.Dir(path), err)
	}

	tmpPath, err := r.extractBinary(filepath.Dir(path))
	if tmpPath != "" {
		defer os.Remove(tmpPath)
	}
	if err != nil {
		return "", err
	}
	binaryHash, err := r.checksummer.HashFile(tmpPath)
	if err != nil {
		return "", fmt.Errorf("Failed to calculate the hash of the plugin binary: %s", err)
	}
	platform := currentPlatform()
	if expected := r.Entry.Hashes[platform]; binaryHash != expected {
		return "", fmt.Errorf(`The hash of the "%s" plugin binary for %s does not match the expected one: expected=%s, actual=%s`, c.Source, platform, expected, binaryHash)
	}

	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return "", fmt.Errorf("Failed to change the permission of %s: %s", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return "", fmt.Errorf("Failed to move the plugin binary to %s: %s", path, err)
	}

	log.Printf("[DEBUG] Installed %s successfully", path)
	return path, nil
}

// Close removes temporary files.
func (r *Release) Close() {
	if r.zipFile != nil {
		r.zipFile.Close()
		os.Remove(r.zipFile.Name())
		r.zipFile = nil
	}
}

// hashBinary returns the hash of the plugin binary for the current platform.
func (r *Release) hashBinary() (string, error) {
	tmpPath, err := r.extractBinary("")
	if tmpPath != "" {
		defer os.Remove(tmpPath)
	}
	if err != nil {
		return "", err
	}
	binaryHash, err := r.checksummer.HashFile(tmpPath)
	if err != nil {
		return "", fmt.Errorf("Failed to calculate the hash of the plugin binary: %s", err)
	}
	return binaryHash, nil
}

// extractBinary extracts the plugin binary from the zip file to a temporary file
// in the given directory (the default directory for temporary files if empty).
// The zip file is downloaded and verified if not downloaded yet.
// It is the caller's responsibility to remove the returned file.
func (r *Release) extractBinary(dir string) (string, error) {
	c := r.config
	if err := r.downloadZip(); err != nil {
		return "", err
	}

	name := filepath.Base(c.InstallPath() + fileExt())
	tmpFile, err := os.CreateTemp(dir, name+".*.tmp")
	if err != nil {
		return "", fmt.Errorf("Failed to create a temporary file: %s", err)
	}
	tmpPath := tmpFile.Name()
	tmpFile.Close()

	if err = extractFileFromZipFile(r.zipFile, name, tmpPath); err != nil {
		return tmpPath, fmt.Errorf("Failed to extract binary from %s: %s", c.AssetName(), err)
	}
	return tmpPath, nil
}

// downloadZip downloads the zip file for the current platform and verifies it
// against checksums.txt. It does nothing if the zip file is already downloaded.
func (r *Release) downloadZip() error {
	if r.zipFile != nil {
		return nil
	}
	c := r.config

	log.Printf("[DEBUG] Download %s", c.AssetName())
	zipFile, err := c.downloadToTempFile(context.Background(), r.client, r.assets[c.AssetName()])
	if zipFile != nil {
		r.zipFile = zipFile
	}
	if err != nil {
		r.Close()
		return fmt.Errorf("Failed to download %s: %s", c.AssetName(), err)
	}
	if err = r.checksummer.Verify(c.AssetName(), zipFile); err != nil {
		r.Close()
		return fmt.Errorf("Failed to verify checksums: %s", err)
	}
	log.Printf("[DEBUG] Matched checksum successfully")
	return nil
}

func (c *InstallConfig) signatureMode(repo *github.Repository, attestations []*github.Attestation, sigchecker *SignatureChecker) SignatureMode {
	switch SignatureMode(c.Signature) {
	case SignatureModeAttestation, SignatureModePGP, SignatureModeNone:
		return SignatureMode(c.Signature)

	case "", SignatureModeAuto:
		// Prefer to use artifact attestations if available
		if c.shouldVerifyAttestations(repo, attestations) {
			return SignatureModeAttestation
		}
		// Fallback to PGP signing key verification
		if sigchecker.HasSigningKey() {
			return SignatureModePGP
		}
		log.Printf("[DEBUG] No signing key or attestations found, skipping signature verification")
		return SignatureModeNone

	default:
		panic(fmt.Sprintf("never happened. signature=%s", c.Signature))
	}
}

func (c *InstallConfig) shouldVerifyAttestations(repo *github.Repository, attestations []*github.Attestation) bool {
	// If the repository is private, we ignore attestations because we need to apply a different policy.
	// See https://github.com/terraform-linters/tflint/issues/2209
	if repo != nil && repo.Private != nil && *repo.Private {
		return false
	}
	return len(attestations) > 0
}

func (c *InstallConfig) fetchFromGitHub(ctx context.Context, client *github.Client) (map[string]*github.ReleaseAsset, []byte, []*github.Attestation, error) {
	assets, err := c.fetchReleaseAssets(ctx, client)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("Failed to fetch GitHub releases: %w", err)
	}

	log.Printf("[DEBUG] Download checksums.txt")
	checksumsFile, err := c.downloadToTempFile(ctx, client, assets["checksums.txt"])
	if checksumsFile != nil {
		defer os.Remove(checksumsFile.Name())
	}
	if err != nil {
		return assets, nil, nil, fmt.Errorf("Failed to download checksums.txt: %s", err)
	}
	checksum, err := io.ReadAll(checksumsFile)
	if err != nil {
		return assets, nil, nil, fmt.Errorf("Failed to read checksums.txt: %s", err)
	}

	// GitHub Enterprise Server does not support Artifact Attestations
	if c.SourceHost != defaultSourceHost {
		log.Printf("[DEBUG] Artifact attestations are not supported on GitHub Enterprise Server and will be ignored")
		return assets, checksum, nil, nil
	}
	attestations, err := c.fetchArtifactAttestations(ctx, client, checksum)
	if err != nil {
		// If attestations are not available or not accessible, ignore them and
		// continue with the remaining verification flow.
		if isIgnorableAttestationError(err) {
			log.Printf("[DEBUG] Artifact attestations unavailable and will be ignored: %s", err)
			return assets, checksum, nil, nil
		} else {
			return assets, checksum, nil, fmt.Errorf("Failed to download artifact attestations: %s", err)
		}
	}

	return assets, checksum, attestations, nil
}

// fetchRepository fetches GitHub repository metadata.
func (c *InstallConfig) fetchRepository(ctx context.Context, client *github.Client) (*github.Repository, error) {
	repo, _, err := client.Repositories.Get(ctx, c.SourceOwner, c.SourceRepo)
	return repo, err
}

// fetchReleaseAssets fetches assets from the GitHub release.
// The release is determined by the source path and tag name.
func (c *InstallConfig) fetchReleaseAssets(ctx context.Context, client *github.Client) (map[string]*github.ReleaseAsset, error) {
	assets := map[string]*github.ReleaseAsset{}

	release, _, err := client.Repositories.GetReleaseByTag(ctx, c.SourceOwner, c.SourceRepo, c.TagName())
	if err != nil {
		return assets, err
	}

	for _, asset := range release.Assets {
		log.Printf("[DEBUG] asset found: %s", asset.GetName())
		assets[asset.GetName()] = asset
	}
	return assets, nil
}

// attestationsResponse is like github.AttestationsResponse, but also captures
// the bundle_url field, which go-github does not expose. GitHub may serve the
// sigstore bundle from blob storage instead of embedding it in the response.
//
// See https://github.com/terraform-linters/tflint/issues/2591
type attestationsResponse struct {
	Attestations []*attestation `json:"attestations"`
}

type attestation struct {
	Bundle       json.RawMessage `json:"bundle"`
	BundleURL    string          `json:"bundle_url"`
	RepositoryID int64           `json:"repository_id"`
}

// fetchArtifactAttestations fetches GitHub Artifact Attestations based on the given artifact.
func (c *InstallConfig) fetchArtifactAttestations(ctx context.Context, client *github.Client, artifact []byte) ([]*github.Attestation, error) {
	hash := sha256.New()
	if _, err := hash.Write(artifact); err != nil {
		return []*github.Attestation{}, err
	}
	digest := hex.EncodeToString(hash.Sum(nil))

	// Since go-github does not support the bundle_url field,
	// send a direct request instead of using client.Repositories.ListAttestations
	u := fmt.Sprintf("repos/%s/%s/attestations/sha256:%s", c.SourceOwner, c.SourceRepo, digest)
	req, err := client.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return []*github.Attestation{}, err
	}
	var resp attestationsResponse
	if _, err := client.Do(ctx, req, &resp); err != nil {
		return []*github.Attestation{}, err
	}

	attestations := make([]*github.Attestation, 0, len(resp.Attestations))
	for _, a := range resp.Attestations {
		b := a.Bundle
		if isNullJSON(b) {
			if a.BundleURL == "" {
				return []*github.Attestation{}, fmt.Errorf("attestation has no bundle or bundle URL")
			}
			b, err = downloadAttestationBundle(ctx, a.BundleURL)
			if err != nil {
				return []*github.Attestation{}, err
			}
		}
		attestations = append(attestations, &github.Attestation{Bundle: b, RepositoryID: a.RepositoryID})
	}
	return attestations, nil
}

// isNullJSON returns whether the raw JSON value is empty or the null literal.
func isNullJSON(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

// downloadAttestationBundle downloads a sigstore bundle from the given URL.
// GitHub serves bundles from blob storage as snappy-compressed JSON.
func downloadAttestationBundle(ctx context.Context, url string) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to download attestation bundle: %s", resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	decoded, err := snappy.Decode(nil, body)
	if err != nil {
		return nil, fmt.Errorf("failed to decompress attestation bundle: %s", err)
	}
	return decoded, nil
}

func isIgnorableAttestationError(err error) bool {
	var gerr *github.ErrorResponse
	if !errors.As(err, &gerr) || gerr.Response == nil {
		return false
	}

	switch gerr.Response.StatusCode {
	case http.StatusForbidden, http.StatusNotFound:
		return true
	default:
		return false
	}
}

// downloadToTempFile download assets from GitHub to a local temp file.
// It is the caller's responsibility to delete the generated the temp file.
func (c *InstallConfig) downloadToTempFile(ctx context.Context, client *github.Client, asset *github.ReleaseAsset) (*os.File, error) {
	if asset == nil {
		return nil, fmt.Errorf("file not found in the GitHub release. Does the release contain the file with the correct name ?")
	}

	downloader, _, err := client.Repositories.DownloadReleaseAsset(ctx, c.SourceOwner, c.SourceRepo, asset.GetID(), http.DefaultClient)
	if err != nil {
		return nil, err
	}
	defer downloader.Close()

	file, err := os.CreateTemp("", "tflint-download-temp-file-*")
	if err != nil {
		return nil, err
	}
	if _, err = io.Copy(file, downloader); err != nil {
		return file, err
	}
	if _, err := file.Seek(0, 0); err != nil {
		return file, err
	}

	log.Printf("[DEBUG] Downloaded to %s", file.Name())
	return file, nil
}

// getGitHubToken gets a GitHub access token from environment variables.
// Environment variables are used in the following order of priority:
//
//   - GITHUB_TOKEN_{source_host} (e.g. GITHUB_TOKEN_example_com)
//   - GITHUB_TOKEN
//
// In most cases, GITHUB_TOKEN will meet your requirements, but GITHUB_TOKEN_{source_host}
// can be useful, for example if you are hosting your plugin on GHES.
// The host name must be normalized with Punycode, and "-" can be converted to "__" and "." to "-".
func (c *InstallConfig) getGitHubToken() string {
	prefix := "GITHUB_TOKEN_"
	for _, env := range os.Environ() {
		name, value, ok := strings.Cut(env, "=")
		if !ok {
			continue
		}

		if !strings.HasPrefix(name, prefix) {
			continue
		}

		rawHost := name[len(prefix):]
		rawHost = strings.ReplaceAll(rawHost, "__", "-")
		rawHost = strings.ReplaceAll(rawHost, "_", ".")
		host, err := idna.Lookup.ToUnicode(rawHost)
		if err != nil {
			log.Printf(`[DEBUG] Failed to convert "%s" to Unicode format: %s`, rawHost, err)
			continue
		}

		if host != c.SourceHost {
			continue
		}
		log.Printf("[DEBUG] %s set, plugin requests to %s will be authenticated", name, c.SourceHost)
		return value
	}

	if t := os.Getenv("GITHUB_TOKEN"); t != "" {
		log.Printf("[DEBUG] GITHUB_TOKEN set, plugin requests to the GitHub API will be authenticated")
		return t
	}

	return ""
}

// extractFileFromZipFile extracts the file with the given name from the zip file to savePath.
func extractFileFromZipFile(zipFile *os.File, name string, savePath string) error {
	zipFileStat, err := zipFile.Stat()
	if err != nil {
		return err
	}
	zipReader, err := zip.NewReader(zipFile, zipFileStat.Size())
	if err != nil {
		return err
	}

	var reader io.ReadCloser
	for _, f := range zipReader.File {
		log.Printf("[DEBUG] file found in zip: %s", f.Name)
		if f.Name != name {
			continue
		}

		reader, err = f.Open()
		if err != nil {
			return err
		}
		defer reader.Close()
		break
	}
	if reader == nil {
		return fmt.Errorf("file not found. Does the zip contain %s ?", name)
	}

	file, err := os.OpenFile(savePath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	defer file.Close()

	if _, err := io.Copy(file, reader); err != nil {
		os.Remove(file.Name())
		return err
	}

	return nil
}

func newGitHubClient(ctx context.Context, config *InstallConfig) (*github.Client, error) {
	hc := &http.Client{
		Transport: http.DefaultTransport,
	}

	if t := config.getGitHubToken(); t != "" {
		hc = oauth2.NewClient(ctx, oauth2.StaticTokenSource(&oauth2.Token{
			AccessToken: t,
		}))
	}

	hc.Transport = &requestLoggingTransport{hc.Transport}

	if config.SourceHost == defaultSourceHost {
		return github.NewClient(hc), nil
	}

	baseURL := fmt.Sprintf("https://%s/", config.SourceHost)
	return github.NewClient(hc).WithEnterpriseURLs(baseURL, baseURL)
}

func fileExt() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// requestLoggingTransport wraps an existing RoundTripper and prints DEBUG logs before each request
type requestLoggingTransport struct {
	http.RoundTripper
}

func (s *requestLoggingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	log.Printf("[DEBUG] Request to %s", r.URL)
	return s.RoundTripper.RoundTrip(r)
}
