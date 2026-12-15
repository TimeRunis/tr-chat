package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// CheckStartup runs once in an app worker. A failed probe never changes the upload target.
func (s *Stores) CheckStartup(ctx context.Context, log *slog.Logger) {
	log.Info("新上传文件和头像的默认存储", "backend", s.Default.Name, "type", s.Default.Kind)
	checked := false
	check := func(target Target) {
		if target.configErr != nil {
			checked = true
			isDefault := target.ID == s.Default.ID
			msg := "SharePoint 配置有误，已停用该存储，请修正配置后重启"
			if isDefault {
				msg = "默认 SharePoint 配置有误，文件和头像上传已暂停，请修正配置后重启"
			}
			log.Warn(msg, "backend", target.Name, "default", isDefault, "error", target.configErr)
			return
		}
		g, ok := target.Driver.(*graph)
		if !ok || ctx.Err() != nil {
			return
		}
		checked = true
		destination := "文档库根目录"
		if g.cfg.Folder != "" {
			destination = "指定文件夹"
		}
		logger := log.With("backend", target.Name, "default", target.ID == s.Default.ID, "target", destination)
		timeout := min(s.Timeout, 10*time.Second)
		probe, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		logger.Info("正在检查 SharePoint 连接", "timeout", timeout)
		start := time.Now()
		err := g.checkFolder(probe)
		if ctx.Err() != nil {
			return
		}
		logger = logger.With("elapsed", time.Since(start).Round(time.Millisecond))
		switch {
		case errors.Is(probe.Err(), context.DeadlineExceeded):
			logger.Warn("SharePoint 连接检查超时，请检查网络和代理")
		case err != nil:
			logger.Warn("SharePoint 连接检查失败", "error", err)
		default:
			logger.Info("SharePoint 连接成功，目标目录可读，未测试写入")
		}
	}

	check(s.Default)
	for _, t := range s.Targets {
		if t.ID != s.Default.ID {
			check(t)
		}
	}
	if !checked && ctx.Err() == nil {
		log.Info("当前配置未启用 SharePoint")
	}
}

// Check the actual upload destination without creating any folders or test files.
func (g *graph) checkFolder(ctx context.Context) error {
	res, err := g.request(ctx, http.MethodGet, g.folder+"?$select=id,folder", true, nil, 0, 0, 0)
	if err != nil {
		return err
	}
	if res.StatusCode == http.StatusOK {
		_, err := g.folderResult(res)
		return err
	}
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized:
		return errors.New("Microsoft Graph 未接受访问令牌 (HTTP 401)，请核对应用授权")
	case http.StatusForbidden:
		return errors.New("无权读取目标目录 (HTTP 403)，请核对 Graph 应用权限、管理员同意和目标站点授权")
	case http.StatusBadRequest, http.StatusNotFound:
		return fmt.Errorf("无法定位目标目录 (HTTP %d)，请核对 driveId、folderId 和站点访问权限", res.StatusCode)
	default:
		return fmt.Errorf("读取 SharePoint 目标目录失败 (HTTP %d)", res.StatusCode)
	}
}
