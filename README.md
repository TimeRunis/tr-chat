# TR Chat Light

`light` 分支维护 Go + SQLite 单机聊天服务端。客户端通过 HTTP 和 WebSocket 接入，支持私聊、群聊、入群审批、消息同步和附件收发。

## 快速开始

[下载最新发行包](https://github.com/TimeRunis/tr-chat/releases/latest)，选择与系统和处理器架构匹配的文件。解压到可写目录，在程序所在目录打开终端。预编译程序无需安装 Go 或 SQLite。

**Windows PowerShell**

```powershell
.\tr-chat.exe version
.\tr-chat.exe invite-create
.\tr-chat.exe serve
```

**Linux**

```sh
./tr-chat version
./tr-chat invite-create
./tr-chat serve
```

`version` 仅显示程序版本。`invite-create` 首次运行会在程序旁创建 `config.json` 和数据目录，默认生成一个 7 天内可用一次的邀请码。将 `CODE=` 后的原码交给受邀用户。启动后访问 [健康检查](http://127.0.0.1:8080/healthz)，确认 `data.status` 为 `ok`。

默认监听所有 IPv4 网卡的 8080 端口，启用邀请码注册。仅在可信局域网内直接使用 HTTP。浏览器登录需配置同源 HTTPS。

## 从源码构建

安装 Go 1.27 后，在仓库根目录打开 PowerShell。

```powershell
Set-Location server
go build -o bin/tr-chat.exe ./cmd/tr-chat
.\bin\tr-chat.exe invite-create
.\bin\tr-chat.exe serve
```

## 使用指南

- [服务端配置与接口](server/README.md)
- [注册、登录与邀请码](server/REGISTRATION.md)
- [附件、头像与 SharePoint 存储](server/FILES.md)
