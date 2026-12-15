# 图片、视频、普通文件与 SharePoint Online

[返回服务端说明](README.md) · [配置模板](cmd/tr-chat/config.example.json)

## 1. 配置存储

首次启动采用本地磁盘。可执行文件旁的 `config.json` 中，`files` 管理传输和存储。调整参数后重启服务。

| 字段 | 模板值 | 含义 |
| --- | --- | --- |
| default | disk | 新文件使用的后端名称，对应 backends 中的一项 |
| maxBytes | 26214400 | 每个文件最多 25 MiB，空文件无效 |
| userQuotaBytes | 1073741824 | 每人 1 GiB，计算尚未清理的附件和头像，包括正在上传和已发送的文件。不能小于单文件上限 |
| maxTransfers | 4 | 单实例上传、下载、头像、缩略图和清理共享的并发上限 |
| timeout | 10m | 单次传输超时，1 秒至 24 小时 |
| readyTTL | 24h | 上传后可发送的时间。已发送的附件不受这个期限约束 |
| paths | 见下文 | 可选。分别设置个人头像、群头像、图片、视频和普通文件的目录模板及时区 |
| thumbnails | 见下文 | 可选。默认允许获取 SharePoint 原生预览，本地生成需要手动配置 FFmpeg |
| avatars | 见下文 | 可选。控制头像输入大小、像素总量、输出边长及并发 |
| backends.disk.directory | attachments | 相对路径从数据目录计算。默认存入 `bin/data/attachments`，也可指定绝对路径 |

部署时让代理请求体上限至少比单文件上限多 128 KiB，并为系统临时目录预留并发上传空间。表单文件超过内存缓冲后暂存到系统临时目录，服务端分段计算 SHA-256。保存过程中不占用 SQLite 写事务。对象名由服务器生成，原始文件名仅用于展示和下载。

切换默认位置时保留原来的后端名称和配置。历史文件按原配置读取，修改目录、租户、文档库或目标文件夹时请新增一个后端名称。切换不会搬迁已有文件。凭证可独立轮换。后端不可用时返回错误，不会自动把相同文件写入另一处。

### 上传目录模板

在 `config.json` 的 `files` 下添加 `paths`。下面是 `files.paths` 的默认值，可以只填写需要修改的字段。修改后重启服务，设置仅影响新上传。旧对象继续按数据库记录的位置读取和清理，无需移动文件。

```json
{
  "timeZone": "Asia/Shanghai",
  "avatar": "avatars",
  "groupAvatar": "group-avatars/{conversationId}",
  "image": "images/{year}/{month}/{day}",
  "video": "videos/{year}/{month}/{day}",
  "file": "files"
}
```

| 变量 | 含义 | 示例 |
| --- | --- | --- |
| `{year}`、`{month}`、`{day}` | 四位年、两位月、两位日 | `2026`、`12`、`05` |
| `{date}` | 年月日，格式为 YYYY-MM-DD | `2026-12-05` |
| `{hour}`、`{minute}`、`{second}` | 24 小时制时分秒，各两位 | `08`、`03`、`04` |
| `{category}` | 服务端判定的类别 | `avatar`、`groupAvatar`、`image`、`video` 或 `file` |
| `{userId}` | 上传人 ID，群头像取实际操作人的 ID | `18` |
| `{conversationId}` | 会话 ID，群头像取群 ID。个人头像不能使用此变量 | `7` |

例如，把 `image` 改成 `会话/{conversationId}/{category}/{date}/{userId}`，用户 18 在会话 7 上传的图片就会存入 `会话/7/image/2026-12-05/18/`。附件按实际内容识别类型。日期按服务端首次登记上传的时间计算，`timeZone` 可用 IANA 时区名、`UTC` 或服务器本地时区 `Local`。同一附件编号重试时保留原位置。

- 本地目录相对于 `backends.<名称>.directory`。SharePoint 目录相对于 `folderId` 指定的文件夹，未指定时从文档库根目录开始。两者都会自动创建缺失的子目录。遇到同名文件时上传失败。
- 模板只控制子目录。服务端用 UUID 作为文件名，并为 SharePoint 可识别的媒体附加扩展名。原始文件名不参与目录计算。
- 使用 `/` 分层，支持中文和目录名中间的空格。最多 16 层，展开后最多 200 个 UTF-8 字节。启动时按最长数字 ID 检查。禁止空层、前后空白、绝对路径、反斜线、`.`、`..`、结尾的点、控制字符、Windows 设备名和 `: * ? " < > | % #`。时区错误或出现未知变量时启动报错。

