# TR Chat Light

基于 Go 和 SQLite 的单机聊天服务端，提供 HTTP API 和 WebSocket 推送。支持私聊、群聊、消息同步和文件传输。附件可存入本地磁盘或 SharePoint Online。

## 快速开始

[下载发行包](https://github.com/TimeRunis/tr-chat/releases/latest)，解压到可写目录。在程序所在目录创建邀请码并启动服务。发行包无需安装 Go 或 SQLite。

**Windows PowerShell**

```powershell
.\tr-chat.exe invite-create
.\tr-chat.exe serve
```

**Linux**

```sh
./tr-chat invite-create
./tr-chat serve
```

首次运行会在程序旁创建 `config.json` 和数据目录。默认采用邀请码注册，`CODE=` 后的原码可在 7 天内使用一次。

默认监听 `0.0.0.0:8080`。[健康检查](http://127.0.0.1:8080/healthz) 返回 `data.status=ok` 表示服务和数据库可用。对外部署请配置 HTTPS 和 WSS。

## 从源码构建

安装 Go 1.27，在仓库根目录运行对应命令，然后在 `server/bin` 下按上述步骤启动。

| 平台 | 构建命令 |
| --- | --- |
| Windows | `go -C server build -o bin/tr-chat.exe ./cmd/tr-chat` |
| Linux | `go -C server build -o bin/tr-chat ./cmd/tr-chat` |

## 使用指南

- [服务端配置与接口](server/README.md)
- [注册与邀请码](server/REGISTRATION.md)
- [附件、头像与 SharePoint 存储](server/FILES.md)
