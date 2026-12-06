package cmd

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/fatih/color"
	"github.com/spf13/afero"
	"github.com/terraform-linters/tflint/plugin"
	"github.com/terraform-linters/tflint/tflint"
)

func (cli *CLI) init(opts Options) int {
	workingDirs, err := findWorkingDirs(opts)
	if err != nil {
		cli.formatter.Print(tflint.Issues{}, fmt.Errorf("Failed to find workspaces; %w", err), map[string][]byte{})
		return ExitCodeError
	}

	installed := false
	for _, wd := range workingDirs {
		err := cli.withinChangedDir(wd, func() error {
			cfg, err := tflint.LoadConfig(afero.Afero{Fs: afero.NewOsFs()}, opts.Config)
			if err != nil {
				if opts.Recursive {
					return fmt.Errorf("Failed to load TFLint config in %s; %w", wd, err)
				} else {
					return fmt.Errorf("Failed to load TFLint config; %w", err)
				}
			}

			plugins, err := autoInstallPlugins(cfg)
			if err != nil {
				return err
			}

			lockfilePath := plugin.LockfilePath(cfg.ConfigPath())
			lockfile, err := plugin.LoadLockfile(lockfilePath)
			if err != nil {
				return err
			}

			if opts.Lock {
				return cli.lockPlugins(opts, wd, cfg, plugins, lockfilePath, lockfile)
			}

			ok, err := cli.installPlugins(opts, wd, cfg, plugins, lockfilePath, lockfile)
			installed = installed || ok
			return err
		})
		if err != nil {
			cli.formatter.Print(tflint.Issues{}, err, map[string][]byte{})
			return ExitCodeError
		}
	}
	if !opts.Lock && !installed {
		fmt.Fprint(cli.outStream, "All plugins are already installed\n")
	}

	return ExitCodeOK
}

// autoInstallPlugins returns plugins that are installed automatically, sorted by name.
// Plugins without version or source need to be installed manually and are excluded.
func autoInstallPlugins(cfg *tflint.Config) ([]*tflint.PluginConfig, error) {
	plugins := []*tflint.PluginConfig{}
	versions := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(cfg.Plugins)) {
		pluginCfg := cfg.Plugins[name]
		if plugin.NewInstallConfig(cfg, pluginCfg).ManuallyInstalled() {
			continue
		}

		// The lockfile can record only one version per source
		if version, exists := versions[pluginCfg.Source]; exists && version != pluginCfg.Version {
			return nil, fmt.Errorf(`Failed to install a plugin; The plugin source "%s" is declared with multiple versions (%s, %s)`, pluginCfg.Source, version, pluginCfg.Version)
		}
		versions[pluginCfg.Source] = pluginCfg.Version

		plugins = append(plugins, pluginCfg)
	}
	return plugins, nil
}

// installPlugins installs plugins that are not installed yet in two phases.
// Installed plugins are left untouched, even if they are not recorded in the lockfile.
//
//  1. Fetch and verify releases of the plugins against the lockfile, and record them
//     in the lockfile. If any plugin fails, nothing is recorded and installed.
//  2. Install the plugins verifying against the lock entries.
//
// Returns true if any plugin is installed.
func (cli *CLI) installPlugins(opts Options, wd string, cfg *tflint.Config, plugins []*tflint.PluginConfig, lockfilePath string, lockfile *plugin.Lockfile) (bool, error) {
	targets := []*tflint.PluginConfig{}
	releases := []*plugin.Release{}
	defer func() {
		for _, release := range releases {
			release.Close()
		}
	}()

	for _, pluginCfg := range plugins {
		installCfg := plugin.NewInstallConfig(cfg, pluginCfg)

		_, err := plugin.FindPluginPath(installCfg)
		if err == nil {
			continue
		}
		if !os.IsNotExist(err) {
			if opts.Recursive {
				return false, fmt.Errorf("Failed to find a plugin in %s; %w", wd, err)
			} else {
				return false, fmt.Errorf("Failed to find a plugin; %w", err)
			}
		}

		if opts.Recursive {
			fmt.Fprintf(cli.outStream, "Installing \"%s\" plugin in %s...\n", pluginCfg.Name, wd)
		} else {
			fmt.Fprintf(cli.outStream, "Installing \"%s\" plugin...\n", pluginCfg.Name)
		}

		var locked *plugin.LockedPlugin
		if lockfile != nil {
			locked = lockfile.Plugins[pluginCfg.Source]
		}
		release, err := installCfg.FetchRelease(locked)
		if err != nil {
			return false, fmt.Errorf("Failed to install a plugin; %w", err)
		}
		cli.printSignatureWarning(installCfg, release.Warning)

		targets = append(targets, pluginCfg)
		releases = append(releases, release)
	}
	if len(releases) == 0 {
		return false, nil
	}

	// The lockfile is not available if there is no config file
	if lockfilePath != "" {
		created := lockfile == nil
		if created {
			lockfile = plugin.NewLockfile(lockfilePath)
		}
		for _, release := range releases {
			lockfile.Plugins[release.Entry.Source] = release.Entry
		}
		if _, err := cli.saveLockfile(lockfile, created); err != nil {
			return false, err
		}
	}

	for i, release := range releases {
		if _, err := release.Install(); err != nil {
			return false, fmt.Errorf("Failed to install a plugin; %w", err)
		}
		fmt.Fprintf(cli.outStream, "Installed \"%s\" (source: %s, version: %s)\n", targets[i].Name, targets[i].Source, targets[i].Version)
	}
	return true, nil
}

