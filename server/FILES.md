# 图片、视频、普通文件与 SharePoint Online

[返回服务端说明](README.md) · [配置模板](cmd/tr-chat/config.example.json)

## 1. 配置存储

首次启动采用本地磁盘。可执行文件旁的 `config.json` 中，`files` 管理传输和存储。调整参数后重启服务。

| 字段 | 模板值 | 含义 |
| --- | --- | --- |
| default | disk | 新文件使用的后端名称，对应 backends 中的一项 |
| maxBytes | 26214400 | 每个文件最多 25 MiB，空文件无效 |
| userQuotaBytes | 1073741824 | 每人 1 GiB，计算未清理和已发送的附件。不能小于单文件上限 |
| maxTransfers | 4 | 单实例上传、下载与清理共享的并发上限 |
| timeout | 10m | 单次传输超时，1 秒至 24 小时 |
| readyTTL | 24h | 上传后可发送的时间。已发送的附件不受这个期限约束 |
| backends.disk.directory | attachments | 相对路径从数据目录计算。默认存入 `bin/data/attachments`，也可指定绝对路径 |

部署时让代理请求体上限至少比单文件上限多 128 KiB，并为系统临时目录预留并发上传空间。表单文件超过内存缓冲后暂存到系统临时目录，服务端分段计算 SHA-256。保存过程中不占用 SQLite 写事务。对象名由服务器生成，原始文件名仅用于展示和下载。

切换默认位置时保留原来的后端名称和配置。历史文件按原配置读取，修改目录、租户、文档库或目标文件夹时请新增一个后端名称。切换不会搬迁已有文件。凭证可独立轮换。后端不可用时返回错误，不会自动把相同文件写入另一处。

## 2. 启用 SharePoint Online

本版使用 Microsoft 365 公有云的 Microsoft Graph v1.0 和 Microsoft Entra 应用身份。用户通过自己的聊天账号上传和下载。尚未接入本地部署的 SharePoint Server。

1. 在 Entra 注册单租户应用，记录租户 ID 和客户端 ID。为专用站点配置 Microsoft Graph 应用权限 `Sites.Selected`，由管理员同意，并对该应用单独授予目标站点 `write` 权限。只完成管理员同意仍无法访问站点。建议专用文档库仅允许应用和受信管理员访问。
2. 使用有权限的管理工具通过 `GET /sites/{hostname}:/sites/{siteName}` 找到站点，`GET /sites/{siteId}/drives` 选择文档库并获取 `driveId`。若要使用已有文件夹，通过 `GET /drives/{driveId}/root:/{folderPath}` 获取其 `id`。省略 `folderId` 时使用文档库根目录。
3. 创建应用密钥，将密钥值交给运行服务的环境。`clientSecretEnv` 填写环境变量名称。不要把密钥值写入配置、命令历史或代码仓库。
4. 在 `config.json` 的 `files.backends` 中保留 `disk` 并增加 `office`，将 `files.default` 改为 `office`。下面是替换整个 `files` 字段的示例。

```json
{
  "default": "office",
  "maxBytes": 26214400,
  "userQuotaBytes": 1073741824,
  "maxTransfers": 4,
  "timeout": "10m",
  "readyTTL": "24h",
  "backends": {
    "disk": { "type": "local", "directory": "attachments" },
    "office": {
      "type": "sharepoint",
      "tenantId": "<租户 ID>",
      "clientId": "<应用客户端 ID>",
      "clientSecretEnv": "TR_CHAT_SP_SECRET",
      "driveId": "<文档库 ID>",
      "folderId": "<可选的文件夹 ID>"
    }
  }
}
```

在 `server` 目录使用 PowerShell 7 做临时联调。长期部署请由服务管理器注入环境变量。

```powershell
$env:TR_CHAT_SP_SECRET = Read-Host 'SharePoint 应用密钥值' -MaskInput
try {
    .\bin\tr-chat.exe serve
} finally {
    Remove-Item -LiteralPath Env:TR_CHAT_SP_SECRET
}
```

首次上传时获取服务端访问令牌。最多 10 MiB 使用简单上传，超过后使用上传会话，按 10 MiB 顺序分片并检查下一段起点。429 和 503 有限重试，若要求等待超过 30 秒则结束本次请求。失败时尝试取消分片会话。当前没有跨进程断点续传。下载由服务端跟随一次 HTTPS 临时跳转并转发内容，Graph 授权头仅发给 Graph。

