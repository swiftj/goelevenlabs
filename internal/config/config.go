// Package config resolves the API key, output folder, cache folder and cast file.
package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Config is the runtime configuration. Every field has a sensible default.
type Config struct {
	APIKey         string `json:"api_key,omitempty"`
	OutputDir      string `json:"output_dir,omitempty"`
	CacheDir       string `json:"cache_dir,omitempty"`
	MaxConcurrency int    `json:"max_concurrency,omitempty"`
	// Encoder: "auto" (ffmpeg/libmp3lame when found, else built-in), "builtin", "ffmpeg".
	Encoder string `json:"encoder,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
}

// Dir is the per-user config directory (~/.config/goelevenlabs).
func Dir() string {
	if d := os.Getenv("GOELEVENLABS_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "goelevenlabs")
}

// extensionIDs are Claude Desktop extensions whose saved settings may hold an ElevenLabs key:
// this server's own extension first, then the ElevenLabs Player extension.
var extensionIDs = []string{"local.mcpb.john-swift.goelevenlabs", "ant.dir.gh.elevenlabs.elevenlabs-player"}

// claudeExtensionSettings reads the API key and output folder saved in Claude Desktop's
// extension settings, so a key entered once in Claude Desktop's settings UI also works when
// the same binary runs elsewhere (e.g. Claude Code). A value that isn't a plain ElevenLabs key
// (Claude Desktop may store sensitive fields encrypted) is ignored.
func claudeExtensionSettings() (key, out string) {
	home, _ := os.UserHomeDir()
	for _, id := range extensionIDs {
		b, err := os.ReadFile(filepath.Join(home, "Library", "Application Support", "Claude", "Claude Extensions Settings", id+".json"))
		if err != nil {
			continue
		}
		var s struct {
			UserConfig struct {
				APIKey    string `json:"api_key"`
				OutputDir string `json:"output_dir"`
			} `json:"userConfig"`
		}
		if json.Unmarshal(b, &s) != nil {
			continue
		}
		k := strings.TrimSpace(s.UserConfig.APIKey)
		if !strings.HasPrefix(k, "sk_") {
			k = ""
		}
		if key == "" {
			key = k
		}
		if out == "" {
			out = s.UserConfig.OutputDir
		}
		if key != "" {
			return key, out
		}
	}
	return key, out
}

// Load merges, in order of precedence: environment (set by Claude Desktop from the
// extension's settings UI), ~/.config/goelevenlabs/config.json, Claude Desktop's saved
// extension settings, and defaults.
func Load() (*Config, error) {
	c := &Config{}
	if b, err := os.ReadFile(filepath.Join(Dir(), "config.json")); err == nil {
		if err := json.Unmarshal(b, c); err != nil {
			return nil, errors.New("config.json: " + err.Error())
		}
	}
	extKey, extOut := claudeExtensionSettings()
	pick := func(vals ...string) string {
		for _, v := range vals {
			if strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	home, _ := os.UserHomeDir()
	c.APIKey = pick(os.Getenv("ELEVENLABS_API_KEY"), c.APIKey, extKey)
	c.OutputDir = ExpandHome(pick(os.Getenv("ELEVENLABS_OUTPUT_DIR"), c.OutputDir, extOut, filepath.Join(home, "Audio")))
	cacheBase, _ := os.UserCacheDir()
	c.CacheDir = ExpandHome(pick(os.Getenv("GOELEVENLABS_CACHE_DIR"), c.CacheDir, filepath.Join(cacheBase, "goelevenlabs")))
	c.Encoder = pick(os.Getenv("GOELEVENLABS_ENCODER"), c.Encoder, "auto")
	c.BaseURL = pick(os.Getenv("ELEVENLABS_BASE_URL"), c.BaseURL, "https://api.elevenlabs.io")
	if c.MaxConcurrency <= 0 {
		c.MaxConcurrency = 4
	}
	return c, nil
}

// ExpandHome expands a leading ~.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}
