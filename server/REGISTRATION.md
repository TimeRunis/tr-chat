# TR Chat Light 注册与邀请码操作指南

[返回服务端说明](README.md)

服务端通过启动配置决定谁可以自主注册。客户端先读取当前模式，再显示注册表单。注册成功只创建账号，设备登录沿用已有的会话接口。

## 1. 选择注册方式

以下命令在 `server` 目录下运行，Windows 示例使用 PowerShell。Linux 可将 `.\bin\tr-chat.exe` 换成 `./bin/tr-chat`。如果没有可执行程序，先按[本地运行说明](README.md)构建。

平时修改可执行文件旁的 `config.json`，将 `registration` 设置成下表中的模式，再重启。其他参数见[配置文件和局域网访问](README.md#配置文件和局域网访问)。

| 模式 | 临时覆盖配置的 PowerShell 启动命令 | Flutter 与 Vue 3 界面 |
| --- | --- | --- |
| invite（默认） | `.\bin\tr-chat.exe serve -registration invite` | 显示注册入口，邀请码必填 |
| open | `.\bin\tr-chat.exe serve -registration open` | 显示注册入口，隐藏邀请码字段 |
| closed | `.\bin\tr-chat.exe serve -registration closed` | 隐藏自主注册入口，提示联系部署管理员 |

也可以在启动服务的终端设置环境变量。以下示例在当前 PowerShell 会话中关闭自主注册。

```powershell
$env:TR_CHAT_REGISTRATION = 'closed'
.\bin\tr-chat.exe serve
```

- 配置优先级依次为 `-registration`、`TR_CHAT_REGISTRATION`、配置文件的 `registration`。模板默认使用 `invite`。只接受表中的三个小写值。无法识别的值会阻止服务启动。
- 先用 Ctrl+C 停止原服务，再用新配置启动。模式不写入数据库。服务重启后，邀请码的次数、到期时间和撤销记录保留。
- 切到 open 后，即使客户端仍带有邀请码，注册也不会扣除次数。切到 closed 后，即使持有有效邀请码也无法自主注册。切回 invite 后，仍在有效期内且有剩余次数的码可以继续使用。
- 三种模式都可在服务器上执行 `.\bin\tr-chat.exe add-user -account alice -name Alice`，按提示输入密码。该命令不消耗邀请码。群主、群管理员的权限仅在各自群内有效，不提供远程发码或修改注册模式的接口。

## 2. 创建、查询和撤销邀请码

服务可以保持运行。在另一个终端执行管理命令，确保使用同一份配置和数据目录。例如服务通过 `serve -config D:\Chat\config.json` 启动，管理命令也应加 `-config D:\Chat\config.json`。修改 `invite.uses` 或 `invite.ttl` 仅影响以后创建的码。

```powershell
# 默认单次，7 天内有效
.\bin\tr-chat.exe invite-create

# 可注册 5 个账号，24 小时内有效
.\bin\tr-chat.exe invite-create -uses 5 -ttl 24h

# 查看编号、原码、状态、已用次数与到期时间
.\bin\tr-chat.exe invite-list

# 按提示输入原码，核对有效编号，不消耗次数
.\bin\tr-chat.exe invite-check

# 确认需要撤销时，按提示输入编号
$id = Read-Host '要撤销的邀请码 ID'
.\bin\tr-chat.exe invite-revoke -id $id
```

`-uses` 必须是正整数。`-ttl` 至少 1 秒，可用 `30m`、`24h`、`168h` 等时长，7 天写作 `168h`。到期时间按 UTC 显示。

**注册时使用 26 位原码。** 可以复制创建命令输出的 `CODE=` 后面的字符，也可以从 `invite-list` 中复制状态为 `active` 的 `CODE` 列。编号 `ID` 仅用于管理。数据库的 `code_digest` 是 64 位十六进制 SHA-256 摘要，填入注册表单会返回 `INVITE_FORMAT`，不会扣除次数。请勿将含有原码的列表发到群里、工单或日志中。

| CODE 列 | 说明 |
| --- | --- |
| 26 位字符 | 新版生成的原码。是否能注册还取决于状态和当前注册模式 |
| `[legacy]` | 旧库仅存摘要，无法还原。持有原码的人仍可在有效期内使用。原码遗失时可另建新码，按需撤销旧码 |
| `[unavailable]` | 密钥缺失、不匹配或密文损坏。先核对数据目录和密钥备份，仍可用手中的原码执行 `invite-check` |

首次创建新版邀请码时，程序在数据目录生成 `invite.key`。SQLite 保存 SHA-256 摘要和 AES-256-GCM 加密的原码。本机管理命令用密钥显示原码，注册只校验摘要。请限制数据目录的访问权限，妥善备份密钥和数据库。恢复备份时应使用配套的密钥。丢失密钥后，新生成的密钥无法解密之前的数据。

| 列表状态 | 含义 |
| --- | --- |
| active | 尚未到期，仍有可用次数 |
| exhausted | 允许的注册次数已用完 |
| expired | 已到期 |
| revoked | 管理员已撤销。重复撤销同一个编号不会改变首次撤销时间 |

成功创建一个账号扣一次。账号重复、字段不合法或数据库事务回滚均不扣次数。两个请求同时争用最后一个名额时，最多一个成功。撤销或过期不会删除已注册的账号。

## 3. 客户端接口

两个接口均无需登录。下面使用本机示例地址 `http://127.0.0.1:8080`。对外部署应使用同域 HTTPS。POST 请求的 Content-Type 为 `application/json`。

### 查询模式

`GET /api/v1/registration` 返回 HTTP 200。客户端根据 data.mode 选择表单。建议在打开注册页时再次获取，避免沿用上次启动时的模式。

```json
{
  "data": { "mode": "invite" },
  "requestId": "6bd9a19e-bf6a-4695-a744-309e72f70e73"
}
```

### 创建账号

`POST /api/v1/register` 的字段如下。请求体上限为 128 KiB，额外字段会被拒绝，客户端不能在请求中指定模式或角色。

| 字段 | 必填 | 规则 |
| --- | --- | --- |
| account | 是 | 去除首尾空白、Unicode NFC 规范化、ASCII 字母转小写后唯一。输入与规范化结果各不超过 128 个 UTF-8 字节，规范化结果不能为空或包含控制字符 |
| password | 是 | 至少 8 个 Unicode 码点，最多 1,024 个 UTF-8 字节。密码原样使用，服务端用 Argon2id 加盐散列存储 |
| displayName | 否 | 去除首尾空白后最多 256 个 UTF-8 字节，不能包含控制字符。省略或留空时使用规范化账号 |
| inviteCode | invite 模式必填 | 使用 CODE 列的 26 位字符。忽略大小写、空白及常见零宽字符，也接受带 `CODE=` 前缀的原码。open 模式可省略 |

邀请码模式的请求体示例中，密码和邀请码都应替换为实际输入。

```json
{
  "account": "alice",
  "displayName": "小林",
  "password": "<用户输入的密码>",
  "inviteCode": "<创建命令返回的 CODE>"
}
```

成功返回 HTTP 200，userId 使用字符串。响应没有登录令牌，也不会自动建立设备会话。

```json
{
  "data": { "userId": "42", "displayName": "小林" },
  "requestId": "4280772d-dd4c-4520-8cdd-623f3949eb17"
}
```

随后调用 `POST /api/v1/session`，提交 account、password、deviceName、deviceType 和可选 clientVersion。手机、桌面、平板和网页每类允许一个有效登录。详见[四类设备登录](README.md#四类设备登录)。

### 错误处理

错误响应包含 code、message 和 requestId。客户端按 code 判断下一步，排查时可提供 requestId。

| HTTP 状态 | code | 客户端处理 |
| --- | --- | --- |
| 400 | INVALID_REQUEST | 检查 JSON、账号、名称或密码格式 |
| 400 | INVITE_REQUIRED | 显示邀请码输入框并提示填写 |
| 400 | INVITE_FORMAT | 提示用户使用 CODE 列中的 26 位原码，勿填 64 位摘要 |
| 403 | INVITE_INVALID | 邀请码不存在、已过期、已撤销或次数用尽。提示申请新码 |
| 403 | REGISTRATION_CLOSED | 刷新注册状态并提示联系部署管理员 |
| 403 | ORIGIN_REJECTED | 检查浏览器 HTTPS 来源与代理转发的 Host 是否一致 |
| 409 | ACCOUNT_EXISTS | 账号已存在。若上次请求超时，先尝试登录确认结果 |
| 503 | SERVICE_BUSY | 按 Retry-After 指定的秒数稍后重试 |

如果首次提交后网络中断，原账号可能已经创建并消耗最后一次邀请码。优先用刚才的账号密码登录确认结果，避免重复申请新码。

## 4. PowerShell 联调

以下示例适用于 PowerShell 7。先启动服务，在另一个终端执行。密码通过交互提示输入，开放模式自动省略邀请码。请使用尚未注册的测试账号。示例只输出注册结果和登录后的用户编号。

```powershell
$base = 'http://127.0.0.1:8080/api/v1'
$mode = (Invoke-RestMethod -Uri "$base/registration").data.mode
if ($mode -notin @('open', 'invite')) { throw '当前不可自主注册' }

$account = Read-Host '账号'
$password = Read-Host '密码（至少 8 个字符）' -MaskInput
$body = @{ account = $account; password = $password }
if ($mode -eq 'invite') { $body.inviteCode = Read-Host '邀请码' -MaskInput }

try {
    $registered = Invoke-RestMethod -Method Post -Uri "$base/register" -ContentType 'application/json; charset=utf-8' -Body ($body | ConvertTo-Json)
    $registered.data
    $login = @{ account = $account; password = $password; deviceName = 'PowerShell'; deviceType = 'desktop' }
    $session = Invoke-RestMethod -Method Post -Uri "$base/session" -ContentType 'application/json; charset=utf-8' -Body ($login | ConvertTo-Json)
    $session.data.userId
} finally {
    $password = $body = $login = $session = $null
}
```

## 5. 升级与排查

- 首次打开旧库时自动迁移到 v10。v4 引入邀请码密文，v5 增加私聊申请与入群邀请，v6 增加群历史范围和群文件索引，v7 增加个人头像及四类登录限制，v8 增加群头像，v9 增加入群申请和审批，v10 增加消息编辑与撤回。从 v6 或更早版本升级后需重新登录。从 v7、v8 或 v9 升级时保留现有登录和头像。注册邀请码仍保留原有次数。升级前建议停服并备份完整数据目录。
- 如果创建的码立即不可用，先核对服务启动日志中的配置文件、数据目录及客户端服务器地址，再运行 `invite-check` 和 `invite-list`，确认编号、状态和服务器时间。
- 启用 open 会允许所有能访问服务的人创建账号。公网部署应配置 HTTPS、请求频率限制和监控。应用已限制并行密码散列任务数量，尚未提供按来源地址的注册频率限制。
