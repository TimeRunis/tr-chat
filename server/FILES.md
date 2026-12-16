# 文件、头像与 SharePoint Online

[服务端说明](README.md) · [配置模板](cmd/tr-chat/config.example.json) · [SharePoint](#2-启用-sharepoint-online) · [上传与下载](#3-上传发送与下载) · [缩略图](#4-图片和视频缩略图)

## 1. 配置存储

修改 `config.json` 的 `files` 后重启服务。容量使用整数和单位，`KB`、`MB`、`GB`、`TB` 按 1024 进位，也支持 `B`、`KiB`、`MiB` 等写法。接口中的大小和偏移量均为十进制字节数字符串。

| 字段 | 默认值 | 用途 |
| --- | --- | --- |
| `default` | `disk` | 新上传使用的 `backends` 名称 |
| `backends.disk.directory` | `attachments` | 本地存储路径，相对路径以 `dataDir` 为准 |
| `maxBytes` | `25MB` | 单个附件的大小上限，拒绝空文件 |
| `userQuotaBytes` | `1GB` | 每人附件和头像总配额，包括上传中和待清理的文件，不能小于单文件上限 |
| `maxTransfers` | 4 | 后端传输与清理任务共享的并发上限，直连的数据传输不占名额 |
| `timeout` | `10m` | 单次后端传输超时，1 秒至 24 小时 |
| `resumeTTL` | `24h` | 每次确认中转分片后重新计时。直传从远端会话到期时开始计时。省略时沿用 `readyTTL` |
| `readyTTL` | `24h` | 上传成功后允许绑定消息的时间，不影响已发送的附件 |

切换默认存储不会迁移文件。更换磁盘目录、租户、文档库或目标文件夹时，应新增存储名称并保留旧配置，供历史文件读取和清理。凭证可单独轮换。

### 上传和下载独立配置

本地磁盘只支持中转。SharePoint 在 `files.backends.<名称>` 下分别设置 `upload` 和 `download`，省略时均为 `direct`。

| `mode` | 传输方式 |
| --- | --- |
| `direct` | 聊天服务鉴权并签发地址，客户端与 SharePoint 直接传输文件 |
| `proxy` | 文件内容经聊天服务中转 |
| `auto` | 小于 `directThreshold` 时中转，达到或超过阈值时直连。阈值必须为正数 |

以下配置让小于 10 MiB 的文件中转上传，其他文件直传，全部下载直连。

```json
{
  "upload": { "mode": "auto", "directThreshold": "10MB" },
  "download": { "mode": "direct" }
}
```

阈值按完整原件大小计算，分片、区间下载和缩略图也遵循此规则。已申请的上传沿用原模式，下载采用当前配置。

中转使用 `dataDir/uploads` 暂存文件，本地存储还需容纳目标副本。反向代理须支持 PUT、`Content-Range`、`Range`、`If-Range` 和至少 10 MiB 的请求体。中转至 SharePoint 时，末片请求需要等待后端转发完成，按带宽调整代理读取超时和 `files.timeout`。

### 上传目录模板

`files.paths` 支持按类别设置子目录。修改仅影响新上传。日期取首次登记上传的时间，`timeZone` 支持 IANA 时区名、`UTC` 和 `Local`。

| 字段 | 默认目录 |
| --- | --- |
| `avatar` | `avatars` |
| `groupAvatar` | `group-avatars/{conversationId}` |
| `image` | `images/{year}/{month}/{day}` |
| `video` | `videos/{year}/{month}/{day}` |
| `file` | `files` |

| 变量 | 含义 |
| --- | --- |
| `{year}`、`{month}`、`{day}`、`{date}` | 四位年、两位月、两位日、完整日期 `YYYY-MM-DD` |
| `{hour}`、`{minute}`、`{second}` | 24 小时制时分秒，各两位 |
| `{category}` | 上表中的类别名 |
| `{userId}` | 上传人 ID，群头像取实际操作人 ID |
| `{conversationId}` | 会话 ID，群头像取群 ID。个人头像不可使用 |

本地目录相对 `directory`，SharePoint 目录相对 `folderId` 指定的文件夹。服务端自动创建子目录，使用 UUID 命名文件。中转按文件内容识别类型，直传按申请的媒体类型选择目录。

模板使用 `/` 分层，最多 16 层，展开后最多 200 个 UTF-8 字节。禁止空层、首尾空白、绝对路径、反斜线、`.`、`..`、结尾的点、控制字符、Windows 设备名和 `: * ? " < > | % #`。

### 个人头像

`POST /api/v1/users/me/avatar/uploads` [申请上传地址](#申请地址)，完成后返回个人资料。读取使用 `avatarUrl`，删除使用 `DELETE /api/v1/users/me/avatar`。

### 群头像

群主和管理员可通过 `POST /api/v1/conversations/{id}/avatar/uploads` 申请上传，完成后返回群摘要。当前成员通过 `avatarUrl` 读取。删除使用 `DELETE /api/v1/conversations/{id}/avatar?membershipId={membershipId}`。变更触发 `conversation.changed`，不计入消息或群文件。

### 头像处理与配额

两类头像均由客户端处理成 **512×512 像素的静态 JPEG、PNG 或 WebP**。服务端保留原始字节，无需 FFmpeg。中转校验图片完整性、格式和尺寸。直传时客户端须排除动图，服务端优先用 Graph 返回的类型和尺寸校验。缺少尺寸或类型为空、为 `application/octet-stream` 时，服务端通过 Range 读取文件头核验，WebP 最多读取 64 字节，JPEG 和 PNG 最多读取 64 KiB。

- `files.avatars.maxBytes` 默认 `5MB`，上限 `32MB`。`maxConcurrent` 默认 2，范围 1 至 16。
- 续传绑定原登录设备。替换期间新旧头像均占配额，失败时保留旧头像，成功后旧地址失效。
- 格式错误返回 415，尺寸不符返回 `422 AVATAR_DIMENSIONS_INVALID`。远端文件尚未就绪时返回 `409 UPLOAD_PENDING`，稍后重试 `completeUrl`。文件头读取失败返回 `503 STORAGE_UNAVAILABLE`，可重试确认。
- 上传已生效且仍为当前头像时，用相同编号和参数重新申请会返回 `state=current` 以及带 `avatarUrl` 的个人资料或群摘要，无需重传。

## 2. 启用 SharePoint Online

支持 Microsoft 365 公有云，使用 Entra 应用身份。以下 Graph 接口相对 `https://graph.microsoft.com/v1.0`。建议使用专用站点和文档库。

1. 在 Entra 注册单租户应用，记录 `tenantId` 和 `clientId`，完成[应用和站点授权](#应用和站点授权)。
2. 通过 `GET /sites/root` 或 `GET /sites/{hostname}:/sites/{siteName}` 获取站点 ID，调用 `GET /sites/{siteId}/drives` 获取目标文档库的 `driveId`。
3. `folderId` 留空时使用文档库根目录。指定文件夹时，填写 `GET /drives/{driveId}/root:/{folderPath}` 返回的 `id`，不能直接填写路径。
4. 将以下配置合并到 `files`。`clientSecret` 填客户端机密的**值**，密钥 ID 无法认证。也可以用 `"clientSecretEnv": "TR_CHAT_SP_SECRET"` 替换该字段。两种来源只能选一项。限制配置文件和备份的访问权限，勿将机密提交到 Git。

```json
{
  "default": "office",
  "backends": {
    "disk": { "type": "local", "directory": "attachments" },
    "office": {
      "type": "sharepoint",
      "upload": { "mode": "direct" },
      "download": { "mode": "direct" },
      "tenantId": "<租户 ID>",
      "clientId": "<应用客户端 ID>",
      "clientSecret": "<客户端密码的值>",
      "driveId": "<文档库 ID>",
      "folderId": ""
    }
  }
}
```

### 应用和站点授权

1. 为聊天应用添加 Microsoft Graph 的 `Sites.Selected` **应用程序权限**，并授予租户管理员同意。委托权限不适用于 `client_credentials`。
2. 由管理员检查 `GET /sites/{siteId}/permissions`。若尚未授权，按[微软站点授权文档](https://learn.microsoft.com/graph/api/site-post-permissions?view=graph-rest-1.0)调用 `POST /sites/{siteId}/permissions`，将目标站点的 `write` 角色授予聊天应用。`folderId` 仅决定存储位置，授权范围覆盖所选站点。管理工具所需的 `Sites.FullControl.All` 无需授予聊天应用。

```json
{
  "roles": ["write"],
  "grantedToIdentities": [
    {"application": {"id": "<聊天应用的 clientId>", "displayName": "<应用显示名称>"}}
  ]
}
```

### 启动时检查 SharePoint

重启后，服务在后台用应用身份读取目标目录元数据。每个存储的检查超时取 10 秒与 `files.timeout` 的较小值。**目录可读仅确认读取权限**，写入还需站点授权和可用容量。

| 日志或状态 | 处理方法 |
| --- | --- |
| `default=false` | 新上传使用其他存储。核对 `files.default` 和实际加载的配置文件 |
| 缺少必填字段 | 对应存储停用。默认存储不可用时新上传返回 503，文字聊天仍可用，不自动切换存储 |
| `AADSTS7000215`、`AADSTS7000222` | 分别表示机密无效、已过期 |
| Graph 401 或 403 | 核对应用程序权限、管理员同意和目标站点的独立授权 |
| Graph 400 或 404 | 核对 `driveId`、`folderId` 和访问权限 |
| 连接超时 | 检查服务器到 `login.microsoftonline.com`、`graph.microsoft.com` 的网络与代理 |

后台检查失败会记录告警，服务继续运行。配置文件语法错误、未知字段、存储类型不受支持或 `files.default` 指向不存在的名称会阻止启动。

## 3. 上传、发送与下载

### 申请地址

以下聊天接口相对 `/api/v1`，使用[登录凭据](README.md#四类设备登录)。返回的同源相对地址已包含 `/api/v1`。**外部 HTTPS 临时地址使用独立的无凭据请求**，不得附加聊天令牌、Cookie、CSRF 头或 Graph 应用令牌。避免将临时地址写入日志或消息。

| 用途 | POST 地址 | JSON 字段 |
| --- | --- | --- |
| 私聊或群聊附件 | `/conversations/{id}/uploads` | `clientUploadId`、`membershipId`、`name`、`size`、`mediaType`、可选 `isAnimated` |
| 个人头像 | `/users/me/avatar/uploads` | `clientUploadId`、`size`、`mediaType` |
| 群头像 | `/conversations/{id}/avatar/uploads` | `clientUploadId`、`membershipId`、`size`、`mediaType` |

每个上传任务使用独立的 `clientUploadId`（UUID）。`membershipId` 为本人当前的会话身份。`size` 是正整数的十进制字符串。文件内容或会话变化时须使用新编号。

申请成功返回 HTTP 200。`state=uploading` 时，`data` 含以下传输字段。附件另含 `fileId`、文件信息和 `expiresAt`。

| 字段 | 含义 |
| --- | --- |
| `transferMode` | `proxy` 中转或 `direct` 直传 |
| `method`、`uploadUrl` | 用 PUT 发送分片的目标地址。远端已提交完整文件时可能省略地址 |
| `chunkSize`、`offset` | 每片最大长度和下一片起点，单位为字节 |
| `uploadExpiresAt` | 当前上传地址的到期时间 |
| `completeUrl` | 用聊天鉴权发送空体 POST，确认已传完的任务 |

### 顺序分片和断点续传

从 `offset` 开始，按 `chunkSize` 顺序 PUT 原始字节。每个任务同时只发一片。使用 `Content-Length` 和 `Content-Range: bytes <起点>-<终点>/<总长度>`，区间包含首尾。

| 步骤 | 后端中转 `proxy` | SharePoint 直传 `direct` |
| --- | --- | --- |
| 请求 | 同源地址，携带聊天凭据。单片不超过 10 MiB，整文件一次传完时可省略 `Content-Range`。不接受 multipart、压缩编码或未知长度的流 | 使用预授权 HTTPS 地址。每片都带 `Content-Range`，非末片长度须为 320 KiB 的整数倍 |
| 继续上传 | HTTP 202，从 `Upload-Offset` 或 `data.offset` 读取下一起点 | HTTP 202，从 Graph 的 `nextExpectedRanges` 读取下一起点 |
| 传输完成 | 末片自动确认，HTTP 200 返回附件信息或更新后的头像资料 | Graph 返回 200 或 201 后，调用聊天服务的 `completeUrl` 核验文件并完成上传 |

**恢复时使用原 `clientUploadId` 和原参数重新申请地址**，以新响应中的地址和进度为准。续传前确认本地文件内容未变。

| 返回情况 | 处理方式 |
| --- | --- |
| `uploading` 且 `offset < size` | 从指定位置继续 PUT，失效的远端会话可能从 0 开始 |
| `uploading` 且 `offset == size` | 仅调用 `completeUrl` |
| `ready`、`bound` 或头像 `current` | 上传已完成，停止 PUT。重复确认可取回结果 |
| `deleting` 或 `deleted` | 任务失效，重新上传须换编号 |
| `409 UPLOAD_OFFSET_MISMATCH` | 分片重复或有缺口，重新申请并按新偏移继续 |
| `409 UPLOAD_PENDING` | 检查进度。若已传完，按 `Retry-After` 重试确认 |
| 503、断线或响应丢失 | 退避后恢复。文件已完整暂存时可重试确认 |

中转到 SharePoint 时，不超过 10 MiB 的文件使用单次 PUT，大文件使用可恢复的远端会话。重启或迁移时保留数据目录、存储配置和暂存文件。数据库可能包含尚未过期的预授权链接，请限制访问。

`GET /conversations/{id}/uploads/{clientUploadId}?membershipId={membershipId}` 只查询附件状态，上传中返回 202，其他有效状态返回 200。恢复上传仍需重新申请地址。

### 绑定和发送

附件进入 `ready` 后，原上传者在 `expiresAt` 之前向 `POST /conversations/{id}/messages` 提交 `membershipId`、`clientMessageId`、`type=file` 和 `fileId`。每个附件只能在原会话绑定一次。重试同一消息时复用 `clientMessageId`。

绑定后状态变为 `bound`，仅能查看对应消息的当前成员可下载。群成员的权限受[新成员的历史范围](README.md#新成员的历史范围)约束。

### 断点下载

`GET /files/{fileId}/content` 获取原件，支持 `Range: bytes=<起点>-`。保存同一来源的 `ETag` 后，可通过 `If-Range` 验证续传版本。

| HTTP | 处理方式 |
| --- | --- |
| 206 | 校验 `Content-Range` 起点与本地长度一致后追加。中转支持单一区间、开放结尾和后缀区间 |
| 200 | 返回完整原件，应覆盖暂存文件。`If-Range` 不匹配时也会返回完整原件 |
| 416 | 区间无效、越界或请求多个区间。通过 `Content-Range` 核对完整长度 |
| 302 | 使用无聊天凭据的请求向 HTTPS `Location` 重新发送 `Range`。临时地址过期后重新向聊天服务申请 |

头像与缩略图也可能返回 302，中转仅返回完整图片。失去访问权限后，聊天服务拒绝新请求。**已签发的远端临时链接在失效前可能仍然可用**。如需每次请求都核对聊天权限，使用 `download.mode=proxy`。

### 群文件列表

`GET /conversations/{id}/files` 按消息序号倒序返回可见附件。`category` 可选 `image`（图片）、`video`（视频）、`file`（其余类型）或 `all`（默认）。分页使用 `limit` 和 `cursor`，翻页时保持群和分类不变。

`items` 每项包含 `conversationId`、`messageId`、`seq`、`senderId`、`senderName`、`createdAt`、`category` 和 `file`。昵称取当前值，时间取消息发送时间。私聊、非成员或已解散的群返回 404。

### 消息中的附件

发送响应、消息推送、会话摘要、历史和群文件列表共用 `file` 对象，含 `fileId`、`name`、`size`、`mediaType` 和 `isAnimated`。文本消息的 `file` 为 `null`。

中转检查 GIF、PNG/APNG 和 WebP 的动画信息。直传采用申请时提交的 `isAnimated`，省略时为 `false`。`image/apng` 归一为 `image/png`。动图可直接加载原件。

### 重试和故障

- `413 FILE_TOO_LARGE` 或 `FILE_QUOTA` 分别表示超出大小上限或用户配额。
- `409 IDEMPOTENCY_CONFLICT` 表示编号已用于其他参数。`409 FILE_STATE_CONFLICT` 表示文件不可绑定、已过期或已使用。
- 403 表示权限不足或成员身份失效。不可见的附件返回 404。
- SharePoint 直连下载返回 `503 STORAGE_UNAVAILABLE` 时，用响应中的 `requestId` 查服务日志。`stage=metadata` 表示读取或校验文件信息失败，`stage=content` 表示未能从 Graph 重定向取得下载地址。结合 `upstreamStatus` 和 `reason` 排查。

### 附件清理

[撤回附件消息](README.md#编辑与撤回消息)后，群文件列表立即移除该项。[删除私聊](README.md#删除私聊与重新添加好友)后，双方均无法通过聊天服务读取旧附件和缩略图，也无法继续上传。

服务启动时和此后每分钟分批清理过期上传、待删除附件和暂存分片，取消对应远端上传。成功后释放配额，失败会重试。SharePoint 回收站和保留政策仍然适用。

## 4. 图片和视频缩略图

`GET /api/v1/files/{fileId}/thumbnail` 每次请求都校验消息可见性，包括缓存命中时。

- **本地磁盘**　默认不生成。部署者需配置支持 `fd` 输入协议和 MJPEG 编码的 FFmpeg 绝对路径。图片等比缩小，动图和视频取首帧，输出 JPEG。
- **SharePoint Online**　使用 [Microsoft Graph 原生缩略图](https://learn.microsoft.com/en-us/graph/api/driveitem-list-thumbnails?view=graph-rest-1.0)，不下载原件生成预览。直连返回 302，预览内容不进入服务端缓存。

支持的媒体类型包括 JPEG、PNG、GIF、WebP、BMP、MP4、MOV、WebM 和 AVI。实际可用性取决于编解码器和存储服务。

### 配置

`files.thumbnails` 未填写的字段沿用[配置模板](cmd/tr-chat/config.example.json)。预览字节、缓存和解码限制仅适用于本地及中转。

| 字段 | 模板值 | 作用 |
| --- | --- | --- |
| `enabled` | `true` | 所有存储的缩略图总开关 |
| `ffmpegPath` | 空字符串 | 本机 FFmpeg 可执行文件的绝对路径，留空或无效时停用本地预览 |
| `maxEdge` | 480 | 目标长边像素，范围 1 至 2048。本地不放大小图 |
| `maxBytes` | `1MB` | 单张预览的大小上限，最高 `8MB` |
| `cacheBytes` | `32MB` | 内存缓存容量，设为 `0MB` 关闭，重启后清空 |
| `maxConcurrent` | 2 | 生成或获取预览的并发上限，范围 1 至 128 |
| `timeout` | `10s` | 等待和获取缩略图的总时限，大于 0 且最多 1 分钟 |
| `maxPixels` | 40000000 | FFmpeg 输入帧像素上限 |
| `jpegQScale` | 4 | 本地 JPEG 质量参数，范围 2 至 31，越小越清晰 |

### 响应和排查

- 200 返回 `image/jpeg` 或 `image/png`，302 按[直连下载方式](#断点下载)处理。
- 401 表示需要登录。404 表示文件不可见或暂无预览，包括本地未启用、格式不支持或 SharePoint 尚未生成预览。
- 503 表示服务繁忙、超时或存储请求失败。持续失败时核对文档库和缩略图访问权限。
