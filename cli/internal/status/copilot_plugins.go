package status

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// copilotPlugin is one Steer plugin Copilot CLI's records name: root is the directory
// Copilot loads it from, and enabled whether it loads it.
type copilotPlugin struct {
	root    string
	enabled bool
}

// copilotPlugins reads the Steer plugins Copilot CLI's records name under its
// configuration directory dir. A copied plugin is an installedPlugins entry of
// config.json; a plugin that a directory marketplace names by a relative path is
// loaded in place and recorded only in settings.json, under extraKnownMarketplaces
// and enabledPlugins. An uninstall drops a copy's entry and disables an in-place
// plugin. ok is false when either file exists but cannot be read.
func copilotPlugins(dir string) (plugins []copilotPlugin, ok bool) {
	var settings struct {
		Enabled     map[string]any `json:"enabledPlugins"`
		Marketplace map[string]struct {
			Source struct {
				Source string `json:"source"`
				Path   string `json:"path"`
			} `json:"source"`
		} `json:"extraKnownMarketplaces"`
	}
	var config struct {
		Installed []struct {
			Name        string `json:"name"`
			Marketplace string `json:"marketplace"`
			CachePath   string `json:"cache_path"`
			Enabled     *bool  `json:"enabled"`
		} `json:"installedPlugins"`
	}
	if !readCommentedJSON(filepath.Join(dir, "settings.json"), &settings) ||
		!readCommentedJSON(filepath.Join(dir, "config.json"), &config) {
		return nil, false
	}
	enabled := func(marketplace string) bool {
		on, listed := settings.Enabled[pluginName+"@"+marketplace]
		return !listed || on == true
	}
	for _, p := range config.Installed {
		if p.Name == pluginName && p.CachePath != "" {
			plugins = append(plugins, copilotPlugin{root: filepath.Clean(p.CachePath),
				enabled: (p.Enabled == nil || *p.Enabled) && enabled(p.Marketplace)})
		}
	}
	for name, m := range settings.Marketplace {
		if m.Source.Source != "directory" || m.Source.Path == "" {
			continue
		}
		for _, rel := range inPlacePlugins(m.Source.Path) {
			plugins = append(plugins, copilotPlugin{root: filepath.Join(m.Source.Path, rel),
				enabled: settings.Enabled[pluginName+"@"+name] == true})
		}
	}
	return plugins, true
}

// inPlacePlugins returns the relative source path of each Steer plugin the marketplace
// at root names by path rather than by a remote source.
func inPlacePlugins(root string) []string {
	var doc struct {
		Plugins []struct {
			Name   string          `json:"name"`
			Source json.RawMessage `json:"source"`
		} `json:"plugins"`
	}
	data, err := os.ReadFile(filepath.Join(root, ".claude-plugin", "marketplace.json"))
	if err != nil || json.Unmarshal(data, &doc) != nil {
		return nil
	}
	var out []string
	for _, p := range doc.Plugins {
		var rel string
		if p.Name == pluginName && json.Unmarshal(p.Source, &rel) == nil && !filepath.IsAbs(rel) {
			out = append(out, rel)
		}
	}
	return out
}

// readCommentedJSON decodes a JSON file whose lines may be whole-line // comments into
// v. A missing file leaves v empty and reads as success.
func readCommentedJSON(path string, v any) bool {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return true
	}
	if err != nil {
		return false
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			lines[i] = ""
		}
	}
	return json.Unmarshal([]byte(strings.Join(lines, "\n")), v) == nil
}
