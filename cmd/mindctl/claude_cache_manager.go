package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// claudeCacheManagerFiles is the mindctl-cache-manager mod for Claude Code, adapted from
// https://github.com/etding/cache-keeper (MIT; see cache-manager/LICENSE).
//
//go:embed all:cache-manager
var claudeCacheManagerFiles embed.FS

const (
	// claudeCacheManagerMarker is a keyword in the installed plugin.json, so a
	// user-owned directory at the same path is left alone.
	claudeCacheManagerMarker = `"mindctl-managed"`
	claudePluginDirs         = "CLAUDE_CODE_PLUGIN_DIRS"
)

func claudeCacheManagerPath(home string) string {
	return filepath.Join(home, ".mindctl", "cache-manager")
}

func claudeCacheManagerLegacyPath(home string) string {
	return filepath.Join(home, ".mindctl", "cache-keeper")
}

func claudePluginDirList(env *orderedObject) []string {
	var value string
	if raw, exists := env.get(claudePluginDirs); exists {
		_ = json.Unmarshal(raw, &value)
	}

	return slices.DeleteFunc(filepath.SplitList(value), func(dir string) bool { return dir == "" })
}

func setClaudePluginDirList(env *orderedObject, dirs []string) {
	if len(dirs) == 0 {
		env.delete(claudePluginDirs)
		return
	}

	encoded, _ := json.Marshal(strings.Join(dirs, string(os.PathListSeparator)))
	env.set(claudePluginDirs, encoded)
}

// hasOtherCacheKeeper reports whether the user already runs a plugin named
// cache-keeper. Loading mindctl's copy would silently replace it.
func hasOtherCacheKeeper(home string, settings, env *orderedObject) bool {
	var enabled map[string]any
	if raw, exists := settings.get("enabledPlugins"); exists {
		_ = json.Unmarshal(raw, &enabled)
	}

	for id, value := range enabled {
		if strings.HasPrefix(id, "cache-keeper@") && value != false {
			return true
		}
	}

	return slices.ContainsFunc(claudePluginDirList(env), func(dir string) bool {
		if filepath.Base(dir) != "cache-keeper" {
			return false
		}

		return dir != claudeCacheManagerPath(home) && dir != claudeCacheManagerLegacyPath(home)
	})
}

// installClaudeCacheManager writes the mindctl-cache-manager mod and adds it to the
// plugin directories Claude Code loads in every session, unless the user has a
// cache-keeper plugin of their own. It reports what it did for the setup
// message.
func installClaudeCacheManager(home string, settings, env *orderedObject) (string, error) {
	path := claudeCacheManagerPath(home)
	if hasOtherCacheKeeper(home, settings, env) {
		_, err := uninstallClaudeCacheManager(home, env)
		return "kept the existing cache-keeper plugin", err
	}

	if _, err := dropClaudeCacheManagerLegacy(home, env); err != nil {
		return "", err
	}

	removed, err := removeClaudeCacheManagerFiles(path)
	if err != nil {
		return "", err
	}

	if _, err := os.Lstat(path); err == nil {
		return fmt.Sprintf("left %s alone because mindctl did not write it", path), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	if err := writeClaudeCacheManagerFiles(path); err != nil {
		return "", fmt.Errorf("write mindctl-cache-manager: %w", err)
	}

	if dirs := claudePluginDirList(env); !slices.Contains(dirs, path) {
		setClaudePluginDirList(env, append(dirs, path))
	}

	if removed {
		return "refreshed mindctl-cache-manager at " + path, nil
	}

	return "added mindctl-cache-manager at " + path, nil
}

func writeClaudeCacheManagerFiles(path string) error {
	files, err := fs.Sub(claudeCacheManagerFiles, "cache-manager")
	if err != nil {
		return err
	}

	err = fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		body, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}

		return writeSetupFile(filepath.Join(path, filepath.FromSlash(name)), nil, body, 0600)
	})
	if err != nil {
		return err
	}

	prices := map[string]float64{}
	for id, price := range claudeStatuslinePricing().Models {
		prices[id] = price.Input
	}

	encoded, err := json.Marshal(prices)
	if err != nil {
		return err
	}

	body := fmt.Appendf(nil, "// Written by `mindctl --claude` from the gateway config: USD per million input tokens.\nexport const ROUTED_INPUT_PRICES: Record<string, number> = %s\n", encoded)
	return writeSetupFile(filepath.Join(path, "hooks", "routed-prices.ts"), nil, body, 0600)
}

// removeClaudeCacheManagerFiles deletes the mod's directory when mindctl wrote
// it. Claude Code adds generated types there, so the whole directory goes.
func removeClaudeCacheManagerFiles(path string) (bool, error) {
	manifest := filepath.Join(path, ".claude-plugin", "plugin.json")
	if _, err := os.Stat(manifest); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}

	owned, err := managedFileOwned(manifest, claudeCacheManagerMarker)
	if err != nil || !owned {
		return false, err
	}

	return true, os.RemoveAll(path)
}

func dropClaudePluginDir(env *orderedObject, path string) bool {
	dirs := claudePluginDirList(env)
	kept := slices.DeleteFunc(slices.Clone(dirs), func(dir string) bool { return dir == path })
	if len(kept) == len(dirs) {
		return false
	}

	setClaudePluginDirList(env, kept)
	return true
}

// dropClaudeCacheManagerLegacy removes the previous ~/.mindctl/cache-keeper
// install when mindctl wrote it, and drops that directory from the plugin list.
func dropClaudeCacheManagerLegacy(home string, env *orderedObject) (bool, error) {
	legacy := claudeCacheManagerLegacyPath(home)
	changed := dropClaudePluginDir(env, legacy)
	_, err := removeClaudeCacheManagerFiles(legacy)
	return changed, err
}

// uninstallClaudeCacheManager removes the mod and its plugin directory entry,
// and reports whether env changed.
func uninstallClaudeCacheManager(home string, env *orderedObject) (bool, error) {
	path := claudeCacheManagerPath(home)
	changed := dropClaudePluginDir(env, path)
	legacyChanged, err := dropClaudeCacheManagerLegacy(home, env)
	if err != nil {
		return changed, err
	}

	_, err = removeClaudeCacheManagerFiles(path)
	return changed || legacyChanged, err
}
