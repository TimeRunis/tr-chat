package storage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// CheckStartup runs once in an app worker. A failed probe never changes the upload target.
func (s *Stores) CheckStartup(ctx context.Context, log *slog.Logger) {
	log.Info("新上传文件和头像的默认存储", "backend", s.Default.Name, "type", s.Default.Kind, "upload", s.Default.Upload.Mode, "download", s.Default.Download.Mode)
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
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return graphPermissionError(res)
	case http.StatusBadRequest, http.StatusNotFound:
		return fmt.Errorf("无法定位目标目录 (HTTP %d)，请核对 driveId、folderId 和站点访问权限", res.StatusCode)
	default:
		return fmt.Errorf("读取 SharePoint 目标目录失败 (HTTP %d)", res.StatusCode)
	}
}

// Translate known Graph responses locally. Do not log arbitrary error text,
// authentication headers, tenant identifiers or tokens.
func graphPermissionError(res *http.Response) error {
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	var code, message string
	if decodeResponse(res, &payload) == nil {
		switch payload.Error.Code {
		case "InvalidAuthenticationToken", "accessDenied", "unauthenticated", "Authorization_RequestDenied", "insufficient_claims":
			code = ", " + payload.Error.Code
		}
		message = strings.ToLower(payload.Error.Message)
	}
	hint := "已取得应用令牌，请核对 Microsoft Graph 应用程序权限和管理员同意"
	switch {
	case strings.Contains(message, "either scp or roles"):
		hint = "令牌缺少权限声明，请核对 Microsoft Graph 应用程序权限及管理员同意，仅有委托权限无法用于此服务"
	case strings.Contains(message, "invalid audience"):
		hint = "令牌的目标资源不匹配，请核对 Microsoft Graph 云环境和令牌请求范围"
	case strings.Contains(message, "token expired"), strings.Contains(message, "token is expired"), strings.Contains(message, "token has expired"):
		hint = "访问令牌已过期，请核对服务器时间和令牌刷新状态"
	case payload.Error.Code == "insufficient_claims":
		hint = "请管理员检查租户的条件访问策略"
	case res.StatusCode == http.StatusForbidden || strings.EqualFold(payload.Error.Code, "accessDenied"):
		hint = "无权读取目标目录，请核对 Graph 应用程序权限、管理员同意和目标站点授权"
	}
	return fmt.Errorf("Microsoft Graph 拒绝读取目标目录 (HTTP %d%s)，%s", res.StatusCode, code, hint)
}