// lockPlugins fetches and verifies releases of all plugins declared in the config,
// and writes the lockfile that records exactly these plugins. Nothing is installed.
// If any plugin fails, the lockfile is not written.
func (cli *CLI) lockPlugins(opts Options, wd string, cfg *tflint.Config, plugins []*tflint.PluginConfig, lockfilePath string, lockfile *plugin.Lockfile) error {
	if lockfilePath == "" {
		if opts.Recursive {
			return fmt.Errorf("Failed to generate the lockfile in %s; No config file found. The lockfile is placed next to the config file", wd)
		} else {
			return errors.New("Failed to generate the lockfile; No config file found. The lockfile is placed next to the config file")
		}
	}

	entries := map[string]*plugin.LockedPlugin{}
	for _, pluginCfg := range plugins {
		installCfg := plugin.NewInstallConfig(cfg, pluginCfg)

		if opts.Recursive {
			fmt.Fprintf(cli.outStream, "Locking \"%s\" plugin in %s...\n", pluginCfg.Name, wd)
		} else {
			fmt.Fprintf(cli.outStream, "Locking \"%s\" plugin...\n", pluginCfg.Name)
		}

		var locked *plugin.LockedPlugin
		if lockfile != nil {
			locked = lockfile.Plugins[pluginCfg.Source]
		}
		release, err := installCfg.FetchRelease(locked)
		if err != nil {
			return fmt.Errorf("Failed to lock a plugin; %w", err)
		}
		release.Close()
		cli.printSignatureWarning(installCfg, release.Warning)

		entries[pluginCfg.Source] = release.Entry
	}

	created := lockfile == nil
	if created {
		lockfile = plugin.NewLockfile(lockfilePath)
	}
	lockfile.Plugins = entries
	written, err := cli.saveLockfile(lockfile, created)
	if err != nil {
		return err
	}
	if !written {
		fmt.Fprintf(cli.outStream, "Lockfile %s is up to date\n", lockfile.Path())
	}
	return nil
}

// saveLockfile writes the lockfile if it has been changed.
// Returns true if the lockfile was written.
func (cli *CLI) saveLockfile(lockfile *plugin.Lockfile, created bool) (bool, error) {
	written, err := lockfile.Save()
	if err != nil {
		return false, err
	}
	if written {
		if created {
			fmt.Fprintf(cli.outStream, "Created lockfile %s\n", lockfile.Path())
		} else {
			fmt.Fprintf(cli.outStream, "Updated lockfile %s\n", lockfile.Path())
		}
	}
	return written, nil
}

func (cli *CLI) printSignatureWarning(installCfg *plugin.InstallConfig, warning error) {
	switch {
	case errors.Is(warning, plugin.ErrPluginNotVerified):
		if installCfg.Signature == string(plugin.SignatureModeNone) {
			_, _ = color.New(color.FgYellow).Fprintln(cli.outStream, `The plugin signature verification is disabled. Please be aware that disabling verification can pose security risks`)
		} else {
			_, _ = color.New(color.FgYellow).Fprintln(cli.outStream, `No signing key or attestations found. The plugin signature is not verified`)
		}
	case errors.Is(warning, plugin.ErrLegacySigningKeyUsed):
		_, _ = color.New(color.FgYellow).Fprintln(cli.outStream, `The plugin was signed using a legacy PGP signing key. Please update the plugin to the latest version`)
	}
}
