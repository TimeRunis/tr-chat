# 注册与邀请码

[服务端配置](README.md#配置文件和局域网访问) · [设备登录](README.md#四类设备登录)

## 1. 选择注册方式

修改 `config.json` 的 `registration` 后重启服务。也可用 `serve -registration` 或环境变量 `TR_CHAT_REGISTRATION` 覆盖。切换模式保留已有账号、登录会话和邀请码状态。

| 模式 | 自主注册条件 |
| --- | --- |
| `invite`（默认） | 需要有效邀请码。每成功注册一个账号扣一次，失败不扣次数 |
| `open` | 允许自主注册，提交邀请码也不扣次数 |
| `closed` | 关闭自主注册，持有邀请码也无法注册 |

所有模式都支持在服务器上运行 `add-user -account <账号> -name <昵称>`。昵称可省略，密码按终端提示输入。手动创建账号不消耗邀请码。

`open` 允许所有能访问服务的人注册。公网部署时请在反向代理上限制注册请求频率。

## 2. 创建、查询和撤销邀请码

在程序所在目录执行 `.\tr-chat.exe <子命令>`（Windows）或 `./tr-chat <子命令>`（Linux）。管理命令可在服务运行期间执行，须指向同一份配置和数据目录。

| 子命令 | 用途 |
| --- | --- |
| `invite-create` | 创建邀请码。`-uses` 指定可用次数，`-ttl` 指定有效期。默认值取自 `invite.uses` 和 `invite.ttl` |
| `invite-list` | 查看编号、原码、状态、使用次数和到期时间（UTC） |
| `invite-check` | 按提示输入原码，核对有效性和编号，不扣次数 |
| `invite-revoke -id <编号>` | 撤销指定邀请码，可重复执行。已注册的账号不受影响 |

**注册使用 `CODE=` 后的 26 位原码**，也可从 `invite-list` 中复制状态为 `active` 的 `CODE` 列。`ID` 仅用于管理，`code_digest` 是摘要，两者都不能用于注册。请勿在日志中记录原码。

- `active` 表示可用。`exhausted`、`expired`、`revoked` 分别表示次数用完、已过期、已撤销。
- `CODE` 列显示 `[legacy]` 表示数据库仅存摘要。`[unavailable]` 表示密钥缺失、不匹配或密文损坏。已有原码仍可用 `invite-check` 核验。
- 首次创建邀请码时，程序在数据目录生成 `invite.key`，用于解密数据库中的原码。备份和恢复时须保留配套密钥。限制数据目录和备份的访问权限。
- 新码无法使用时，核对服务地址、配置文件、数据目录和服务器时间，再运行 `invite-check` 和 `invite-list`。

## 3. 客户端接口

注册接口无需登录。`GET /api/v1/registration` 返回 `data.mode`。`POST /api/v1/register` 接收 JSON，请求体上限为 128 KiB，拒绝未知字段。

| 字段 | 必填 | 规则 |
| --- | --- | --- |
| `account` | 是 | 去除首尾空白、规范化为 Unicode NFC 并将 ASCII 字母转小写后唯一。原值与规范化结果各不超过 128 个 UTF-8 字节，结果不能为空或包含控制字符 |
| `password` | 是 | 至少 8 个 Unicode 码点，最多 1,024 个 UTF-8 字节。按原值使用 Argon2id 加盐散列存储 |
| `displayName` | 否 | 去除首尾空白后最多 256 个 UTF-8 字节，不能包含控制字符。留空时使用规范化账号 |
| `inviteCode` | `invite` 模式必填 | 接受 26 位原码或带 `CODE=` 前缀的原码，忽略大小写、空白及常见零宽字符 |

注册成功返回 HTTP 200，`data` 包含字符串 `userId` 和 `displayName`。登录需另行调用 `POST /api/v1/session`。注册请求超时后可先尝试登录，确认账号是否已创建。

### 错误处理

| HTTP | `code` | 原因或处理方法 |
| --- | --- | --- |
| 400 | `INVALID_REQUEST` | 检查 JSON、账号、昵称和密码格式 |
| 400 | `INVITE_REQUIRED` | 缺少邀请码 |
| 400 | `INVITE_FORMAT` | 邀请码格式错误，请使用原码 |
| 403 | `INVITE_INVALID` | 邀请码不存在、已过期、已撤销或次数用尽 |
| 403 | `REGISTRATION_CLOSED` | 自主注册已关闭 |
| 403 | `ORIGIN_REJECTED` | 核对浏览器 HTTPS 来源和代理转发的 `Host` |
| 409 | `ACCOUNT_EXISTS` | 账号已存在 |
| 503 | `SERVICE_BUSY` | 按 `Retry-After` 指定的秒数重试 |
