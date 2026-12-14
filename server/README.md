# TR Chat Light

Go 1.27 单机聊天服务。当前支持本机创建账号、设备登录、双人文本会话、WebSocket 推送、已读进度、历史分页与断线补拉。群聊和文件传输仍在规划中。

## 本地运行

在项目的 `server` 目录执行以下 PowerShell 命令。两次创建账号时分别输入至少 8 个字符的密码。没有默认账号。

```powershell
go build -o bin/tr-chat.exe ./cmd/tr-chat
.\bin\tr-chat.exe add-user -account alice -name Alice
.\bin\tr-chat.exe add-user -account bob -name Bob
.\bin\tr-chat.exe serve
```

另开终端运行 `Invoke-RestMethod http://127.0.0.1:8080/healthz` 检查服务。按 Ctrl+C 停止。Linux 可直接使用 `go build -o bin/tr-chat ./cmd/tr-chat` 构建并运行同名子命令。

| 参数 | 环境变量 | 默认值 |
| --- | --- | --- |
| serve 的 `-addr` | TR_CHAT_ADDR | 127.0.0.1:8080 |
| serve 和 add-user 的 `-data` | TR_CHAT_DATA | 当前工作目录下的 data |

命令行参数优先。两个命令应使用同一数据目录。初次运行会创建 SQLite 数据库并应用内嵌迁移。每份数据只允许一个服务进程。备份时先停止服务，再复制整个数据目录。

## 客户端联调

本机开发可用 HTTP 和 WS。对外使用同域 HTTPS 和 WSS 反向代理，保留 Host 并转发 WebSocket 升级。服务自身不终止 TLS。JSON 请求设置 Content-Type 为 application/json。成功响应含 data 和 requestId，失败响应含 code、message 和 requestId。

1. POST `/api/v1/session` 提交 account、password 和 deviceName。原生端把返回的 token 放入后续 HTTP 请求和 WebSocket 握手的 Authorization Bearer 头。凭证有效期为 7 天。
2. 浏览器从同源 HTTPS 页面登录，使用 Secure、HttpOnly 会话 Cookie。登录或 GET `/api/v1/session` 返回的 csrfToken 需通过 X-CSRF-Token 头附在后续写请求中。DELETE 同一地址退出并断开该设备的连接。
3. 连到 `/ws/v1`，收到 session.ready 后核对会话。服务器推送 message.created 与 read.updated。上行消息统一走 HTTP。
4. GET `/api/v1/users?account=bob` 查找对方。POST `/api/v1/conversations` 提交 kind 为 direct、peerId 和 clientRequestId。保存返回的 conversationId 和本人的 membershipId。
5. POST `/api/v1/conversations/{id}/messages` 提交 membershipId、clientMessageId、type 为 text 和 text。正文最多 16 KiB。客户端请求编号采用小写标准 UUID，同一条消息重试沿用原编号。
6. GET 同一地址取最新页。用 beforeSeq 向前翻页或 afterSeq 向后补齐。两种参数均不含边界，互斥。默认 30 条，上限 100 条。
7. GET `/api/v1/conversations` 查看会话摘要，GET `/api/v1/sync/conversations` 核对进度。PUT `/api/v1/conversations/{id}/read` 提交 membershipId 和 readSeq。ID、序号和未读数在 JSON 中均为字符串。

## 开发与检查

- `cmd/tr-chat` 负责命令行、启动和退出。业务模块位于 `internal/chat`，网络入口位于 `internal/httpapi`。
- 数据层位于 `internal/store`。写入按完整事务串行排队，读取使用独立连接池。迁移文件按三位数字前缀连续递增。修改迁移或查询后用 sqlc 1.31.1 执行 `sqlc generate`，同时提交生成的 `query/`。日常构建无需安装 sqlc。
- `go test ./...` 使用临时数据目录和本机随机端口验证持久化、会话、并发重试与实时通知。另运行 `go vet ./...` 和 `go mod verify`。
- 当前分发器按单实例设计。离线设备和慢连接应通过持久化历史找回消息，推送可能重复。生产上线前仍需完成容量验证、限流与过期记录清理。
