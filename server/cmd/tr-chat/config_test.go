package main

import (
	"bytes"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func isolateConfig(t *testing.T) {
	t.Helper()
	for _, key := range []string{"CONFIG", "ADDR", "REGISTRATION", "DATA", "INVITE_USES", "INVITE_TTL"} {
		t.Setenv("TR_CHAT_"+key, "")
	}
	t.Setenv("TR_CHAT_CONFIG", "config.example.json")
}

func TestBootstrapConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := ensureConfig(path); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, configTemplate) {
		t.Fatal("missing default config", err)
	}
	edited := bytes.Replace(configTemplate, []byte("8080"), []byte("9580"), 1)
	if err := os.WriteFile(path, edited, 0600); err != nil {
		t.Fatal(err)
	}
	if err := ensureConfig(path); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, edited) {
		t.Fatal("config changes were lost", err)
	}
}

func TestStickerConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct {
		files       string
		count, size int64
	}{
		{`{}`, 100, 1 << 20},
		{`{"stickers":{"maxCount":12}}`, 12, 1 << 20},
		{`{"stickers":{"maxBytes":"512KB"}}`, 100, 512 << 10},
		{`{"stickers":{"maxCount":0}}`, 0, 0},
		{`{"stickers":{"keepDays":-1}}`, 0, 0},
		{`{"stickers":{"maxBytes":"2MB"}}`, 0, 0},
	} {
		if err := os.WriteFile(path, []byte(`{"files":`+tc.files+`}`), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := readConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.Files.ValidateTransfers(); (err == nil) != (tc.count > 0) {
			t.Fatal(tc.files, err)
		}
		got := cfg.Files.Stickers
		if tc.count > 0 && (got.MaxCount != tc.count || int64(got.MaxBytes) != tc.size || got.KeepDays != 30 || cfg.Files.Paths.Sticker != "stickers") {
			t.Fatal(tc.files, got, cfg.Files.Paths.Sticker)
		}
	}
}

func TestRetentionConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{`{}`, true},
		{`{"retention":{"keepDays":30,"checkMissing":true}}`, true},
		{`{"retention":{"keepDays":-1}}`, false},
		{`{"retention":{"keepDays":999999}}`, false},
		{`{"retention":{"batchSize":0}}`, false},
		{`{"retention":{"batchSize":1001}}`, false},
		{`{"retention":{"runAt":"24:00"}}`, false},
		{`{"retention":{"runAt":"3:00"}}`, false},
	} {
		if err := os.WriteFile(path, []byte(`{"files":`+tc.raw+`}`), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := readConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := cfg.Files.ValidateTransfers(); (err == nil) != tc.valid {
			t.Fatal(tc.raw, err)
		}
		if tc.valid {
			got := cfg.Files.Retention
			if got.RunAt != "03:00" || got.BatchSize != 100 || got.CheckMissing != (tc.raw != "{}") ||
				tc.raw == "{}" && got.KeepDays != 0 || tc.raw != "{}" && got.KeepDays != 30 {
				t.Fatal(tc.raw, got)
			}
		}
	}
}

