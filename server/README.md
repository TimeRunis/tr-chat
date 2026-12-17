# TR Chat Light 服务端

[快速开始](../README.md#快速开始) · [注册与邀请码](REGISTRATION.md) · [文件与存储](FILES.md) · [接口约定](#接口约定) · [私聊](#删除私聊与重新添加好友) · [群聊](#群聊与权限)

## 配置文件和局域网访问

首次执行 `serve` 或管理命令时，程序在可执行文件旁按[配置模板](cmd/tr-chat/config.example.json)创建 `config.json`。文件使用 UTF-8，支持 `//` 行注释。修改后重启服务。命令行参数优先于环境变量，环境变量优先于文件。

| 配置项 | 命令行参数 | 环境变量 | 默认值或用途 |
| --- | --- | --- | --- |
| 配置文件路径 | `-config` | `TR_CHAT_CONFIG` | 显式指定时文件须已存在 |
| `addr` | `serve -addr` | `TR_CHAT_ADDR` | `0.0.0.0:8080`，HTTP 和 WebSocket 共用 |
| `dataDir` | `-data` | `TR_CHAT_DATA` | `data`，存放数据库、邀请码密钥和上传暂存文件 |
| `registration` | `serve -registration` | `TR_CHAT_REGISTRATION` | `invite`，也支持 `open` 和 `closed` |
| `invite.uses` | `invite-create -uses` | `TR_CHAT_INVITE_USES` | 每个新码可用次数，默认 1，须为正整数 |
| `invite.ttl` | `invite-create -ttl` | `TR_CHAT_INVITE_TTL` | 新码有效期，默认 `168h`，至少 1 秒 |

- **网络**　默认监听全部 IPv4 网卡。仅限局域网时可绑定内网 IP 并限制来源网段。仅限本机时使用 `127.0.0.1:8080`。
- **反向代理**　服务端提供明文 HTTP 和 WS。公网和浏览器接入使用同源 HTTPS 和 WSS。代理须保留 `Host`，将 `/ws/v1` 以 HTTP/1.1 转发，并传递 `Upgrade` 和 `Connection` 升级头。
- **数据目录**　配置文件中的相对 `dataDir` 以配置文件目录为准，命令行和环境变量中的相对路径以当前工作目录为准。每份数据只运行一个服务进程。
- **升级**　先停服，备份配置、完整数据目录和外置附件目录。服务和管理命令首次打开旧库时都会自动迁移，旧程序可能无法读取升级后的数据库。`version` 或 `--version` 可单独查看程序版本。
- **存储**　`files` 控制[上传目录、大小限制、配额与传输方式](FILES.md#1-配置存储)。`GET /healthz` 只检查服务和数据库，远端状态参见[启动时检查 SharePoint](FILES.md#启动时检查-sharepoint)。

## 接口约定

下文 HTTP 接口均相对 `/api/v1`。JSON 请求使用 `Content-Type: application/json`。成功响应含 `data` 和 `requestId`，错误响应含 `code`、`message` 和 `requestId`。

- ID、消息序号和未读数使用字符串。`membershipId` 标识本人本次加入会话的身份。需要该字段的写操作中，DELETE 通过查询参数传递，其他操作通过 JSON 传递。
- `clientRequestId`、`clientMessageId` 和 `clientUploadId` 使用小写标准 UUID。同一请求重试时沿用原编号与参数。
- 分页默认 30 条，`limit` 上限 100。`hasMore=true` 时，将 `nextCursor` 传给下一页的 `cursor`。消息历史和变更使用各自的序号参数。

## 四类设备登录

`POST /session` 提交 `account`、`password`、`deviceName`、`deviceType` 和可选的 `clientVersion`。设备名非空，最多 200 个 UTF-8 字节，版本号最多 64 个。账号创建见[注册接口](REGISTRATION.md#3-客户端接口)。

| `deviceType` | 鉴权方式 |
| --- | --- |
| 手机 `mobile`、桌面 `desktop`、平板 `tablet` | 在 HTTP 请求和 WebSocket 握手中使用 `Authorization: Bearer <token>` |
| 网页 `web` | 同源 HTTPS，使用 Secure、HttpOnly Cookie。后续写请求通过 `X-CSRF-Token` 提交登录或查询会话返回的 `csrfToken` |

带 `Origin` 或 `X-Session-Mode: cookie` 的登录请求可省略类型，服务端按 `web` 处理。声明原生类型会返回 400。原生端必须声明设备类型。

每种类型只保留一个有效登录，有效期 7 天。同类新登录会撤销旧凭证并断开旧连接。`GET /session` 返回当前用户、`deviceSessionId`、`deviceType`、可选的 `clientVersion` 和 `expiresAt`。`401 SESSION_EXPIRED` 表示需重新登录。`DELETE /session` 仅退出当前设备。

## 消息与会话

WebSocket 连接路径为 `/ws/v1`。收到 `session.ready` 后同步会话。消息通过 HTTP 发送，WebSocket 推送 `message.created`、`message.edited`、`message.recalled`、`message.file_invalidated` 和 `read.updated`。

| 接口 | 请求与结果 |
| --- | --- |
| `GET /conversations` | 按最近活动时间倒序返回摘要。可用 `ids` 按逗号分隔查询最多 100 个会话，不能与 `cursor` 同用 |
| `GET /sync/conversations` | 返回各会话的成员身份、可见范围、消息序号、变更序号和已读进度 |
| `POST /conversations/{id}/messages` | 提交 `membershipId`、`clientMessageId`。文本用 `type=text` 和 `text`，正文最多 16 KiB。[附件](FILES.md#3-上传发送与下载)用 `type=file` 和 `fileId`。[发送收藏表情](FILES.md#发送和识别表情)用 `type=sticker` 和 `stickerId` |
| `POST /conversations/{id}/messages/forward` | [转发附件](FILES.md#转发附件)到目标会话。提交 `sourceFileId`（原消息的 `file.fileId`）、目标会话的 `membershipId` 和新的 `clientMessageId`。返回普通文件消息 |
| `GET /conversations/{id}/messages` | 默认返回最新一页，按消息序号升序排列。向前翻页传 `beforeSeq`，向后补拉传 `afterSeq`，两者互斥且不含边界 |
| `PUT /conversations/{id}/read` | 提交 `membershipId` 和 `readSeq`，返回已读位置和未读数 |

## 编辑与撤回消息

以下路径相对 `/conversations/{id}/messages`。只能操作当前可见的消息，无时间限制。用户可编辑自己的文本、撤回自己的消息。代撤回权限见[群聊与权限](#群聊与权限)。

| 操作 | 方法与后缀 | 参数 |
| --- | --- | --- |
| 编辑文本 | `PATCH /{messageId}` | `membershipId`、`text`，可传当前 `changeSeq` 作为 `expectedChangeSeq` |
| 撤回消息 | `POST /{messageId}/recall` | `membershipId` |
| 补拉变更 | `GET /changes` | `afterChangeSeq`、`limit`，按变更序号升序返回，排除起点 |

编辑和撤回返回最新消息，原 `messageId` 和 `seq` 不变。相同内容重试不增加变更序号。

- 编辑后返回 `editedAt`。版本冲突返回 `409 MESSAGE_CHANGED`，省略版本时最后一次写入生效。编辑附件或已撤回消息返回 `409 MESSAGE_NOT_EDITABLE`，越权返回 `403 MESSAGE_FORBIDDEN`。
- 撤回后保留 `type=recalled` 占位和 `recalledAt`、`recalledBy`，`text` 为空字符串，`file=null`。撤回消息不计入未读数，附件停止提供下载。

### 多设备同步

新增消息按 `latestSeq` 和 `afterSeq` 补拉。编辑、撤回和附件失效使用独立递增的 `latestChangeSeq`，不改变会话排序。

[附件丢失或到期](FILES.md#附件清理)时，`message.file_invalidated` 携带当前 `membershipId` 和完整的 `message`。原消息的 `file.isInvalid` 变为 `true`，缺省为 `false`。消息序号、编辑时间和未读数保持不变。

1. 重连后记录本次同步返回的 `latestChangeSeq`。从上次完成同步的变更序号请求 `/changes`，首次从 0 开始。
2. 将 `nextCursor` 作为下一页 `afterChangeSeq`，全部处理完成后再保存本次目标序号。同一消息只返回最新状态，序号可能跳跃。
3. 推送可能重复。核对 `membershipId` 后按 `messageId` 合并消息，仅应用数值更大的 `changeSeq`。

## 个人头像与在线状态

| 接口 | 用途 |
| --- | --- |
| `GET /users/{uid}` 或 `GET /users?account={account}` | 查询 `userId`、`displayName` 和可选的 `avatarUrl`、`online` |
| `PATCH /users/me` | 修改本人 `displayName`，去除首尾空白后非空，最多 256 个 UTF-8 字节，禁止控制字符 |
| `POST /users/me/avatar/uploads` | [上传或替换个人头像](FILES.md#个人头像)，完成后返回个人资料 |
| `GET /users/{uid}/avatar` | 登录后按资料中的 `avatarUrl` 获取当前头像，失效返回 404 |
| `DELETE /users/me/avatar` | 删除本人头像，可重复执行 |

昵称或头像变更时，本人收到 `profile.changed`，共同会话成员收到 `conversation.changed`。

任一设备存在已认证的 WebSocket 连接即为在线。服务端每 30 秒发送一次心跳，响应超时为 5 秒。仅本人、已确认好友和共同群成员可见 `online`，其他情况省略该字段。

`presence.changed` 包含 `userId` 和 `online`，仅在状态切换时推送。离线期间的变化不补发，重连后从私聊摘要的 `peer.online` 或群成员列表刷新。

## 私聊申请与入群邀请

私聊申请和入群邀请共用收件箱，均需受邀人确认。

| 接口 | 参数与结果 |
| --- | --- |
| `POST /conversations` | 提交 `kind=direct`、`peerId` 和 `clientRequestId`。已是好友时返回会话摘要，否则返回申请状态、`invitationId`、`inviteeId` 和 `conversationId` |
| `POST /conversations/{id}/invitations` | 群主或管理员提交 `membershipId`、`userId`。已有待处理邀请时复用编号，已在群内返回 `409 ALREADY_MEMBER` |
| `GET /invitations` | 收件箱按编号升序分页，含申请类型、状态、会话、邀请人和创建时间。群邀请另有 `groupId` 和 `title` |
| `PUT /invitations/{invitationId}` | 受邀人提交 `decision=accept` 或 `decline`，同意后返回 `accepted` 和本人的 `membershipId` |

- 双向私聊申请合并为一条 `pending` 记录，由 `inviteeId` 对应的用户决定。确认前不能收发消息或上传附件。
- `invitation.changed` 包含 `invitationId` 和 `state`。同一决定可以重试，决定冲突或邀请失效返回 `409 INVITATION_CLOSED`。拒绝后重新申请需使用新编号。
- 群解散、邀请人退群或失去管理权限时，相关待处理邀请取消。

### 删除私聊与重新添加好友

`DELETE /conversations/{id}/direct?membershipId={membershipId}` **解除好友关系并清空双方云端消息，重新添加也无法恢复。** 成功返回 `conversationId`、`membershipId` 和 `active=false`。同一身份可重复删除。群聊或无效身份返回 `403 MEMBERSHIP_INVALID`。

| 删除后 | 发起删除的一方 | 对方 |
| --- | --- | --- |
| 会话列表与同步 | 移除该会话 | 保留只读会话和对方资料 |
| 历史与变更列表 | 返回 404 | 返回空列表 |
| 旧附件和缩略图 | 返回 404 | 返回 404 |
| `conversation.changed` | `active=false` | `active=true`、`readOnly=true` |

- **对方保留本地对话。** 服务端只通知对方关系变为只读，不推送删除指令或逐条撤回。`lastMessage=null`、未读数为 0、`readSeq=latestSeq`、`visibleFromSeq=latestSeq+1` 均不要求清除本地缓存。原件和未完成上传由[后台清理](FILES.md#附件清理)。
- 双方不能继续发送、编辑、撤回或上传。只读方写入返回 `403 CONVERSATION_READ_ONLY`，私聊摘要省略 `peer.online`。共同群聊不受影响。只读方可自行删除该会话并取消待处理申请。
- 重新添加须使用新 `clientRequestId` 发起申请。对方同意后沿用 `conversationId`，双方获得新 `membershipId`，只能拉取新消息。`seq` 和 `changeSeq` 继续递增。

## 群聊与权限

`POST /conversations` 建群，提交 `kind=group`、`clientRequestId` 和 `title`（1 至 100 个字符）。可选 `memberIds`（受邀人 ID 字符串数组）、`joinPolicy` 和 `historyPolicy`。创建者为群主，受邀人同意后成为普通成员。群聊的 `groupId` 与 `conversationId` 相同。

| 操作 | 群主 `owner` | 管理员 `admin` | 成员 `member` |
| --- | --- | --- | --- |
| 收发消息、查看历史、群文件和成员列表 | 可 | 可 | 可 |
| 编辑本人文本、撤回本人消息 | 可 | 可 | 可 |
| 撤回其他普通成员的消息 | 可 | 可 | 否 |
| 撤回其他管理员的消息 | 可 | 否 | 否 |
| 修改群名和头像、邀请成员、移除普通成员 | 可 | 可 | 否 |
| 设置加入方式、审批入群申请 | 可 | 可 | 否 |
| 任免管理员、解散群、设置新成员历史范围 | 可 | 否 | 否 |
| 自行退群 | 否 | 可 | 可 |

管理操作使用 **操作者本人** 的 `membershipId`。移除管理员前须先撤销其管理权限。群主不能被降级或移除。权限不足返回 `403 GROUP_FORBIDDEN`，身份失效返回 `403 MEMBERSHIP_INVALID`。

| 接口 | 操作 |
| --- | --- |
| `GET /conversations/{id}/members` | 按群主、管理员、普通成员依次返回，同一角色按 `userId` 升序排列。包含 `displayName`、`role` 和 `membershipId` |
| `GET /conversations/{id}/files` | 按 `category` 查询[群文件](FILES.md#群文件列表) |
| `PATCH /conversations/{id}` | 提交 `title` 修改群名 |
| `POST /conversations/{id}/avatar/uploads` | [上传或替换群头像](FILES.md#群头像)，完成后返回群摘要 |
| `GET /conversations/{id}/avatar` | 通过群摘要中的 `avatarUrl` 获取当前头像 |
| `DELETE /conversations/{id}/avatar` | 删除群头像 |
| `PUT /conversations/{id}/members/{uid}/role` | `role=admin` 任命管理员，`role=member` 撤销 |
| `DELETE /conversations/{id}/members/{uid}` | 移除普通成员 |
| `POST /conversations/{id}/leave` | 本人退群，返回 `active=false` |
| `DELETE /conversations/{id}` | 群主解散群聊，停用所有成员，保留数据库历史 |

群信息或成员变化时推送 `conversation.changed`，包含 `conversationId`、`membershipId` 和 `active`。退群后重新加入会生成新 `membershipId`，旧身份的通知只适用于旧身份。

### 按群 ID 加入与审批

`joinPolicy` 默认 `approval`。申请初始状态为 `pending`，群主或管理员审批后变为 `approved` 或 `rejected`。`open` 允许直接加入，返回 `approved` 和 `membershipId`。两种模式下，邀请入群均需受邀人同意。

| 接口 | 参数与结果 |
| --- | --- |
| `GET /groups/{groupId}` | 返回 `groupId`、`title`、`joinPolicy`、`joined` 和可选的 `pendingRequestId`。私聊、已解散或不存在的群返回 404 |
| `POST /groups/{groupId}/join` | 提交 `clientRequestId` 和可选留言 `message` |
| `GET /join-requests` | 按编号倒序返回本人的申请、状态和审批备注。仅有效身份返回 `membershipId` |
| `PUT /conversations/{groupId}/join-policy` | 提交 `membershipId` 和 `joinPolicy` |
| `GET /conversations/{groupId}/join-requests` | 管理人员按编号升序查看待审申请，含申请人资料和留言 |
| `PUT /conversations/{groupId}/join-requests/{joinRequestId}` | 提交 `membershipId`、`decision` 和可选备注 `remark`。`approve` 通过，`reject` 拒绝 |

- 留言和备注去除首尾空白后最多 256 个字符，不能含控制字符。待审期间不能访问群消息、成员列表、群头像或文件。
- 每人每群最多一条待审申请。待审时换编号重复申请返回 `409 JOIN_REQUEST_PENDING`，已入群返回 `409 ALREADY_MEMBER`。同一审批人可重试相同决定和备注，决定冲突或申请失效返回 `409 JOIN_REQUEST_CLOSED`。
- 切换为 `open`、群解散或接受邀请时，相关待审申请转为 `cancelled`。拒绝、取消或退群后再次申请需用新编号。主动入群或审批完成后，该用户在此群的旧待处理邀请失效。
- `join_request.changed` 包含 `groupId`、`joinRequestId` 和 `state`。待审时通知管理人员，处理后也通知申请人。

### 新成员的历史范围

建群时可指定 `historyPolicy`。群主也可通过 `PUT /conversations/{id}/history-policy` 提交 `membershipId` 和 `historyPolicy`。策略只影响后续加入或重新加入的成员。

| `historyPolicy.mode` | 可见范围 |
| --- | --- |
| `all`（默认） | 全部历史 |
| `last` | 入群前最近 `count` 条消息及入群后的消息。仅此模式需要 `count`，取值为 1 至 2147483647 的整数 |
| `none` | 仅限入群后的消息 |

`visibleFromSeq` 是成员加入时确定的最早可见序号。群文件、下载和缩略图遵循同一范围。初始 `readSeq` 为入群时的 `latestSeq`，历史消息不计入未读数，也不触发新消息推送。

## 图片、视频与文件

附件和头像统一先[申请上传地址](FILES.md#申请地址)，按返回的传输方式上传。磁盘使用后端中转，SharePoint 默认直传直下。详见[断点续传](FILES.md#顺序分片和断点续传)、[下载](FILES.md#断点下载)与[缩略图](FILES.md#4-图片和视频缩略图)。

保存聊天图片到[收藏表情](FILES.md#收藏表情)后，原附件过期或撤回不影响收藏。默认每人 100 个，每个最多 1 MB，可批量取消。

## 开发与检查

在 `server` 目录运行 `go test ./...`、`go vet ./...` 和 `go mod verify`。修改 `internal/store` 的迁移或查询后，使用 sqlc 1.31.1 运行 `sqlc generate` 并提交生成的 `query/` 文件。
