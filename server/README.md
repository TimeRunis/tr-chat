# TR Chat Light

Go 1.27 单机聊天服务。支持自主注册、本机创建账号、四类设备登录、个人头像、群头像、在线状态、昵称修改、私聊申请、邀请入群、按群 ID 主动加入、入群审批、退群、群管理、WebSocket 推送、历史分页与断线补拉。文本、图片、视频和普通文件均可在已确认的会话中发送。附件和头像可存入服务器磁盘或 SharePoint Online，详见[文件与存储指南](FILES.md)。

## 使用发行包

从 [GitHub Releases](https://github.com/TimeRunis/tr-chat/releases/latest) 下载对应平台的压缩包，解压到可写目录。在程序所在目录依次执行 `.\tr-chat.exe version`、`.\tr-chat.exe invite-create` 和 `.\tr-chat.exe serve`。Linux 将 `.\tr-chat.exe` 替换为 `./tr-chat`。下文示例使用源码构建后的 `bin` 目录，直接运行发行包时请相应调整路径。

`version` 和 `--version` 只显示版本号，不读取配置或打开数据库。启动日志也会显示版本号。

## 从源码运行

在项目的 `server` 目录执行以下 PowerShell 命令。默认使用邀请码注册，生成的邀请码可供一个账号在 7 天内注册。服务没有默认账号。

```powershell
go build -o bin/tr-chat.exe ./cmd/tr-chat
.\bin\tr-chat.exe invite-create
.\bin\tr-chat.exe serve
```

另开终端运行 `Invoke-RestMethod http://127.0.0.1:8080/healthz` 检查服务。按 Ctrl+C 停止。Linux 可直接使用 `go build -o bin/tr-chat ./cmd/tr-chat` 构建并运行同名子命令。

启动日志显示配置文件路径、默认存储和监听地址。SharePoint 的 ID 或机密不完整时，仅停用对应存储。默认存储不可用时会暂停新上传，文字聊天仍可用。配置完整时，服务在后台检查认证及目标目录的读取权限，详见[启动时检查 SharePoint](FILES.md#启动时检查-sharepoint)。

## 配置文件和局域网访问

首次运行服务或管理命令时，程序会在可执行文件旁按[配置模板](cmd/tr-chat/config.example.json)创建 `config.json`。按上面的步骤构建后，编辑 `server/bin/config.json` 即可。升级程序会保留已有文件。修改监听、数据目录或注册模式后需要重启服务。管理命令每次执行都会重新读配置。

```json
{
  "addr": "0.0.0.0:8080",
  "dataDir": "data",
  "registration": "invite",
  "invite": {
    "uses": 1,
    "ttl": "168h"
  },
  "files": {
    "default": "disk",
    "maxBytes": 26214400,
    "userQuotaBytes": 1073741824,
    "maxTransfers": 4,
    "timeout": "10m",
    "readyTTL": "24h",
    "paths": {
      "timeZone": "Asia/Shanghai",
      "avatar": "avatars",
      "groupAvatar": "group-avatars/{conversationId}",
      "image": "images/{year}/{month}/{day}",
      "video": "videos/{year}/{month}/{day}",
      "file": "files"
    },
    "backends": {
      "disk": { "type": "local", "directory": "attachments" }
    }
  }
}
```

| 配置项 | 临时覆盖参数 | 环境变量 | 用途 |
| --- | --- | --- | --- |
| 配置文件路径 | `-config` | TR_CHAT_CONFIG | 指定已有 JSON 文件，适用于服务和账号管理命令 |
| `addr` | `serve -addr` | TR_CHAT_ADDR | HTTP 和 WebSocket 共用的地址及端口 |
| `dataDir` | `-data` | TR_CHAT_DATA | SQLite 数据库和本机邀请码密钥所在目录 |
| `registration` | `serve -registration` | TR_CHAT_REGISTRATION | open、invite 或 closed |
| `invite.uses` | `invite-create -uses` | TR_CHAT_INVITE_USES | 新邀请码可用次数，正整数 |
| `invite.ttl` | `invite-create -ttl` | TR_CHAT_INVITE_TTL | 新邀请码有效期，至少 1 秒，例如 30m、24h、168h |

`files` 的大小上限、用户配额、传输并发、超时与存储目标详见[附件配置](FILES.md)。`files.paths` 统一设置磁盘和 SharePoint 的[上传目录模板](FILES.md#上传目录模板)，支持日期、类别、上传人和会话 ID 等变量。修改并重启后仅影响新上传。已有 `files` 配置中缺少的 `paths`、`avatars` 和 `thumbnails` 选项会从模板补齐。

优先级从高到低为命令行、环境变量、配置文件。显式指定的文件不存在、存在未知字段或有效配置值非法时会报错。使用 UTF-8 JSON。Windows 路径可写成 `"D:/ChatData"`。使用 `go run` 时建议指定持久配置文件，如 `go run ./cmd/tr-chat serve -config ./bin/config.json`，避免使用临时构建目录。

**数据目录**　文件中的相对路径从配置文件所在目录解析。命令行和环境变量中的相对路径沿用当前工作目录。默认配置会打开 `server/bin/data/chat.db`。如果旧库位于 `server/data`，请先把 `bin/config.json` 的 `dataDir` 改为 `"../data"`。所有命令应指向同一份数据，每份数据只允许一个服务进程。首次打开旧库会自动升级到 v10，包括运行管理命令。升级前请停服并备份配置、数据库和已有的 `invite.key`。v9 程序无法打开升级后的数据库。

**v10 支持编辑和撤回消息**　原有消息的 `changeSeq` 从 `"0"` 开始，原消息编号、序号和已读位置保持不变。客户端还需同步既有消息的变更，详见[编辑与撤回消息](#编辑与撤回消息)。

**v9 支持按群 ID 加入**　已有群升级后默认需要审批。群 ID 沿用群会话编号，原有邀请继续有效。从 v7 或 v8 升级时保留登录状态、头像和原附件。旧文件继续按原位置读取。从 v6 或更早版本升级时，缺少设备类型的登录会话会被撤销，需重新登录一次。请先让原生客户端在登录请求中提交 `deviceType`。账号、群聊、私聊、消息和已读进度保留。

**升级影响**　v5 之前的测试私聊需要重新取得同意，确认前的消息不会出现在新加入身份的历史中。v6 保留在群成员原有的可见起点和已读位置。已有群与新群都默认向此后加入的成员开放全部历史，包含升级前发出的邀请。要限制范围，请在新成员加入前修改群设置。

**局域网访问**　默认 `0.0.0.0:8080` 监听所有 IPv4 网卡。用 `ipconfig` 查看服务器在局域网内的 IPv4 地址。假设地址为 `192.168.1.177`，在另一台设备上打开 `http://192.168.1.177:8080/healthz`，确认 `data.status` 为 `ok`。Flutter 的服务器地址填写 `http://192.168.1.177:8080`，WebSocket 使用 `ws://192.168.1.177:8080/ws/v1`。

所有 IPv4 网卡也可能包括公网或 VPN 网卡。仅限局域网时可将 `addr` 改为服务器的内网 IP 和端口，防火墙只允许受信网段访问该 TCP 端口。如需限制为本机访问，使用 `127.0.0.1:8080`。HTTP 和 WS 为明文，限可信网络联调使用。浏览器登录需要同源 HTTPS 和 WSS，详见下方客户端联调说明。

## 注册与邀请码

**默认使用 invite 模式。** 在启动时选择一种模式。切换模式需重启服务，已有账号和未到期的登录会话继续有效。完整的请求示例、返回值、错误码和排查步骤见[注册与邀请码操作指南](REGISTRATION.md)。

| 模式 | 启动命令 | 用户注册条件 |
| --- | --- | --- |
| 开放注册 | `.\bin\tr-chat.exe serve -registration open` | 提交账号和密码即可 |
| 邀请码注册 | `.\bin\tr-chat.exe serve -registration invite` | 还需提交有效邀请码 |
| 关闭注册 | `.\bin\tr-chat.exe serve -registration closed` | 拒绝自主注册，本机管理命令仍可创建账号 |

服务运行期间可另开终端使用 `invite-create`、`invite-list`、`invite-check` 和 `invite-revoke -id 编号`。从列表中复制状态为 `active` 的 **CODE 列**给受邀用户。旧版只保留摘要的记录显示 `[legacy]`。所有模式均可通过 `.\bin\tr-chat.exe add-user -account alice -name Alice` 手工建号，密码从终端输入。

客户端先请求 GET `/api/v1/registration` 获取当前模式，再用 POST `/api/v1/register` 注册。成功后用 POST `/api/v1/session` 登录。

## 客户端联调

本机开发可用 HTTP 和 WS。对外使用同域 HTTPS 和 WSS 反向代理，保留 Host 并转发 WebSocket 升级。服务自身不终止 TLS。JSON 请求设置 Content-Type 为 application/json。成功响应含 data 和 requestId，失败响应含 code、message 和 requestId。

1. POST `/api/v1/session` 提交 account、password、deviceName、deviceType，可选 clientVersion。原生端把返回的 token 放入后续 HTTP 请求和 WebSocket 握手的 Authorization Bearer 头。凭证有效期为 7 天。
2. 浏览器从同源 HTTPS 页面登录，使用 Secure、HttpOnly 会话 Cookie。登录或 GET `/api/v1/session` 返回的 csrfToken 需通过 X-CSRF-Token 头附在后续写请求中。DELETE 同一地址退出并断开该设备的连接。
3. 连到 `/ws/v1`，收到 session.ready 后核对会话。服务器推送 `message.created`、`message.edited`、`message.recalled` 与 `read.updated`。上行消息统一走 HTTP。
4. GET `/api/v1/users?account=bob` 查找对方。POST `/api/v1/conversations` 提交 kind 为 direct、peerId 和 clientRequestId。首次申请待对方确认。只有建立会话后才有本人的 membershipId，详见下方邀请流程。
5. POST `/api/v1/conversations/{id}/messages` 提交 membershipId、clientMessageId、type 为 text 和 text。正文最多 16 KiB。客户端请求编号采用小写标准 UUID，同一条消息重试沿用原编号。
6. GET 同一地址取最新页。用 beforeSeq 向前翻页或 afterSeq 向后补齐。两种参数均不含边界，互斥。默认 30 条，上限 100 条。
7. GET `/api/v1/conversations` 查看会话摘要，GET `/api/v1/sync/conversations` 核对进度。PUT `/api/v1/conversations/{id}/read` 提交 membershipId 和 readSeq。ID、序号和未读数在 JSON 中均为字符串。

## 编辑与撤回消息

私聊和群聊共用以下接口。路径前缀为 `/api/v1/conversations/{id}/messages`。`{messageId}` 使用服务端消息 ID，`membershipId` 使用操作者当前的加入 ID。

| 操作 | 方法与后缀 | 参数 |
| --- | --- | --- |
| 编辑自己的文本 | `PATCH /{messageId}` | JSON 提交 `membershipId`、`text`，建议携带 `expectedChangeSeq` |
| 撤回消息 | `POST /{messageId}/recall` | JSON 提交 `membershipId` |
| 补拉变更 | `GET /changes?afterChangeSeq=0&limit=30` | 按变更序号升序返回，排除起点，`limit` 最多 100 |

编辑请求示例

```json
{
  "membershipId": "9fcb93fa-6e25-4dfc-8b3a-92ea9c0bf772",
  "text": "改到周六下午三点见。",
  "expectedChangeSeq": "0"
}
```

- 只能操作当前可见的消息，没有时间限制。所有人都可编辑自己的文本，撤回自己的文本、图片、视频和文件。任何人都不能编辑他人的消息。
- **私聊**中双方只能操作本人发送的消息。共同群聊中的管理权限不适用于私聊。
- **群聊**中群主可以撤回管理员和普通成员的消息。管理员可以撤回普通成员的消息，不能撤回群主或其他管理员的消息。权限按操作时的群角色判断。
- 编辑和撤回成功都返回完整的最新消息，保留 `messageId`、`seq`、`senderId` 和 `createdAt`。编辑后返回 `editedAt`。正文不能全为空白，最多 16 KiB。附件不能替换，需要先撤回再重新发送。
- 撤回后返回 `type: "recalled"`、`recalledAt`、`recalledBy`，`text` 为空字符串，`file` 为 `null`。历史保留占位，撤回的消息不计入未读数。撤回立即取消原件和缩略图的访问权限，已下载到其他设备的副本无法远程清除。
- 重复提交相同正文或重复撤回不会增加变更序号。`expectedChangeSeq` 填该条消息的 `changeSeq`。如其他设备已改成不同内容，返回 409 / MESSAGE_CHANGED。省略时最后一次写入生效。编辑附件或已撤回消息返回 409 / MESSAGE_NOT_EDITABLE，越权返回 403 / MESSAGE_FORBIDDEN。

### 多设备同步

1. `latestSeq` 和 `afterSeq` 只用于新增消息。编辑和撤回不会改变原始序号或会话排序。每个会话另有独立递增的 `latestChangeSeq`，在会话摘要和 `/api/v1/sync/conversations` 中返回。
2. 推送 `message.edited` 和 `message.recalled` 与 `message.created` 一样携带 `membershipId` 和 `message`。核对加入 ID 后，按 `messageId` 更新本地消息，只应用更新的 `changeSeq`。序号是十进制字符串，按数值比较。撤回时清除原内容和文件预览，并刷新会话摘要及群文件。
3. 重连时记录此次同步返回的 `latestChangeSeq`，用上次完成补拉的序号请求 `/changes`，首次从 0 开始。`hasMore` 为真时，用 `nextCursor` 作为下一页的 `afterChangeSeq`。同一条消息只返回最新状态，受历史范围限制，序号可能跳跃。全部处理完成后再保存此次同步的目标序号。单条推送不能替代分页补拉。退群再加入时按新的 `membershipId` 重建缓存。

## 四类设备登录

每个账号最多同时保留四个有效登录。原生客户端在构建时固定 `deviceType`，`deviceName` 用于描述设备，`clientVersion` 可记录发行版本，最多 64 个 UTF-8 字节。同类不同版本仍共用一个登录名额。服务端按客户端声明的类别管理登录，未做硬件或安装包签名校验。

| 发行版 | deviceType | 登录方式 |
| --- | --- | --- |
| 手机 | `mobile` | Bearer |
| 桌面 | `desktop` | Bearer |
| 平板 | `tablet` | Bearer |
| 网页 | `web` | 同源 HTTPS Cookie，同一会话可打开多个标签页 |

原生端登录请求示例

```json
{
  "account": "alice",
  "password": "示例密码，请替换",
  "deviceName": "Alice 的平板",
  "deviceType": "tablet",
  "clientVersion": "1.2.0"
}
```

- 网页带 `Origin` 或 `X-Session-Mode: cookie` 时可省略类型，服务端归入 `web`。显式选择 `web` 也使用 Cookie。网页声明原生类型、原生端缺少类型或类型无效返回 400。
- 同类登录成功后会撤销上一份凭证，立即断开其全部 WebSocket。密码错误不会影响现有登录。退出只撤销当前设备会话。另一浏览器登录会替换此前的网页会话，同一浏览器各标签页应共用 Cookie。
- 登录和查询 `GET /api/v1/session` 会返回 `deviceSessionId`、`deviceType`、可选的 `clientVersion` 和 `expiresAt`。连接断开后先用该接口确认凭证，收到 401 / SESSION_EXPIRED 时停止重连并回到登录页面。

## 个人头像与在线状态

| 操作 | 方法与路径 | 说明 |
| --- | --- | --- |
| 上传或替换本人头像 | PUT `/api/v1/users/me/avatar` | multipart/form-data，仅有一个 `file` 文件。成功后返回更新后的个人资料 |
| 删除本人头像 | DELETE `/api/v1/users/me/avatar` | 可重复删除，返回不含 avatarUrl 的资料 |
| 读取当前头像 | GET `/api/v1/users/{uid}/avatar` | 需登录。优先使用资料中带版本号的 avatarUrl，失效时返回 404 |
| 查看用户资料 | GET `/api/v1/users/{uid}` 或 GET `/api/v1/users?account=alice` | 返回 userId、displayName、可选 avatarUrl 和有权查看的 online |

已登录用户可以查看基本资料和头像。`avatarUrl` 是同源相对路径，读取时仍需认证。未设置时省略该字段。登录信息、群成员和私聊摘要的 `peer` 均提供头像，邀请列表提供 `inviterAvatarUrl`。更换或删除后，本人收到 `profile.changed`，共同会话成员收到 `conversation.changed`，客户端刷新对应资料。详见[头像处理与配置](FILES.md#个人头像)。

**在线判定**　任意设备有一条通过认证的 WebSocket 即为在线。仅完成 HTTP 登录时仍为离线。所有设备的最后一条连接断开后才变为离线。网络异常时，服务端通过每 30 秒一次的心跳和 5 秒响应超时发现断线。

- 本人、已确认的私聊对象和共同群聊的当前成员可查看 `online`。无共同会话的用户资料省略该字段。待接受的邀请不会授予在线状态查看权。
- 私聊取 `GET /api/v1/conversations` 中的 `peer.online`，群聊取成员列表中的 `online`。登录或重连后刷新这些数据，成员关系变化后重新核对。
- WebSocket 事件 `presence.changed` 的 `data` 形如 `{"userId":"18","online":true}`。仅在用户从离线变为在线或从在线变为离线时通知共同会话成员。按用户 ID 合并多个会话中的状态。在线状态只保存在内存，断线期间的变化不补发。

## 修改昵称、私聊申请与入群邀请

使用 `PATCH /api/v1/users/me` 提交 `{"displayName":"小林"}`。服务端只允许修改本人昵称，去除首尾空白后须非空，不含控制字符，最多 256 个 UTF-8 字节。返回 `userId` 和 `displayName`。登录账号不变。本人其他设备收到 `profile.changed` 后刷新 `GET /api/v1/session`。共同会话的成员收到 `conversation.changed` 后刷新会话标题或群成员列表。

私聊申请与入群邀请使用同一个收件箱，与注册邀请码相互独立。以下路径均带 `/api/v1` 前缀。

| 操作 | 接口 | 结果 |
| --- | --- | --- |
| 发起或打开私聊 | POST `/conversations`，提交 `kind` 为 `direct`、`peerId` 和 `clientRequestId` | 已确认时返回会话摘要。首次申请返回 `state=pending`、`kind`、`invitationId`、`inviteeId` 和 `conversationId`，此时没有 `membershipId` |
| 邀请入群 | 建群时提交 `memberIds` 或 POST `/conversations/{id}/invitations` | 除创建者外均需本人确认。已有待处理邀请时复用编号，已经在群内返回 409 / ALREADY_MEMBER |
| 查看本人收到的申请 | GET `/invitations?limit=30` | `items` 按编号升序，含 `invitationId`、`kind`、`state`、`conversationId`、`inviterId`、`inviterName`、`createdAt`。群邀请另有 `groupId` 和 `title`。下一页传 `cursor=nextCursor`，每页最多 100 条 |
| 同意或拒绝 | PUT `/invitations/{invitationId}` | 仅受邀人可提交 `{"decision":"accept"}` 或 `{"decision":"decline"}`。同意返回 `accepted` 和本人 `membershipId`，拒绝返回 `declined` |

1. 申请待确认期间，受邀人不能读取该会话的消息或附件。私聊双方均不能发消息或上传。双方同时发起私聊只产生一个待确认申请，仍由 `inviteeId` 对应的用户确认。
2. 受邀人上线或重连后查询收件箱。`invitation.changed` 事件含 `invitationId` 和 `state`。处理结果会通知双方，客户端收到事件后刷新收件箱和会话列表。同意后双方使用各自的 `membershipId`。
3. 已拒绝的私聊申请使用原请求编号重试仍返回 `declined`，重新申请使用新编号。相同决定可以重试，冲突的决定或已失效邀请返回 409 / INVITATION_CLOSED。群解散、邀请人退群或被撤销管理员时，相关待处理邀请取消。已退群的人可以接受新邀请，也可以按群 ID 重新申请。
4. 客户端遇到 `pending` 应显示等待确认，不能直接按会话摘要解析。旧版 `POST /conversations/{id}/members` 直接加人入口已移除。

## 群聊与权限

新建群时创建者自动成为唯一群主，其他人通过邀请或主动加入后成为普通成员。管理权限分两级。群主与管理员都能修改群名、设置或删除群头像、调整加入方式、审批申请、邀请成员和移除普通成员。**仅群主可以解散群、任免管理员、撤回其他管理员的消息和设置新成员的历史范围。**

| 操作 | 群主 owner | 管理员 admin | 普通成员 member |
| --- | --- | --- | --- |
| 收发消息、查看可见历史、群文件、群头像和成员列表 | 可 | 可 | 可 |
| 编辑自己的文本、撤回自己的消息 | 可 | 可 | 可 |
| 撤回其他普通成员的消息 | 可 | 可 | 否 |
| 撤回其他管理员的消息 | 可 | 否 | 否 |
| 修改群名、设置或删除群头像、邀请成员、移除普通成员 | 可 | 可 | 否 |
| 设置加入方式、查看待审列表、通过或拒绝入群申请 | 可 | 可 | 否 |
| 任命或撤销管理员、解散群、设置新成员历史范围 | 可 | 否 | 否 |
| 自行退群 | 需解散群 | 可 | 可 |

不能直接移除管理员。群主如需移除某位管理员，应先撤销其管理权限。群主不能被降级或移除。服务端在同一个写事务内核对当前角色和执行变更，降级立即生效。

路径均以 `/api/v1/conversations` 为前缀。群会话摘要与进度中的 role 表示当前账号的角色。群管理写请求均使用**操作者本人**的 membershipId。DELETE 放在查询参数，群头像上传放在 multipart 表单，其余放在 JSON 请求体。

| 操作 | 方法与路径 | 参数 |
| --- | --- | --- |
| 建群 | POST 前缀本身 | kind 取 group，clientRequestId 为 UUID，title 为 1 至 100 个字符，memberIds 为字符串 ID 数组。可选 historyPolicy 和 joinPolicy，默认全部历史、入群需审批 |
| 设置新成员历史范围 | PUT `/{id}/history-policy` | membershipId、historyPolicy。返回更新后的群摘要 |
| 查看群文件 | GET `/{id}/files` | 可按 category 分类，支持 cursor 和 limit。[请求和响应示例](FILES.md#群文件列表) |
| 查看成员 | GET `/{id}/members` | 返回 items，包含 userId、displayName、role、membershipId |
| 修改群名 | PATCH `/{id}` | membershipId、title |
| 上传或更换群头像 | PUT `/{id}/avatar` | multipart/form-data 提交 membershipId 和 file，返回更新后的群摘要 |
| 查看群头像 | GET `/{id}/avatar?v=...` | 当前成员可读。使用群摘要中的 avatarUrl 获取 PNG |
| 删除群头像 | DELETE `/{id}/avatar?membershipId=...` | 返回更新后的群摘要 |
| 邀请成员 | POST `/{id}/invitations` | membershipId、userId。返回待确认邀请 |
| 任免管理员 | PUT `/{id}/members/{uid}/role` | membershipId、role。admin 为任命，member 为撤销 |
| 本人退群 | POST `/{id}/leave` | 提交本人的 membershipId，成功返回 active 为 false |
| 移除普通成员 | DELETE `/{id}/members/{uid}` | 查询参数 membershipId，uid 为其他成员 |
| 解散群 | DELETE `/{id}` | membershipId。关闭会话并停用全体成员，保留数据库历史 |

群摘要和同步进度在顶层返回可选的 `avatarUrl`，私聊头像仍取 `peer.avatarUrl`。群头像变更会推送 `conversation.changed`，不产生消息、不增加未读数，也不会出现在群文件中。未设置或已删除时省略该字段。详见[群头像接口](FILES.md#群头像)。

群消息沿用单聊的消息、已读和历史接口。成员或群信息发生变化时，WebSocket 推送 conversation.changed，包含 conversationId、membershipId、active。active 为 true 时刷新摘要和成员列表，为 false 时清除对应加入身份的会话缓存。旧通知不得删除重新入群后产生的新身份。退群再加入会生成新 membershipId，已读位置从新加入时开始。

角色权限不足返回 403 / GROUP_FORBIDDEN，过期或不属于本人的加入身份返回 403 / MEMBERSHIP_INVALID。

### 按群 ID 加入与审批

群信息、群会话摘要、同步进度和群邀请中的 `groupId` 是十进制字符串，与该群的 `conversationId` 相同。客户端可在群资料页展示并提供复制。私聊没有 `groupId`。以下接口都需要登录，路径相对 `/api/v1`。

| 操作 | 方法和路径 | 参数与结果 |
| --- | --- | --- |
| 按 ID 查群 | GET `/groups/{groupId}` | 精确匹配。返回 `groupId`、`title`、`joinPolicy`、`joined`，本人有待审申请时另含 `pendingRequestId`。私聊、已解散或不存在的群返回 404 |
| 主动加入 | POST `/groups/{groupId}/join` | 必填 `clientRequestId`（新 UUID），可选 `message` 作为申请留言。返回本次申请，直接加入时包含 `membershipId` |
| 查看我的申请 | GET `/join-requests` | 个人记录按申请编号倒序，含群名、状态和可选审批备注。仅当前仍有效的加入身份返回 `membershipId` |
| 设置加入方式 | PUT `/conversations/{groupId}/join-policy` | 群主或管理员提交自己的 `membershipId` 和 `joinPolicy`，返回更新后的群摘要 |
| 查看本群待审申请 | GET `/conversations/{groupId}/join-requests` | 仅群主和管理员可读。按申请编号升序，含申请人 ID、昵称、可选头像及留言 |
| 处理申请 | PUT `/conversations/{groupId}/join-requests/{joinRequestId}` | 群主或管理员提交自己的 `membershipId`、`decision` 和可选 `remark`。`approve` 通过，`reject` 拒绝 |

建群时也可以传 `joinPolicy`。省略时与升级前已有的群一样，默认采用 `approval`。该设置只控制用户主动加入。群主或管理员发出的邀请仍需受邀人亲自接受。

| joinPolicy | 主动加入的结果 |
| --- | --- |
| `approval` | 返回 `pending`。群主或任一管理员审批即可。通过后为 `approved`，拒绝后为 `rejected` |
| `open` | 立即成为普通成员，返回 `approved` 和新 `membershipId`。开放前请确认[新成员的历史范围](#新成员的历史范围)，默认可见全部历史 |

例如，用户提交 `POST /api/v1/groups/7/join` 的请求体如下。

```json
{
  "clientRequestId": "37deaa56-645c-4024-bf6c-b69ed881bb6f",
  "message": "我是周末读书会的小林"
}
```

假设收到的 `joinRequestId` 是 `"42"`，管理员可向 `PUT /api/v1/conversations/7/join-requests/42` 提交以下内容。拒绝时将 `decision` 改为 `reject`，也可以附上原因。

```json
{
  "membershipId": "461ca5a9-017a-46ac-b6d4-4139a9a7f02d",
  "decision": "approve",
  "remark": "欢迎加入，活动时间见群消息"
}
```

- 留言与备注去除首尾空白后最多 256 个字符，不能含控制字符。申请人能在自己的申请记录中查看备注。待审期间没有群消息、成员列表、群头像或文件访问权。
- 申请列表使用 `items`、`hasMore` 和 `nextCursor`，下一页传 `cursor`，`limit` 默认 30，最多 100。WebSocket 的 `join_request.changed` 仅含 `groupId`、`joinRequestId`、`state`。待审时通知管理人员，处理后也通知申请人。收到事件或重连后刷新对应列表，成功入群还会收到 `conversation.changed`。
- 同一用户同一群只能有一条待审申请。超时重试沿用原编号和留言。换编号重复提交返回 409 / JOIN_REQUEST_PENDING，已入群返回 409 / ALREADY_MEMBER。被拒绝、取消或退群后，如需再次申请请使用新编号。旧请求不会重新激活成员。
- 同一审批人可以重试相同决定和备注。其他人抢先审批、重复修改决定或处理已取消的申请时，返回 409 / JOIN_REQUEST_CLOSED。普通成员没有审批权限。
- 切换到 `open` 时，待审申请转为 `cancelled`，申请人可重新点击直接加入。群解散或本人已接受该群邀请时也会取消待审申请。主动加入成功或管理员作出审批决定后，该用户在此群的旧待处理邀请失效。

### 新成员的历史范围

建群时可传 `historyPolicy`。群主也可随时调用 `PUT /api/v1/conversations/{id}/history-policy`，例如允许新成员回看最近 100 条消息。

```json
{
  "membershipId": "9fcb93fa-6e25-4dfc-8b3a-92ea9c0bf772",
  "historyPolicy": {"mode": "last", "count": 100}
}
```

| historyPolicy | 可见范围 | 入群时已有 250 条消息时的 visibleFromSeq |
| --- | --- | --- |
| `{"mode":"all"}` | 全部历史，默认值 | `"1"` |
| `{"mode":"last","count":100}` | 最近 100 条消息，文本和附件合计。消息不足时可看全部 | `"151"` |
| `{"mode":"none"}` | 仅限入群后产生的消息 | `"251"` |

仅 `last` 需要 `count`，取值为 1 至 2147483647 的 JSON 整数。非法设置返回 400。重复建群沿用原 `clientRequestId` 和原始设置，省略设置等同于 `all`。更改原始参数重试会返回 409。私聊不支持历史设置。

- 直接加入、审批通过或接受邀请时确定本次加入的可见起点。群主修改设置只影响此后加入的成员，包含退群后重入的成员。已加入成员的范围不会随策略或新消息滚动。
- `GET /api/v1/conversations?ids={id}` 和 `GET /api/v1/sync/conversations` 中，`historyPolicy` 表示群当前设置，`visibleFromSeq` 表示本人可读的最早消息序号。收到 `conversation.changed` 后可刷新摘要。
- 首屏用 `GET /api/v1/conversations/{id}/messages`。向前翻页传 `beforeSeq`，向后补拉传 `afterSeq`，两者互斥且排除边界。历史按序号升序返回。群文件列表、下载和缩略图共用消息可见范围。
- 例子中三种设置下的初始 `readSeq` 均为 `"250"`，`unreadCount` 均为 `"0"`。入群前的消息不触发新消息推送。

## 图片、视频与文件

在同意后的私聊或群聊中，先上传原文件，再发送 `type=file` 的消息。通过 `GET /api/v1/files/{fileId}/thumbnail` 按需读取图片和视频缩略图。**本地生成默认关闭**，部署者在 `files.thumbnails.ffmpegPath` 指定 FFmpeg 绝对路径后启用。SharePoint 只读取微软原生缩略图。完整请求、鉴权、配置与限制见[文件与存储指南](FILES.md)。

## 开发与检查

轻量版以一个进程运行。`cmd/tr-chat` 负责命令行、配置文件和进程退出，`internal/config` 解析配置，`internal/app` 组装服务并管理后台任务。其余目录都在 `internal/` 下。

| 目录 | 主要职责 |
| --- | --- |
| `httpapi` | 注册路由，解析请求，检查登录状态，将业务错误映射到 HTTP 响应 |
| `auth`、`user` | 注册与邀请码、设备会话、个人资料和在线状态的可见范围 |
| `conversation`、`message` | 私聊、会话摘要与同步、成员身份、消息发送、历史与已读进度 |
| `group`、`invitation` | 群权限、入群审批与历史范围，以及私聊和群聊邀请的接受或拒绝 |
| `media`、`storage` | 前者处理附件、头像、配额和清理。后者负责本地与 SharePoint 读写及缩略图 |
| `event`、`realtime` | 前者从数据库取出待投递事件。后者维护 WebSocket 连接、在线状态和推送 |
| `store`、`core` | 前者管理 SQLite 连接、事务与查询。后者仅放跨模块的错误类型、UUID 校验和分页规则 |

以发送消息为例，`httpapi` 解析请求后调用 `message.Service.Send`。业务代码通过 `store.DB.WriteEvent` 在同一事务里校验成员身份、写入消息和待投递事件。事务提交后才唤醒 `event`，再由 `realtime` 通知在线设备。涉及多个模块的一次写入共用事务内的 `*query.Queries`，避免嵌套排队。文件上传等耗时操作在事务外完成。

### 本地验证

- 数据层位于 `internal/store`。写入按完整事务串行排队，读取使用独立连接池。迁移文件按三位数字前缀连续递增。修改迁移或查询后用 sqlc 1.31.1 执行 `sqlc generate`，同时提交生成的 `query/`。日常构建无需安装 sqlc。
- `go test ./...` 使用临时数据目录和本机随机端口验证持久化、会话、并发重试与实时通知。另运行 `go vet ./...` 和 `go mod verify`。
- 当前分发器按单实例设计。离线设备和慢连接应通过持久化历史找回消息，推送可能重复。生产上线前仍需完成容量验证、限流与过期记录清理。