首次接入请在专用测试库分别验证小文件和超过 10 MiB 的文件，确认下载与原文件一致。再切回 `disk`，保留 `office` 配置，检查旧附件仍能下载。`/healthz` 只检查服务和数据库。存储不可用时先核对环境变量、管理员同意、站点授权、文档库及文件夹 ID、容量和保留策略。

## 3. 上传、发送与下载

所有接口均须登录。原生客户端使用 `Authorization: Bearer …`。浏览器使用同源 HTTPS Cookie，写请求另带 `X-CSRF-Token`。下表路径均相对 `/api/v1`。

| 步骤 | 方法和路径 | 参数与响应 |
| --- | --- | --- |
| 上传 | POST `/conversations/{id}/files` | multipart/form-data，包含一个 `file`、本次加入的 `membershipId` 和新 UUID `clientUploadId` |
| 查询上传 | GET `/conversations/{id}/uploads/{clientUploadId}?membershipId=...` | 仅限原上传人和本次加入身份。返回原上传记录 |
| 发送 | POST `/conversations/{id}/messages` | JSON 提交本人的 `membershipId`、新 UUID `clientMessageId`、`type` 为 `file` 和字符串 `fileId` |
| 下载 | GET `/files/{fileId}/content` | 仅有权查看绑定消息的当前成员可读。成功返回原始字节、类型、长度和附件下载文件名 |

上传成功的 `data` 示例

```json
{
  "fileId": "42",
  "name": "海边.mp4",
  "size": "2035214",
  "mediaType": "video/mp4",
  "state": "ready",
  "expiresAt": "2026-12-15T11:00:00Z"
}
```

发送消息的请求体示例

```json
{
  "membershipId": "9fcb93fa-6e25-4dfc-8b3a-92ea9c0bf772",
  "clientMessageId": "abc7b020-d12d-444a-9701-5d5b7c0cfbcc",
  "type": "file",
  "fileId": "42"
}
```

上传成功后文件为 `ready`，仅可由本人在该会话绑定一次。发送事务把状态改为 `bound`。此时其他有权读取消息的成员才能下载。退群、群解散及重新加入后访问旧附件均会被拒绝。文件 ID 和字节数在 JSON 中均为字符串。

### Flutter 和 Vue 3 展示

发送响应、`message.created` 事件、会话最后一条消息和历史消息都使用 `type: "file"`。`file` 只含 `fileId`、`name`、`size`、`mediaType`。文本消息的 `file` 为 null。图片和视频均保留原始文件，服务端按开头字节识别媒体类型。客户端可以在授权下载后对支持的 `image/*` 生成预览，对支持的 `video/*` 用本地播放器播放，其他内容显示普通文件卡片。未知类型或无法解码时回退为文件下载。当前不生成缩略图、不转码，不提供 HTTP Range 视频拖动播放。下载时不要将会话令牌放进 URL。

### 重试和故障

- 上传无响应时先用原编号查询。`uploading` 返回 HTTP 202，按 `Retry-After` 再查。`ready` 使用返回的文件编号发送。`bound` 表示已发送，使用原消息请求编号核对消息。`deleting` 或 `deleted` 需要生成新的上传编号。未找到时先核对会话和加入 ID。
- 同一上传编号重传相同内容会返回已有记录。更改文件名、内容或所属会话会触发 409 / IDEMPOTENCY_CONFLICT。更换文件需要新的上传编号。相同消息重试使用相同的消息编号。
- 每分钟尝试清理一批最多 32 个未绑定且超期的文件、失败上传或中断的清理任务。已绑定文件不会自动删除。SharePoint 的回收站和保留政策仍然适用。
- 上传失败检查 413 / FILE_TOO_LARGE、413 / FILE_QUOTA、409 / FILE_STATE_CONFLICT、503 / STORAGE_UNAVAILABLE 或 503 / SERVICE_BUSY。未同意邀请、已退出或加入身份失效时重新获取会话列表。不可见附件返回 404。

参考 [站点选定权限](https://learn.microsoft.com/en-us/graph/permissions-selected-overview)、[应用身份认证](https://learn.microsoft.com/en-us/graph/auth-v2-service)、[简单上传](https://learn.microsoft.com/en-us/graph/api/driveitem-put-content?view=graph-rest-1.0)、[分片上传](https://learn.microsoft.com/en-us/graph/api/driveitem-createuploadsession?view=graph-rest-1.0) 和 [下载](https://learn.microsoft.com/en-us/graph/api/driveitem-get-content?view=graph-rest-1.0)。
