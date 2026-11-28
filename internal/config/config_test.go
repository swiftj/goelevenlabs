package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtensionSettingsKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "Library", "Application Support", "Claude", "Claude Extensions Settings")
	_ = os.MkdirAll(dir, 0o700)
	write := func(id, body string) { _ = os.WriteFile(filepath.Join(dir, id+".json"), []byte(body), 0o600) }

	if k, _ := claudeExtensionSettings(); k != "" {
		t.Fatalf("no settings: got key %q", k)
	}
	write("local.mcpb.john-swift.goelevenlabs", `{"userConfig":{"api_key":"djEwBLOBencrypted","output_dir":"/tmp/out"}}`)
	write("ant.dir.gh.elevenlabs.elevenlabs-player", `{"userConfig":{"api_key":"sk_player"}}`)
	if k, out := claudeExtensionSettings(); k != "sk_player" || out != "/tmp/out" {
		t.Errorf("encrypted own key must be skipped for the Player key: %q %q", k, out)
	}
	write("local.mcpb.john-swift.goelevenlabs", `{"userConfig":{"api_key":" sk_own "}}`)
	if k, _ := claudeExtensionSettings(); k != "sk_own" {
		t.Errorf("own extension key should win: %q", k)
	}
}