### 个人头像

登录后调用 `PUT /api/v1/users/me/avatar`，表单仅含一个 `file` 文件。首次上传和替换共用此接口。浏览器使用同源 Cookie 时，写请求需带 `X-CSRF-Token`。读取、修改和删除端点见[用户资料接口](README.md#个人头像与在线状态)。

成功时返回资料中的 `avatarUrl`，例如 `/api/v1/users/18/avatar?v=42`。登录后使用此相对地址取得 `image/png`。

### 群头像

群主和管理员都能上传、更换和删除群头像。群内所有当前成员均可查看。以下路径相对 `/api/v1`，写请求使用操作人本次入群的 `membershipId`。浏览器使用同源 Cookie 时，写请求还须带 `X-CSRF-Token`。

| 方法与路径 | 请求及响应 |
| --- | --- |
| PUT `/conversations/{id}/avatar` | multipart/form-data 包含 `file` 和 `membershipId`。返回群摘要，其中 `avatarUrl` 形如 `/api/v1/conversations/7/avatar?v=43` |
| GET `/conversations/{id}/avatar?v=43` | 携带登录凭证读取 PNG。省略 `v` 时返回当前版本 |
| DELETE `/conversations/{id}/avatar?membershipId=...` | 移除群头像，返回省略 `avatarUrl` 的群摘要。可重复删除 |

普通成员修改时返回 403 / GROUP_FORBIDDEN。上传期间若管理员被撤权，服务端拒绝发布，保留原头像。无头像、请求旧版本、尚未同意入群、已退群或群已解散时，读取返回 404。群头像变更触发 `conversation.changed`，客户端刷新群摘要即可。修改不会产生聊天消息或增加未读数。

### 头像处理与配额

两类头像共用 `files.avatars` 配置，支持 JPEG、PNG 和静态 WebP。服务端校验文件内容和像素数，居中裁剪为正方形，超过目标边长时缩小，统一保存 PNG 并丢弃原始元数据。客户端在上传前完成方向校正。头像处理独立于附件缩略图，不需要 FFmpeg。

| files.avatars 配置字段 | 默认值 | 说明 |
| --- | --- | --- |
| maxBytes | 5242880 | 上传原图最多 5 MiB，配置范围为 1 字节至 32 MiB |
| maxPixels | 16000000 | 输入图片的宽乘高，允许 1 至 64000000 |
| maxEdge | 512 | 输出边长上限，允许 1 至 1024 像素，小图不放大 |
| maxConcurrent | 2 | 同时解码和转换的头像数，允许 1 至 16 |

更换头像后旧版本地址失效，删除后省略头像字段。头像使用当前默认存储，按处理后的大小计入上传人配额，不进入群文件。群解散时自动回收群头像。切换存储时需保留旧配置。

头像替换期间会同时占用新旧两份对象的配额。上传失败时原头像保持可读。旧对象和过期上传由后台任务回收。文件或像素数超限返回 413 / FILE_TOO_LARGE，用户配额不足返回 413 / FILE_QUOTA，格式错误或图片损坏返回 415 / FILE_TYPE_REJECTED，处理繁忙或存储不可用返回 503。

## 2. 启用 SharePoint Online

本版使用 Microsoft 365 公有云的 Microsoft Graph v1.0 和 Microsoft Entra 应用身份。用户通过自己的聊天账号上传和下载。尚未接入本地部署的 SharePoint Server。

1. 在 Entra 注册单租户应用，记录租户 ID 和客户端 ID。完成下方的[应用和站点授权](#应用和站点授权)。建议为聊天服务使用专用站点和文档库。
2. 使用有权限的管理工具通过 `GET /sites/{hostname}:/sites/{siteName}` 找到站点，`GET /sites/{siteId}/drives` 选择文档库并获取 `driveId`。若要使用已有文件夹，通过 `GET /drives/{driveId}/root:/{folderPath}` 获取其 `id`。省略 `folderId` 时使用文档库根目录。
3. 在应用的“证书和密码”中创建客户端密码，将生成的“值”填入本机 `config.json` 的 `files.backends.office.clientSecret`。密钥 ID 不能用于认证。密钥以明文保存，限制配置文件和备份的读取权限，避免提交到 Git 或写进编译时使用的模板。
4. 在 `files.backends` 保留 `disk` 并增加 `office`，将 `files.default` 改为 `office`。保留已有的路径、头像、缩略图和传输参数。下面仅展示需要合并到 `files` 的部分。使用文档库根目录时保持 `folderId` 为空。

```json
{
  "default": "office",
  "backends": {
    "disk": { "type": "local", "directory": "attachments" },
    "office": {
      "type": "sharepoint",
      "tenantId": "<租户 ID>",
      "clientId": "<应用客户端 ID>",
      "clientSecret": "<客户端密码的值>",
      "driveId": "<文档库 ID>",
      "folderId": ""
    }
  }
}
```

保存并重启服务。直接配置 `clientSecret` 时无需设置环境变量。若部署环境已通过环境变量提供密钥，可用 `"clientSecretEnv": "TR_CHAT_SP_SECRET"` 替换 `clientSecret` 字段。两种来源只能填写一项。轮换密钥时保留原后端名称及存储位置。

### 应用和站点授权

服务使用 `client_credentials`，没有交互登录的用户。若 API 权限列表中 `Sites.Selected` 的类型只有“已委托”，服务端无法用它访问站点。

1. 进入 Entra 管理中心，按 `clientId` 找到对应的应用注册。打开“API 权限 → 添加权限 → Microsoft Graph → 应用程序权限”，选择 `Sites.Selected` 并添加。请有权审批的管理员授予租户管理员同意，确认该行类型为“应用程序”，状态为“已授予”。仅修改权限无需更换应用机密。
2. 请管理员把目标站点的 `write` 角色单独授予该应用。它覆盖整个选定站点，`folderId` 仅指定上传位置。管理员可在 [Graph Explorer](https://developer.microsoft.com/graph/graph-explorer) 中查询 `GET https://graph.microsoft.com/v1.0/sites/root?$select=id,webUrl` 获取租户根站点，子站点按实际路径查询。先核实 `webUrl` 属于目标站点。
3. 使用有权管理该站点授权的管理员身份检查 `GET /sites/{siteId}/permissions`。如果尚未授权，按[微软站点授权文档](https://learn.microsoft.com/graph/api/site-post-permissions?view=graph-rest-1.0)调用 `POST https://graph.microsoft.com/v1.0/sites/{siteId}/permissions`。此处 `siteId` 取站点查询返回的完整 `id`，请求体内的 `application.id` 填聊天应用的客户端 ID。执行授权的管理工具所需的 `Sites.FullControl.All` 不应授予聊天应用。

```json
{
  "roles": ["write"],
  "grantedToIdentities": [
    {"application": {"id": "<聊天应用的 clientId>", "displayName": "<应用显示名称>"}}
  ]
}
```

授权生效后重启服务，重新获取应用令牌。用实际上传验证写入权限。

### 启动时检查 SharePoint

运行 `serve` 后，先核对日志里的 `config` 路径和 `defaultStorage`。默认读取可执行文件旁的 `config.json`。如果配置另存为 `config.sharepoint.json`，请在程序目录运行 `.\tr-chat.exe serve -config .\config.sharepoint.json`。

服务在后台依次检查已配置的 SharePoint 存储，优先检查默认存储。每项检查最多等待 10 秒，若 `files.timeout` 更短则使用该值。服务使用应用身份向 Entra 获取令牌，通过 Microsoft Graph 读取目标目录的元数据。未配置 `folderId` 时检查文档库根目录。检查不会创建目录、上传文件或删除数据。

```text
INFO 新上传文件和头像的默认存储 backend=office type=sharepoint
INFO 正在检查 SharePoint 连接 backend=office default=true target=文档库根目录 timeout=10s
INFO SharePoint 连接成功，目标目录可读，未测试写入 backend=office default=true target=文档库根目录 elapsed=420ms
```

| 日志内容 | 含义和处理 |
| --- | --- |
| `default=true` 且目标目录可读 | 当前上传目标是该 SharePoint 存储，认证和读取正常。上传一张小图可以进一步验证写入权限 |
| `default=false` | 此存储用于读取历史文件。要让新上传使用它，请把 `files.default` 设为对应的 `backend` 名称并重启 |
| SharePoint 配置有误，已停用该存储 | 此项配置尚未填好，按日志补齐字段后重启。默认存储为 `disk` 时，仍能正常上传到本地 |
| 默认 SharePoint 配置有误，文件和头像上传已暂停 | 默认目标无法初始化。新上传返回 503，文字聊天及有效存储中的旧文件仍可用。程序不会自行切换到其他存储 |
| 当前配置未启用 SharePoint | 检查实际加载的文件及 `files.backends` |
| `AADSTS7000215` 或 `AADSTS7000222` | 分别表示机密无效或已过期。请填写机密值并核对有效期 |
| Microsoft Graph 拒绝读取目标目录，`HTTP 401` | Entra 已签发令牌，服务在首次 401 后会刷新令牌重试一次。若提示缺少权限声明，检查 `Sites.Selected` 的类型和管理员同意。其他情况按日志检查目标资源或有效期 |
| `HTTP 403` | 检查 Graph 应用权限、管理员同意和目标站点的单独授权 |
| `HTTP 400` 或 `HTTP 404` 且无法定位目录 | 核对 `driveId`、`folderId` 和访问权限。`folderId` 需要文件夹 ID |
| 检查超时或网络请求失败 | 检查服务器到 `login.microsoftonline.com` 和 `graph.microsoft.com` 的网络与代理 |

录入配置时可以先保留 `"default": "disk"`。在 `files.backends` 中将 `office` 和 `disk` 并列，两个对象之间要有逗号。`office.type` 填 `sharepoint`，其余 ID 和机密可分次补齐。必填信息缺失时，该项会跳过联网检查。看到目录可读后，按需将 `files.default` 改为 `office` 并重启。

后台连接检查失败会记录告警，聊天服务继续运行，存储目标保持不变。`/healthz` 仅检查服务和数据库。启动检查日志不输出机密值、访问令牌或微软返回的原始响应。

JSON 语法错误、未知字段、存储类型不受支持或 `files.default` 指向不存在的名称时，服务仍会停止启动。Windows 下双击程序遇到此类错误会等待回车，便于查看提示。也可以在程序目录运行 `.\tr-chat.exe serve` 查看日志。

### 验证上传和下载

最多 10 MiB 使用简单上传，超过后使用上传会话，按 10 MiB 顺序分片并检查下一段起点。429 和 503 有限重试，若要求等待超过 30 秒则结束本次请求。失败时尝试取消分片会话。当前没有跨进程断点续传。下载由服务端跟随一次 HTTPS 临时跳转并转发内容，Graph 授权头仅发给 Graph。

首次接入请在专用测试库分别验证小文件和超过 10 MiB 的文件，确认下载与原文件一致。再切回 `disk`，保留 `office` 配置，检查旧附件仍能下载。若目录可读但上传失败，请核对站点写入权限、容量和保留策略。

## 3. 上传、发送与下载

所有接口均须登录。原生客户端使用 `Authorization: Bearer …`。浏览器使用同源 HTTPS Cookie，写请求另带 `X-CSRF-Token`。下表路径均相对 `/api/v1`。

| 步骤 | 方法和路径 | 参数与响应 |
| --- | --- | --- |
| 上传 | POST `/conversations/{id}/files` | multipart/form-data，包含一个 `file`、本次加入的 `membershipId` 和新 UUID `clientUploadId` |
| 查询上传 | GET `/conversations/{id}/uploads/{clientUploadId}?membershipId=...` | 仅限原上传人和本次加入身份。返回原上传记录 |
| 发送 | POST `/conversations/{id}/messages` | JSON 提交本人的 `membershipId`、新 UUID `clientMessageId`、`type` 为 `file` 和字符串 `fileId` |
| 群文件列表 | GET `/conversations/{id}/files` | 按发送顺序从新到旧列出当前成员可见的已发送附件，支持分类和游标分页 |
| 下载 | GET `/files/{fileId}/content` | 仅有权查看绑定消息的当前成员可读。成功返回原始字节、类型、长度和附件下载文件名 |
| 缩略图 | GET `/files/{fileId}/thumbnail` | 与原件使用同一权限规则，成功返回图片二进制，无预览时返回 404 |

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

上传成功后文件为 `ready`，仅可由本人在该会话绑定一次。发送事务把状态改为 `bound`。此时其他有权读取消息的成员才能下载。退群或群解散后不能继续访问附件。重新加入后按[新成员的历史范围](README.md#新成员的历史范围)重新计算可见起点。文件 ID 和字节数在 JSON 中均为字符串。

### 群文件列表

使用 `GET /api/v1/conversations/{id}/files?category=video&limit=30` 查看群内已发送的视频。省略 `category` 或传 `all` 可查看全部附件。列表只读取聊天数据库，兼容本地与 SharePoint 存储。未发送的上传、其他会话的文件、当前成员可见起点之前的附件均不返回。

| category | 归类规则 |
| --- | --- |
| `image` | 服务端识别为 `image/*` 的图片 |
| `video` | 服务端识别为 `video/*` 的视频 |
| `file` | 其余所有文件，包括文档、音频和未识别类型 |

响应中 `data` 的示例

```json
{
  "items": [
    {
      "conversationId": "7",
      "messageId": "1923",
      "seq": "251",
      "senderId": "16",
      "senderName": "小林",
      "createdAt": "2026-12-14T08:15:00Z",
      "category": "video",
      "file": {"fileId": "42", "name": "海边.mp4", "size": "2035214", "mediaType": "video/mp4"}
    }
  ],
  "nextCursor": null,
  "hasMore": false
}
```

- 按消息序号倒序，先分类再分页。`limit` 默认 30，最多 100。若 `hasMore` 为 true，将 `nextCursor` 原样传给下一页的 `cursor`，保持群和分类不变。每个标签页分别保存游标。没有匹配项返回空数组。
- `senderName` 为发送者当前昵称，`createdAt` 为消息发送时间。用 `conversationId` 和 `seq` 定位原消息，用 `file.fileId` 请求缩略图或下载原件。列表本身不会触发预览生成或存储下载。
- 未登录返回 401。私聊、非成员、尚未接受邀请、已退群或群已解散时返回 404。非法分类、页大小或游标返回 400。退出或加入身份变化后，清理原身份的列表缓存与游标。

### 消息中的附件

发送响应、`message.created` 事件、会话最后一条消息和历史消息都使用 `type: "file"`。`file` 只含 `fileId`、`name`、`size`、`mediaType`。文本消息的 `file` 为 null。图片和视频均保留原始文件，服务端按开头字节识别媒体类型。使用 `fileId` 单独请求缩略图或下载原件。下载时不要将会话令牌放进 URL。原件接口暂不支持 HTTP Range。

### 重试和故障

- 上传无响应时先用原编号查询。`uploading` 返回 HTTP 202，按 `Retry-After` 再查。`ready` 使用返回的文件编号发送。`bound` 表示已发送，使用原消息请求编号核对消息。`deleting` 或 `deleted` 需要生成新的上传编号。未找到时先核对会话和加入 ID。
- 同一上传编号重传相同内容会返回已有记录。更改文件名、内容或所属会话会触发 409 / IDEMPOTENCY_CONFLICT。更换文件需要新的上传编号。相同消息重试使用相同的消息编号。
- [撤回附件消息](README.md#编辑与撤回消息)后，文件立即从群文件列表消失，原件和缩略图的新请求返回 404，已下载的副本不受影响。文件进入 `deleting` 状态，实际清理完成后释放配额。
- 每分钟尝试清理一批最多 32 个未绑定且超期的文件、撤回的附件、失败上传或中断的清理任务。仍绑定在消息上的文件不会自动删除。SharePoint 的回收站和保留政策仍然适用。
- 上传失败检查 413 / FILE_TOO_LARGE、413 / FILE_QUOTA、409 / FILE_STATE_CONFLICT、503 / STORAGE_UNAVAILABLE 或 503 / SERVICE_BUSY。未同意邀请、已退出或加入身份失效时重新获取会话列表。不可见附件返回 404。

## 4. 图片和视频缩略图

登录后请求 `GET /api/v1/files/{fileId}/thumbnail`。服务端先确认文件已绑定消息、当前用户仍是成员、该消息在本次加入的可见范围内。每次请求都执行校验，包括命中缓存时。生成或获取预览只在首次访问及缓存未命中时进行，上传和发送无需等待。原件和数据库结构保持不变。

| 存储位置 | 获取方式 |
| --- | --- |
| 服务器磁盘 | 部署者显式设置 `files.thumbnails.ffmpegPath` 后才调用 FFmpeg。图片按比例缩小，动图和视频取首帧，输出 JPEG。未配置时即使系统 PATH 中有 FFmpeg，也不会生成本地预览 |
| SharePoint Online | 只请求 [Microsoft Graph 原生缩略图](https://learn.microsoft.com/en-us/graph/api/driveitem-list-thumbnails?view=graph-rest-1.0)，例如 `/drives/{driveId}/items/{itemId}/thumbnails/0/c480x480/content`。服务端跟随一次 HTTPS 跳转，直接返回图片。不会将临时链接发给用户，也不会下载原件再生成缩略图 |
| 其他存储 | 由驱动提供可选的原生缩略图能力，未实现时返回 404 |

服务端识别 JPEG、PNG、GIF、WebP、BMP、MP4、MOV（QuickTime 文件头）、WebM 和 AVI。实际能否预览还取决于编解码器和存储服务。新上传到 SharePoint 的媒体使用服务器生成的 UUID 和按内容确定的扩展名，方便文档库识别。原有无扩展名的对象仍可下载，预览取决于微软处理结果。

### 配置

`config.json` 中的 `files.thumbnails` 可省略或只填需要修改的字段，其余取自[配置模板](cmd/tr-chat/config.example.json)。修改后重启服务。

| 字段 | 模板值 | 作用 |
| --- | --- | --- |
| enabled | true | 总开关。关闭后所有存储的缩略图请求均无预览 |
| ffmpegPath | 空字符串 | 仅用于本地存储。填写部署机上的可执行文件绝对路径。路径不存在或无效时启动日志会提示本地预览已停用 |
| maxEdge | 480 | 目标长边像素，1 到 2048。本地不放大小图。Graph 可能返回已有的较大尺寸，服务端只接收宽高各不超过 2048 的预览 |
| maxBytes | 1048576 | 单张预览最多 1 MiB，可调至 8 MiB |
| cacheBytes | 33554432 | 进程内按最近使用顺序淘汰，默认缓存最多 32 MiB 的图片数据。设为 0 关闭缓存，重启后清空 |
| maxConcurrent | 2 | 同时进行的生成和原生预览获取任务数，1 到 128。相同对象的并发请求合并处理 |
| timeout | 10s | 等待和获取缩略图的总时限，大于 0 且最多 1 分钟，同时受传输超时限制 |
| maxPixels | 40000000 | 传给 FFmpeg 的输入帧像素上限 |
| jpegQScale | 4 | 本地 JPEG 质量参数，2 到 31，越小越清晰 |

启用本地缩略图时，请自行安装支持 `fd` 输入协议和 MJPEG 编码的 FFmpeg。可用 `ffmpeg -hide_banner -protocols` 确认输入列表包含 `fd`。在 Windows 上可把路径填为 `"C:/Program Files/ffmpeg/bin/ffmpeg.exe"`，Linux 上可填 `"/usr/bin/ffmpeg"`，以实际安装位置为准。服务通过已打开的本地文件描述符读取内容，允许定位到视频末尾的索引。使用独立低权限服务账号并及时更新 FFmpeg。

### 响应和排查

- 200 返回 `image/jpeg` 或 `image/png` 原始字节，附带 `Content-Length`、`Content-Disposition: inline` 和 `Cache-Control: no-store`。
- 401 表示需要重新登录。404 统一表示文件不可见或当前没有可用预览，包括本地未启用、格式不支持、文件无法解码和 SharePoint 尚未生成预览。服务端不缓存失败结果。刚上传的 SharePoint 文件可以稍后重试，预览缺失不影响原件下载。
- 503 表示服务繁忙、获取超时或存储请求失败。SharePoint 持续失败时请检查应用对目标文档库和缩略图接口的访问权限。部署验收时可用一张图片和一段短视频，在绑定消息后分别检查预览与原件。

参考 [站点选定权限](https://learn.microsoft.com/en-us/graph/permissions-selected-overview)、[应用身份认证](https://learn.microsoft.com/en-us/graph/auth-v2-service)、[简单上传](https://learn.microsoft.com/en-us/graph/api/driveitem-put-content?view=graph-rest-1.0)、[分片上传](https://learn.microsoft.com/en-us/graph/api/driveitem-createuploadsession?view=graph-rest-1.0) 和 [下载](https://learn.microsoft.com/en-us/graph/api/driveitem-get-content?view=graph-rest-1.0)。
