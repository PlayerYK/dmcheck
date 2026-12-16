# 自部署 API 站长指南

[简体中文 README](../README.zh-CN.md) · [English](api.md) · [配置示例](../deploy/dmcheck.env.example) · [OpenAPI](../static/openapi.json)

只想看看请求和结果格式？启动 dmcheck 后打开 [API 示例页](http://localhost:3300/api.html)。模拟在浏览器内完成，无需开启 API，也无需输入 Token。

| 入口 | 默认关闭 | 开放后 |
| --- | --- | --- |
| `/api.html` | 可离线模拟 | 仍是模拟。仅在关闭内测模式且 `API_CONTACT` 有效时显示联系链接 |
| `/admin/tokens` | 404 | 站长用管理员密钥进入，生成、查看记录或撤销 Token |
| `POST /api/v1/check` | 404 | 调用方每次发送本站签发的 Bearer Token |

网页查询和即时预览使用各自的配置。开启批量 API 不会改变访客的使用方式，也不会启用注册、支付或自助领用。

## 1. 首次开启

先确认数据来源允许对外提供哪些后缀的批量查询。`API_TLDS` 和即时预查的 `INSTANT_TLDS` 互不影响。

- `API_TLDS` 留空时，API 和 Token 管理页均关闭。
- 用英文逗号分隔的列表（如 `com,net`）按完整后缀匹配。允许 `uk` 不会自动允许 `co.uk`。
- 只有单独设置 `API_TLDS=*` 才允许所有语法合法的后缀，包括 `co.uk` 等多段后缀。将 `*` 与列表混用不会开放全部后缀。受 WHOIS 和 RDAP 覆盖范围影响，获准查询的域名仍可能返回 `unknown`。

用密码管理器生成并保存独立的管理员密钥，例如 64 个随机十六进制字符。在交互式终端运行以下命令，等提示出现后粘贴密钥。输入不回显，命令只输出一行摘要配置。Python 3 仅用于这一步。

```bash
python3 -c 'import getpass, hashlib
key = getpass.getpass("Admin key > ")
if key:
    print("API_ADMIN_KEY_SHA256=" + hashlib.sha256(key.encode()).hexdigest())'
```

**本机运行**　把输出的 `API_ADMIN_KEY_SHA256=…` 一行粘贴到同一个终端执行。然后在仓库根目录运行以下命令。程序直接读取进程环境变量，`go run .` 不会自动加载 `.env`。

```bash
export API_ADMIN_KEY_SHA256
API_ENABLED=true API_TLDS=com,net go run .
```

**systemd 部署**　将同一行摘要配置和以下设置写入 `/opt/dmcheck/dmcheck.env`，然后运行 `sudo systemctl restart dmcheck`。替换示例邮箱，或将 `API_CONTACT` 留空。也可以填写 HTTPS 私信地址。联系链接对所有访客可见，链接里不要包含密钥。

```env
API_ENABLED=true
API_TLDS=com,net
API_PRIVATE_BETA=false
API_CONTACT=mailto:owner@example.org
API_DB_PATH=data/dmcheck-tokens.sqlite
```

内测时设置 `API_PRIVATE_BETA=true`。API 示例页和常见问题会标明尚未正式开放，示例页也会隐藏联系入口，即使设置了 `API_CONTACT`。此项只控制公开说明，开启接口仍需设置 `API_ENABLED=true`，调用仍需有效 Token。

远程管理使用 HTTPS。参考 [Nginx 配置](../deploy/dmcheck.nginx)，让同机代理通过回环地址访问服务，覆盖 `Host`、`X-Forwarded-Proto`、`X-Real-IP` 和 `X-Forwarded-For`。管理接口只信任来自回环地址的代理头。使用非标准端口时，`Host` 应保留浏览器地址里的端口。限制外部直接访问应用端口，避免在代理日志中记录认证头、Cookie 和请求或响应正文。

## 2. 给调用方发放 Token

1. 申请人私下说明用途，无需账号。站长确认后打开 [本机管理页](http://localhost:3300/admin/tokens?lang=zh) 或自己站点的 `/admin/tokens`，输入管理员密钥原文。摘要只用于服务端配置。
2. 点击「生成 Token」，填写 1 至 80 个字符的备注，例如「工作室网站」。为不同项目分别签发，便于单独撤销。
3. **完整 Token 只显示一次。** 立即复制并私下交付，同时告知本站地址和允许的后缀。复制权限受限时可以手动选择文本。申请人只需拿到调用 Token。
4. 根据备注和末 6 位核对记录。若生成时断网，先检查列表。已生成但未保存完整值时，撤销该条记录后重新签发。撤销立即阻止新调用，无法恢复。

管理会话持续 30 分钟，退出或重启会使会话失效。更换管理员密钥时，更新摘要并重启。同一个数据库中的调用 Token 持续有效，直至站长撤销。

## 3. 验证发放与撤销

可用一枚专门的测试 Token 验证整个流程，无需访问注册局。先在 Bash 中单独执行 `IFS= read -rs DMCHECK_API_KEY`，粘贴测试 Token 并回车。再执行下方命令。远程测试请把地址改成签发站点的 HTTPS 地址。

```bash
DMCHECK_BASE_URL=http://localhost:3300
printf 'Authorization: Bearer %s\n' "$DMCHECK_API_KEY" | \
  curl -i "$DMCHECK_BASE_URL/api/v1/check" -H @- \
    -H 'Content-Type: application/json' \
    --data-raw '{"domains":["bad"]}'
```

这里故意使用缺少后缀的 `bad`。有效 Token 应返回 HTTP 200 和以下结果。刷新管理页可见「最近使用」时间。

```json
{"results":[{"index":0,"domain":"bad","status":"unknown","error":"invalid_domain"}]}
```

在管理页核对测试记录的备注和尾号，确认撤销后再运行同一命令，应返回 HTTP 401。最后执行 `unset DMCHECK_API_KEY`。真实查询示例见 [README](../README.zh-CN.md#自部署批量-api)。

## 4. 判断限流与故障

每次调用都需要有效的 Token。每批按去重前的域名数量计算，上限由 `API_MAX_BATCH` 设置（默认 20，范围 1–20），JSON 请求体最多 8 KiB。

- **默认模式（`API_BATCH_ONLY=false`）**　每个 Token 每分钟补充 30 次请求，域名额度按 `API_DOMAINS_PER_MINUTE` 每分钟补充（默认 60，范围 1–60）。突发上限为 3 次请求和一批域名，最多同时处理 3 次请求。通过认证并取得请求额度后才校验请求体。同批有效且获准查询的域名规范化后去重，每个域名在启动查询时扣一次域名额度。缓存命中不扣域名额度。
- **`API_BATCH_ONLY=true`**　本实例对调用方只限制每批域名数量，取消单个 Token 的请求速率、域名额度和最多 3 个并发请求的限制。鉴权、请求体大小限制和下列保护措施仍生效。

**缓存与查询顺序**　API 和网页搜索会合并同一域名正在进行的摘要查询。启用 Redis 后，双方读写同一份摘要缓存。缓存命中时保留原始 `checked_at`，时间缺失、格式无效或晚于当前时间时重新查询。已注册和保留域名使用 `REGISTERED_CACHE_TTL`，仅当 `AVAILABLE_CACHE_TTL` 大于零时才缓存可注册结果。`unknown` 不写入缓存。Redis 不可用时，API 仍可实时查询。

正式查询确认新状态后，服务用 Redis 单键脚本核对旧值。时间戳无效的记录仍与读取时一致才会被替换。确认可注册且不缓存该状态时，服务会移除这条旧记录。如果 Redis 禁止 `EVAL`，服务会跳过这些旧记录，直到它们自然过期。

缓存未命中时，服务先查配置的 WHOIS 主机。收到空响应时等待 500 毫秒再重试一次。WHOIS 不可用或无法确定状态时改查 RDAP。摘要查询不转查注册商。

**并发与超时**　单个进程最多同时处理 32 个 API HTTP 请求，其中最多 4 批可同时外查。网页手动查询期间，外查并发上限临时降至 2 批，仅影响新批次，已接收的批次继续执行。每批最多同时查询 16 个不同目标。同一 WHOIS 主机上的查询依次执行，网页手动查询优先。整批查询共用 8 秒，到时保留已完成的结果，未完成的域名返回 `timeout`。

**上游限流**　WHOIS 明确提示繁忙、限流，或 RDAP 返回 HTTP 429 时，当前进程暂停向该主机的相应服务发起查询 30 秒。使用同一主机和协议的后缀共享冷却时间。其他服务和缓存仍可用。如果域名因限流无法确定状态，接口返回 HTTP 200，仅受影响的结果标为 `unknown`，错误码为 `upstream_limited`。

| 现象 | 检查与处理 |
| --- | --- |
| 管理页和查询接口均为 404 | 检查启动日志、`API_ENABLED`、摘要格式、有效后缀、限额范围和数据库权限。启动时配置或存储不满足要求，服务只关闭这两类入口 |
| 管理页登录返回 403 或 429 | 403 时检查 HTTPS、浏览器来源、代理主机和端口。每个 IP 最多可连续失败 5 次，之后每分钟恢复 1 次机会 |
| 管理页没有历史记录 | 核对工作目录与 `API_DB_PATH`。新路径可能创建空库。先找回原库，再决定是否补发 |
| 查询返回 401 | 核对签发站点、Bearer 请求头和撤销状态。管理员密钥不能调用查询接口 |
| 查询返回 429 | `API_BATCH_ONLY=false` 时，当前 Token 的速率、域名额度或并发已满。按 `Retry-After` 指定的秒数等待 |
| 查询返回 503 | 并发已满或 Token 存储暂不可用。按 `Retry-After` 重试，持续失败时检查数据库及服务日志 |
| HTTP 200 但有 `upstream_limited` | 等待 30 秒后仅重试受影响的域名 |
| HTTP 200 但有 `unknown` | 根据每项 `error` 排查。先修正无效域名和未开放的后缀，无法判定的结果不能当作可注册 |

## 5. 保留记录与升级

**从 V1.0 升级**　该版本没有开发者 API，也没有需要迁移的 Token。按[服务器升级步骤](../README.zh-CN.md#upgrade-v1-0)更新即可，API 默认保持关闭。下文的旧版迁移仅适用于曾使用过相应配置的中间版本。

- **存储**　内嵌 SQLite 无需另装数据库服务。相对路径按工作目录解析，使用[随附服务文件](../deploy/dmcheck.service)时默认是 `/opt/dmcheck/data/dmcheck-tokens.sqlite`。使用服务用户可写的私有持久化目录，避开 `static/`、`adminui/` 和 `config/`。数据库须为普通文件，建议权限 `0600`。符号链接、组或其他用户有权限的文件会被拒绝。
- **备份**　数据库保存 Token 和签发请求标识的摘要、编号、备注、尾号及时间记录。请保护备份。恢复旧备份可能使后来撤销的 Token 重新有效，恢复对外访问前请核对撤销记录。
- **暂停**　设置 `API_ENABLED=false` 并重启，保留数据库。重新开启并使用同一文件即可恢复原有有效记录。
- **旧版迁移**　移除 `API_ANONYMOUS` 和 `API_TOKEN_SHA256`。当前版本忽略这两项。配置独立管理员密钥，为原调用者重新发放 Token。若要回滚到支持旧配置的版本，还需先清空 `API_TLDS` 和两项旧设置，旧版本可能忽略 `API_ENABLED`。
