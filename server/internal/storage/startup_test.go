package storage

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSharePointStartupCheck(t *testing.T) {
	const okToken = `{"access_token":"test-token-private","expires_in":3600}`
	const okFolder = `{"id":"test-item-private","folder":{}}`
	for _, tc := range []struct {
		name, folder string
		authStatus   int
		authBody     string
		status       int
		body, want   string
	}{
		{"root", "", 200, okToken, 200, okFolder, "目标目录可读，未测试写入"},
		{"folder", "target-private", 200, okToken, 200, okFolder, "目标目录可读，未测试写入"},
		{"bad secret", "", 401, `{"error_codes":[7000215],"error_description":"test-secret-private"}`, 0, "", "AADSTS7000215"},
		{"expired", "", 401, `{"error_codes":[7000222]}`, 0, "", "机密已过期"},
		{"unavailable", "", 503, "test-response-private", 0, "", "暂时不可用"},
		{"denied", "", 200, okToken, 403, "test-response-private", "HTTP 403"},
		{"missing", "target-private", 200, okToken, 404, "", "HTTP 404"},
		{"file", "target-private", 200, okToken, 200, `{"id":"test-item-private","file":{}}`, "目标不是文件夹"},
		{"invalid response", "", 200, okToken, 200, "test-response-private", "无法解析"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, err := newGraph(Backend{Tenant: "tenant-private", Client: "client-private", Secret: "test-secret-private", Drive: "drive-private", Folder: tc.folder})
			if err != nil {
				t.Fatal(err)
			}
			var requests int
			g.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				requests++
				if _, ok := r.Context().Deadline(); !ok {
					t.Fatal("unbounded probe")
				}
				if requests == 1 {
					if r.Method != "POST" || r.URL.Host != "login.microsoftonline.com" || r.FormValue("client_secret") != "test-secret-private" {
						t.Fatal("unexpected authentication request")
					}
					return reply(tc.authStatus, tc.authBody), nil
				}
				wantPath := "/v1.0/drives/drive-private/root"
				if tc.folder != "" {
					wantPath = "/v1.0/drives/drive-private/items/" + tc.folder
				}
				if r.Method != "GET" || r.URL.Host != "graph.microsoft.com" || r.URL.Path != wantPath ||
					r.URL.Query().Get("$select") != "id,folder" || r.Header.Get("Authorization") != "Bearer test-token-private" {
					t.Fatal("expected read-only folder metadata lookup")
				}
				return reply(tc.status, tc.body), nil
			})
			target := Target{ID: "id-private", Name: "office", Kind: "sharepoint", Driver: g}
			stores := Stores{Default: target, Targets: map[string]Target{target.ID: target}, Timeout: time.Minute}
			var buf bytes.Buffer
			stores.CheckStartup(t.Context(), slog.New(slog.NewTextHandler(&buf, nil)))
			logs := buf.String()
			if strings.Contains(logs, "private") {
				t.Fatal("log includes private material")
			}
			if !strings.Contains(logs, tc.want) || !strings.Contains(logs, "default=true") || !strings.Contains(logs, "backend=office") {
				t.Fatal(logs)
			}
			if tc.authStatus != 200 && requests != 1 || tc.authStatus == 200 && requests != 2 {
				t.Fatal(requests)
			}
			if tc.body != okFolder && (!strings.Contains(logs, "level=WARN") || strings.Contains(logs, "连接成功")) {
				t.Fatal(logs)
			}
		})
	}
}

func TestSharePointGraph401Diagnostics(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"no roles", `{"error":{"code":"AccessDenied","message":"Either scp or roles claim need to be present in the token. private"}}`, "令牌缺少权限声明"},
		{"audience", `{"error":{"code":"InvalidAuthenticationToken","message":"Access token validation failure. Invalid audience private"}}`, "目标资源不匹配"},
		{"expired", `{"error":{"code":"InvalidAuthenticationToken","message":"Access token has expired. private"}}`, "访问令牌已过期"},
		{"AccessDenied", `{"error":{"code":"accessDenied","message":"private"}}`, "目标站点授权"},
		{"unknown", `{"error":{"code":"private","message":"private"}}`, "应用程序权限"},
		{"not json", "private", "应用程序权限"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth, reads := 0, 0
			g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "login.microsoftonline.com":
					auth++
					return reply(200, `{"access_token":"mock","expires_in":3600}`), nil
				case "graph.microsoft.com":
					reads++
					return reply(401, tc.body), nil
				default:
					t.Fatal("unexpected host")
					return nil, nil
				}
			})
			err := g.checkFolder(t.Context())
			if auth != 2 || reads != 2 || err == nil {
				t.Fatal("expected one token refresh and a final error", auth, reads)
			}
			if !strings.Contains(err.Error(), "HTTP 401") || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") {
				t.Fatal("incorrect or unfiltered diagnostics")
			}
		})
	}
}

func TestStartupCheckWithLocalDefault(t *testing.T) {
	disk := Target{ID: "disk-id", Name: "disk", Kind: "local", Driver: local{t.TempDir()}}
	s := Stores{Default: disk, Targets: map[string]Target{disk.ID: disk}, Timeout: 20 * time.Millisecond}
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	s.CheckStartup(t.Context(), logger)
	if !strings.Contains(buf.String(), "backend=disk type=local") || !strings.Contains(buf.String(), "未启用 SharePoint") {
		t.Fatal(buf.String())
	}
	g := mockGraph(t, func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	s.Targets["secondary"] = Target{ID: "secondary", Name: "archive", Kind: "sharepoint", Driver: g}
	buf.Reset()
	s.CheckStartup(t.Context(), logger)
	if !strings.Contains(buf.String(), "backend=archive default=false") || !strings.Contains(buf.String(), "检查超时") || s.Default != disk {
		t.Fatal(buf.String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	buf.Reset()
	s.CheckStartup(ctx, logger)
	if strings.Contains(buf.String(), "level=WARN") {
		t.Fatal("shutdown reported as connection failure")
	}
}

func TestIncompleteSharePointIsIsolated(t *testing.T) {
	cfg := Config{
		MaxBytes: 1024, UserQuotaBytes: 2048, MaxTransfers: 1, ReadyTTL: "1h", Timeout: "1m",
		Paths: pathSettings(), Avatars: AvatarConfig{MaxBytes: 1024, MaxPixels: 1000, MaxEdge: 16, MaxConcurrent: 1},
		Backends: map[string]Backend{
			"disk":   {Type: "local", Directory: "disk"},
			"office": {Type: "sharepoint", Tenant: "tenant-private", Client: "client-private", Secret: "secret-private"},
		},
	}
	for _, active := range []string{"disk", "office"} {
		cfg.Default = active
		s, err := New(cfg, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if s.Default.Name != active || (s.Default.Driver == nil) != (active == "office") {
			t.Fatal("unexpected upload destination")
		}
		var buf bytes.Buffer
		s.CheckStartup(t.Context(), slog.New(slog.NewTextHandler(&buf, nil)))
		logs := buf.String()
		if strings.Contains(logs, "private") || strings.Contains(logs, "正在检查") || strings.Contains(logs, "未启用 SharePoint") {
			t.Fatal("invalid or sensitive diagnostics")
		}
		if !strings.Contains(logs, "backend=office") || !strings.Contains(logs, "缺少 driveId") ||
			strings.Contains(logs, "上传已暂停") != (active == "office") {
			t.Fatal(logs)
		}
	}
	cfg.Default = "typo"
	if _, err := New(cfg, t.TempDir()); err == nil {
		t.Fatal("undefined default accepted")
	}
}