func TestThumbnailDefaultsAndOverrides(t *testing.T) {
	template, err := readConfig("config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	defaults := template.Files.Thumbnails
	if defaults.FFmpegPath != "" || !defaults.Enabled || defaults.MaxEdge == 0 {
		t.Fatal("local generation should require explicit configuration", defaults)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	for _, test := range []struct {
		json    string
		enabled bool
		path    string
	}{
		{`{"files":{}}`, true, ""},
		{`{"files":{"thumbnails":{"enabled":false}}}`, false, ""},
		{`{"files":{"thumbnails":{"ffmpegPath":"/opt/bin/ffmpeg"}}}`, true, "/opt/bin/ffmpeg"},
	} {
		if err := os.WriteFile(path, []byte(test.json), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := readConfig(path)
		want := defaults
		want.Enabled, want.FFmpegPath = test.enabled, test.path
		if err != nil || got.Files.Thumbnails != want {
			t.Fatal(test.json, got.Files.Thumbnails, err)
		}
	}
}

func TestPathDefaultsAndOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, raw := range []string{`{"files":{}}`, `{"files":{"paths":{"image":"图片/{date}/{conversationId}"}}}`} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := readConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		p := cfg.Files.Paths
		want := "images/{year}/{month}/{day}"
		if strings.Contains(raw, "图片") {
			want = "图片/{date}/{conversationId}"
		}
		if p.TimeZone != "Asia/Shanghai" || p.Avatar != "avatars" || p.GroupAvatar != "group-avatars/{conversationId}" || p.Video != "videos/{year}/{month}/{day}" || p.File != "files" || p.Image != want {
			t.Fatal(p)
		}
	}
}

func TestAvatarDefaultsAndOverrides(t *testing.T) {
	base, err := readConfig("config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{ // 注释
 "files":{"avatars":{"maxBytes":"2MB"},"backends":{"disk":{"directory":"https://example.org//a"}}}
} // 注释`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := readConfig(path)
	want := base.Files.Avatars
	want.MaxBytes = 2 << 20
	if err != nil || cfg.Files.Avatars != want || cfg.Files.Backends["disk"].Directory != "https://example.org//a" || want.MaxBytes == 0 || want.MaxConcurrent == 0 {
		t.Fatal(cfg.Files.Avatars, err)
	}
}

func TestConfigPrecedence(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "custom.json")
	file := "\ufeff" + `{"addr":"127.0.0.1:9100","dataDir":"db","registration":"closed","invite":{"uses":8,"ttl":"6h"}}`
	if err := os.WriteFile(path, []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(addr, mode, data string, uses int64, ttl time.Duration, args ...string) {
		t.Helper()
		cfg, err := readConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		flags := flag.NewFlagSet("test", flag.ContinueOnError)
		for _, name := range []string{"addr", "data", "registration", "ttl", "uses"} {
			flags.String(name, "", "")
		}
		if err := flags.Parse(args); err != nil {
			t.Fatal(err)
		}
		if err := cfg.Resolve(flags); err != nil {
			t.Fatal(err)
		}
		if cfg.Addr != addr || cfg.Registration != mode || cfg.DataDir != data || cfg.Invite.Uses != uses || cfg.InviteTTL != ttl {
			t.Fatalf("unexpected effective settings: %+v", cfg)
		}
	}
	check("127.0.0.1:9100", "closed", filepath.Join(dir, "db"), 8, 6*time.Hour)
	t.Setenv("TR_CHAT_ADDR", "127.0.0.1:9200")
	t.Setenv("TR_CHAT_REGISTRATION", "open")
	t.Setenv("TR_CHAT_DATA", "env")
	t.Setenv("TR_CHAT_INVITE_USES", "9")
	t.Setenv("TR_CHAT_INVITE_TTL", "4h")
	check("127.0.0.1:9200", "open", "env", 9, 4*time.Hour)
	check("127.0.0.1:9300", "invite", "cli", 3, 30*time.Minute,
		"-addr", "127.0.0.1:9300", "-registration", "invite", "-data", "cli", "-uses", "3", "-ttl", "30m")
}

func TestConfigForManagementCommands(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "chat.json")
	file := `{"addr":"127.0.0.1:9900","dataDir":"local","registration":"invite","invite":{"uses":5,"ttl":"2h"}}`
	if err := os.WriteFile(path, []byte(file), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TR_CHAT_CONFIG", filepath.Join(dir, "missing.json"))
	var out bytes.Buffer
	if err := runWithOutput(t.Context(), []string{"invite-create", "-config", path}, &out); err != nil || !strings.Contains(out.String(), "USES=5") {
		t.Fatal("failed to use explicit config", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "local", "chat.db")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TR_CHAT_CONFIG", path)
	t.Chdir(t.TempDir())
	out.Reset()
	if err := runWithOutput(t.Context(), []string{"invite-list"}, &out); err != nil || !strings.Contains(out.String(), "0/5") {
		t.Fatal("failed to find invitation from another working directory", err)
	}
}

func TestMalformedOfficeConfigDiagnostics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct{ input, want string }{
		{"\ufeff" + `{"files":{"backends":{
  "disk":{"type":"local","directory":"附件"}
  "office":{"type":"sharepoint","clientSecret":"test-secret"}
}}}`, "第 3 行第 3 列"},
		{`{"files":{"office":{"clientSecret":"test-secret"}}}`, "files.backends"},
		{`{"files":{"backends":{"office":{"clientSecret":"test-secret"`, "第 1 行"},
	} {
		if err := os.WriteFile(path, []byte(tc.input), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := readConfig(path)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "test-secret") {
			t.Fatal("expected a safe, actionable configuration error")
		}
	}
}

func TestInvalidConfigFailsBeforeOpeningDB(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "missing.json")
	runCommand := func() error {
		return runWithOutput(t.Context(), []string{"invite-list", "-config", path}, io.Discard)
	}
	if runCommand() == nil {
		t.Fatal("explicit config path should be required")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("created a missing explicit config")
	}
	for _, edit := range [][2]string{
		{"0.0.0.0:8080", "0.0.0.0:65536"}, {"0.0.0.0:8080", "0.0.0.0:invalid"}, {`"data"`, `""`}, {`"invite"`, `"unknown"`},
		{`"uses": 1`, `"uses": 0`}, {"168h", "0s"}, {"dataDir", "dataDirTypo"}, {"}", "} {}"},
		{"Asia/Shanghai", "Invalid/Zone"}, {"group-avatars/{conversationId}", "../avatars"},
		{"images/{year}", "images/{unknown}"},
		{`"resumeTTL": "24h"`, `"resumeTTL": "0s"`},
		{`"type": "local"`, `"type": "local", "upload": {"mode":"direct"}`},
		{`"type": "local"`, `"type": "local", "download": {"mode":"unknown"}`},
	} {
		data := strings.Replace(string(configTemplate), edit[0], edit[1], 1)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := runCommand(); err == nil {
			t.Errorf("accepted invalid config change %v", edit)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "data")); !os.IsNotExist(err) {
		t.Fatal("invalid configuration created a data directory")
	}
}
