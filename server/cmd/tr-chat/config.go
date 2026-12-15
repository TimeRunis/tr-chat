package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/TimeRunis/tr-chat/server/internal/chat"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
)

//go:embed config.example.json
var configTemplate []byte

type config struct {
	Files        storage.Config `json:"files"`
	Addr         string         `json:"addr"`
	DataDir      string         `json:"dataDir"`
	Registration string         `json:"registration"`
	Invite       struct {
		Uses int64  `json:"uses"`
		TTL  string `json:"ttl"`
	} `json:"invite"`
	inviteTTL time.Duration
}

// Only bootstrap the file beside the executable. An explicit path must exist.
func configPath(path string) (string, error) {
	if path != "" {
		return filepath.Abs(path)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	path = filepath.Join(filepath.Dir(exe), "config.json")
	return path, ensureConfig(path)
}

func ensureConfig(path string) error {
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = file.Write(configTemplate)
	return errors.Join(err, file.Close())
}

func readConfig(path string) (config, error) {
	var cfg config
	// Existing installations inherit directory templates and image limits.
	// Local generation still requires an explicit ffmpegPath.
	var defaults config
	if err := json.Unmarshal(configTemplate, &defaults); err != nil {
		return cfg, err
	}
	cfg.Files.Thumbnails = defaults.Files.Thumbnails
	cfg.Files.Avatars = defaults.Files.Avatars
	cfg.Files.Paths = defaults.Files.Paths
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	// Windows editors may produce a UTF-8 BOM.
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("配置文件 %s 无法解析: %w", path, err)
	}
	if dec.Decode(new(any)) != io.EOF {
		return cfg, fmt.Errorf("配置文件 %s 只能包含一个 JSON 对象", path)
	}
	if strings.TrimSpace(cfg.DataDir) != "" && !filepath.IsAbs(cfg.DataDir) {
		cfg.DataDir = filepath.Join(filepath.Dir(path), cfg.DataDir)
	}
	return cfg, nil
}

// File paths in flags and environment variables keep their working-directory
// semantics. A dataDir from the JSON file is relative to that file instead.
func (cfg *config) resolve(flags *flag.FlagSet) error {
	cfg.DataDir = setting("TR_CHAT_DATA", cfg.DataDir)
	cfg.Addr = setting("TR_CHAT_ADDR", cfg.Addr)
	cfg.Registration = setting("TR_CHAT_REGISTRATION", cfg.Registration)
	cfg.Invite.TTL = setting("TR_CHAT_INVITE_TTL", cfg.Invite.TTL)
	uses := os.Getenv("TR_CHAT_INVITE_USES")
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "data":
			cfg.DataDir = f.Value.String()
		case "addr":
			cfg.Addr = f.Value.String()
		case "registration":
			cfg.Registration = f.Value.String()
		case "uses":
			uses = f.Value.String()
		case "ttl":
			cfg.Invite.TTL = f.Value.String()
		}
	})
	if !chat.RegistrationMode(cfg.Registration).Valid() {
		return errors.New("registration 注册模式仅支持 open、invite、closed")
	}
	_, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return fmt.Errorf("addr 监听地址格式错误: %w", err)
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return errors.New("addr 端口必须在 0 到 65535 之间")
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		return errors.New("dataDir 不能为空")
	}
	if uses != "" {
		cfg.Invite.Uses, err = strconv.ParseInt(uses, 10, 64)
		if err != nil {
			return errors.New("invite.uses 必须为正整数")
		}
	}
	if cfg.Invite.Uses < 1 {
		return errors.New("invite.uses 必须为正整数")
	}
	cfg.inviteTTL, err = time.ParseDuration(cfg.Invite.TTL)
	if err != nil || cfg.inviteTTL < time.Second {
		return errors.New("invite.ttl 必须是至少 1 秒的时长")
	}
	return cfg.Files.Paths.Validate()
}
