# TR Chat Light

`light` 分支维护 Go + SQLite 单机聊天服务端。客户端通过 HTTP 和 WebSocket 接入，支持私聊、群聊、入群审批、消息同步和附件收发。

## 快速开始

安装 Go 1.27 后，在仓库根目录打开 PowerShell。

```powershell
Set-Location server
go build -o bin/tr-chat.exe ./cmd/tr-chat
.\bin\tr-chat.exe invite-create
.\bin\tr-chat.exe serve
```

首次运行会在程序旁创建 `config.json`。默认监听所有 IPv4 网卡的 8080 端口，启用邀请码注册。仅在可信局域网内直接使用 HTTP。浏览器登录需配置同源 HTTPS。

## 使用指南

- [服务端配置与接口](server/README.md)
- [注册、登录与邀请码](server/REGISTRATION.md)
- [附件、头像与 SharePoint 存储](server/FILES.md)
