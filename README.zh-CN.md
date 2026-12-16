# dmcheck

[English](README.md) · 简体中文 · [更新日志](CHANGELOG.md) · [从 V1.0 升级](#upgrade-v1-0)

**[dmcheck](https://dmcheck.app)** 是可自部署的开源域名查询工具。输入一个关键词即可同时检查多个后缀，也可以在自己的站点开放批量查询 API。

自部署时，即时预查、注册商比价和开发者 API **默认关闭**，站长可分别开启。dmcheck.app 官方 API 仍在内测。

[快速开始](#快速开始) · [API 调用示例](#自部署批量-api) · [站长指南](docs/api.zh-CN.md) · [环境变量](#环境变量) · [部署](#部署)

## 功能

- **输入和预览** — 可输入关键词，也可输入带后缀的名称，例如 `my site.com`。预览会显示词组如何拼接以及输入的后缀。默认查询 15 个后缀，可在浏览器中编辑、排序并保存。
- **可选的即时查询** — 站长配置后，访客可主动开启。输入停顿时，已有结果直接显示在查询表中，按回车补齐其余结果。未命中时仍可照常查询。
- **实时结果** — 按回车或点击查询后，候选域名立即列出，注册状态逐行更新。明确输入的域名置顶并优先调度。查询过程中可以提交新词，连接中断后可以重试未完成的项目。查询完成后，其余结果优先显示可注册的域名。列表区分已注册、注册局保留和未知状态，并在有数据时显示注册日期。
- **按需查看详情** — 打开结果可查看注册商、注册日期、域名服务器、状态码和原始 WHOIS。列表优先返回注册状态，不等待注册商补齐详情。详情抽屉先展示列表结果，再实时查询。网站截图和 favicon 按需加载。
- **注册商比价** — 自部署时可选择开启。报价来自手动更新的参考表，覆盖范围和日期见[比价说明](#注册商跳转和价格比价)。打开比价抽屉可查看美元首年价、已有的续费价、价格来源和注册链接。
- **分享查询结果** — 可先预览紧凑的 PNG，再复制、下载，或在支持的设备上分享。
- **开发者 API** — 默认关闭。站长可在管理页生成和撤销 Token，调用方无需注册。默认按 Token 独立限流。
- **界面** — 网页查询提供 Graphite 和 Carbon 两种主题，支持英语、中文、日语、韩语和西班牙语，并附常见问题。

Go 服务使用注册局 WHOIS 和 IANA 引导的 RDAP，预置了 83 个后缀的 WHOIS 服务器映射。网页查询通过 SSE 逐项返回，按 IP 限流，可选用 Redis 缓存。前端、默认配置和 SQLite 驱动打包在一个二进制文件中。只有开启开发者 API 时才需要保存 Token 数据库。

## 快速开始

### 前置要求

- Go 1.25.6+
- （可选）Node.js 18+，用于运行前端测试或刷新注册商价格参考数据
- （可选）Redis，用于缓存

### 本地运行

```bash
go run .
```

打开[本机首页](http://localhost:3300/zh/)或 [API 示例页](http://localhost:3300/zh/api.html)。默认端口为 `3300`。程序直接读取进程环境变量，`go run .` 不会自动载入 `.env`。

### 构建

```bash
go build -o dmcheck .
./dmcheck
```

从 v1.1.0 源码压缩包构建时，如果缺少 Git 信息，可运行 `APP_VERSION=v1.1.0 ./dmcheck`，或在服务环境变量中设置 `APP_VERSION=v1.1.0`，固定首页 `app-version` 元数据中的版本号。

### 本地测试

```bash
go test -race ./...
node --test scripts/*.test.cjs
go test -run '^$' -bench '^BenchmarkSearch$' -benchtime=1x .
```

基准测试对比当前版本的完整查询、轻量查询和优先查询 `.net` 的轻量模式。测试使用默认后缀列表、实际调度逻辑和模拟的 WHOIS、RDAP 响应，分别报告首条确定状态、`.net` 结果、整批完成的毫秒数及上游调用次数。计时不含 HTTP、Redis 和浏览器渲染。

网页向 `/api/search` 发送 `mode=summary` 开启轻量查询。可选参数 `priority=net` 只会优先调度本批已有的后缀。JSON 保持请求顺序，SSE 每个域名返回一次，正常结束时发送 `done` 事件。不传 `mode` 时执行完整查询。即使命中已注册域名的摘要缓存，也会继续向上游查询注册商、域名服务器等详情。

### 网页查询限制

- 每批最多 100 个去重后的后缀，包含输入框里明确指定的后缀。每批同时查询最多 16 项。网页搜索和详情查询各有 60 秒时限，流式查询中断时可以重试未完成的部分。
- 同一进程最多同时处理 4 个搜索、8 个详情和 8 个即时预览请求。三类请求分别计数。并发已满时返回 503，单个 IP 触发限流时返回 429，均附带 `Retry-After`。预览没有结果或暂时不可用时，页面照常接受手动查询。
- 每个进程独立记录最多 4,096 个访客 IP，记录已满时新增访客暂时共享额度。反向代理应覆盖客户端传入的 `X-Real-IP` 和 `X-Forwarded-For`，并限制对应用端口的直接访问。WHOIS 和 RDAP 单次响应超过 1 MiB 时丢弃，避免使用截断的数据。

## 配置

### 可选的即时查询

`INSTANT_TLDS` 留空时隐藏开关并关闭预查接口。确认来源允许后，按完整后缀配置，例如 `com,co.uk`。用户需主动开启。模式改变后，之前的同意不会自动生效。

- **仅本页**　设置 `REDIS_ADDR=` 并保持 `INSTANT_LIVE=false`。输入时只复用当前页面近期结果，不发域名请求。
- **仅缓存**　连接 Redis 并保持 `INSTANT_LIVE=false`。前端可用同源 JSON 请求 `POST /api/preview`，仅查网页搜索和批量 API 共享的缓存。没有命中则等待用户提交。
- **实时预查**　仅在来源允许时设置 `INSTANT_LIVE=true`。页面同时明确请求实时预查时，每批可外查一个未命中的域名。无重试或注册商转查。外查冷却期间仍可读缓存。已配置的 Redis 不可达时暂停服务端预查，后续读取成功自动恢复，即使启动时 Redis 尚未就绪也不用重启。无 Redis 的部署请设 `REDIS_ADDR=`。

合法关键词至少 3 个字符、停顿 350 毫秒后，预查已选前 3 个后缀中获准的项目。输入完整域名时只预查该域名。回车在原表补齐结果。只有 10 秒内核验的已注册或保留状态可直接沿用。可能可注册的名称仍走手动查询流程，受可注册缓存配置影响。未提交名称不写入服务端共享缓存。请避免在代理和应用日志中记录名称、请求体或密钥。

每批预查限时 2.5 秒。每个 IP 每秒补充 1 次预查请求、每分钟补充 18 个外查域名，突发上限分别为 2 次和 6 个。进程同时只允许 1 个实时预查，每秒补充 1 个外查额度，突发上限 6 个。未确定状态时暂停外查 5 秒，来源明确限制时暂停 30 秒。手动查询优先。

### 自部署批量 API

**API 默认关闭。** 网页搜索、详情和即时查询不需要开发者 Token。站点始终提供 `/api.html` 和 [OpenAPI 说明](static/openapi.json)。示例页只在浏览器里模拟结果，不发送域名，也不接收真实密钥。

**站长**　设置 `API_ENABLED=true`、管理员密钥摘要 `API_ADMIN_KEY_SHA256` 和允许查询的后缀 `API_TLDS`，重启后在 `/admin/tokens` 发放或撤销 Token。可选的 `API_CONTACT` 会在示例页显示联系入口。关闭时管理页和 `POST /api/v1/check` 均返回 404。首次开启、密钥生成、持久化和旧版迁移见[站长指南](docs/api.zh-CN.md)。

**调用方**　私下联系签发站点的站长，取得 Token、站点地址和可查后缀。将 Token 保存在自己的服务端。以下 Bash 示例使用已开启 API 且允许 `com,net` 的本机实例。先单独执行 `IFS= read -rs DMCHECK_API_KEY`，粘贴 Token 并回车。远程调用请改用签发站点的 HTTPS 地址。

```bash
DMCHECK_BASE_URL=http://localhost:3300
printf 'Authorization: Bearer %s\n' "$DMCHECK_API_KEY" | \
  curl -i "$DMCHECK_BASE_URL/api/v1/check" -H @- \
    -H 'Content-Type: application/json' \
    --data-raw '{"domains":["example.com","example.net"]}'
unset DMCHECK_API_KEY
```

- 每批最多提交 `API_MAX_BATCH` 个完整域名（默认 20 个，按去重前计数），请求体最多 8 KiB。结果按输入顺序返回，`index` 从 0 开始。接口不返回报价或原始记录。
- API 和网页搜索会合并同一域名正在进行的摘要查询。启用 Redis 后，双方共享摘要缓存。确定状态附带 `checked_at`，缓存命中时保留原核验时间，不扣域名额度。
- 每批查询共用 8 秒，最多同时查询 16 个不同目标。同一 WHOIS 主机上的查询依次执行。WHOIS 返回空响应时重试一次，仍无法确定状态或没有对应 WHOIS 服务时改查 RDAP。
- HTTP 返回 200 时也要逐项检查结果。WHOIS 或 RDAP 主机明确限流后，仅该服务冷却 30 秒，其他主机仍可查询。冷却结束后可单独重试标有 `upstream_limited` 的域名。即使设置 `API_TLDS=*`，上游覆盖仍有限，不能把 `unknown` 当作可注册。
- 每个 Token 默认每分钟补充 30 次请求和 60 个域名，突发容量为 3 次请求和一批域名，最多同时处理 3 次请求。设置 `API_BATCH_ONLY=true` 后，本实例对所有调用方取消上述按 Token 计算的限制，仍保留每批数量上限、鉴权、超时和过载保护。
- 缺少、无效或已撤销的 Token 返回 401。单个 Token 触发限流返回 429。并发已满或 Token 存储暂不可用时返回 503。遇到 429 或 503，请按 `Retry-After` 指定的秒数等待。

**旧版升级**　V1.0 没有开发者 API，无需迁移 Token。当前版本忽略 `API_ANONYMOUS` 和 `API_TOKEN_SHA256`。曾在中间版本使用这两项设置之一的站点，请按[迁移步骤](docs/api.zh-CN.md#5-保留记录与升级)重新发放 Token。

### 配置文件

| 文件 | 说明 |
| ---- | ---- |
| `config/whois-servers.json` | TLD → WHOIS 服务器映射 |
| `config/default-tlds.json` | 展示给用户的默认 TLD 列表 |
| `config/registrar-prices.json` | 可选注册商链接模板和已配置的 TLD 价格参考；仅在 `REGISTRAR_PRICES_ENABLED=true` 时使用 |

### 注册商跳转和价格比价

设置 `REGISTRAR_PRICES_ENABLED=true` 后，可注册域名会附带 `registration_options`。报价来自手动更新的价格表，按首年注册价从低到高排序，仅供参考。没有报价的后缀会显示注册商跳转链接。最终可注册状态、价格和注册条件以注册商为准。

`config/registrar-prices.json` 的 2026-11-06 快照包含 6 个注册商渠道，其中 4 家提供报价，共覆盖 1,183 个后缀，包括 497 个多段后缀。

| 注册商 | 有报价的后缀数 | 渠道 |
| ------ | -------------: | ---- |
| Cloudflare Registrar | 418 | 比价与注册控制台跳转 |
| Porkbun | 638 | 比价与注册搜索跳转 |
| Dynadot | 816 | 比价与注册搜索跳转 |
| OVHcloud | 900 | 比价与注册搜索跳转，采用国际站美元报价 |
| Namecheap | 0 | 注册搜索跳转 |
| Spaceship | 0 | 注册搜索跳转 |

### 更新注册商价格参考

有需要时手动刷新价格表。先在仓库根目录试跑，检查价格来源和覆盖数量。

```bash
node scripts/update-registrar-prices.mjs --dry-run
```

- 去掉 `--dry-run` 再运行，即可写入 `config/registrar-prices.json`。可用 `--date=YYYY-MM-DD` 指定价格表日期。
- 脚本会抓取 Cloudflare、Porkbun、Dynadot 和 OVHcloud 的官方美元价格。每次刷新时，Cloudflare 和 OVHcloud 的价格行会根据同时有注册价和续费价的报价重新生成。
- 所有来源达到最低行数才会写入价格表。Cloudflare 至少 300 行，Porkbun 至少 100 行，Dynadot 至少 300 行，OVHcloud 至少 600 行。提交生成的文件前，请检查脚本打印的覆盖数量。

### 环境变量

可参考[配置示例](deploy/dmcheck.env.example)。`RATE_LIMIT` 和 `RATE_BURST` 用于网页搜索和详情。即时查询和开发者 API 各自独立计量。

使用 systemd 部署时，把自定义配置放在服务器的 `/opt/dmcheck/dmcheck.env` 中。仓库提供的 `deploy/dmcheck.service` 会通过 `EnvironmentFile` 加载它。此文件只需在服务器上创建一次，请勿提交到仓库。GitHub Actions 不会覆盖它。

Redis 缓存时长设置对新写入的结果生效。调短缓存时长后，已有且带有效 `checked_at` 的记录仍按原时间到期。服务会忽略 V1.0 中缺少该核验时间的缓存记录。

| 变量 | 默认值 | 说明 |
| ---- | ------ | ---- |
| `PORT` | `3300` | HTTP 服务端口 |
| `REDIS_ADDR` | `localhost:6379` | Redis 地址；设为空可禁用 Redis |
| `RATE_LIMIT` | `2` | 网页搜索和详情共用的每 IP 每秒请求补充量 |
| `RATE_BURST` | `5` | 网页搜索和详情共用的每 IP 请求突发容量 |
| `INSTANT_TLDS` | （空） | 允许用户开启预查的完整后缀列表，用英文逗号分隔 |
| `INSTANT_LIVE` | `false` | 允许双重开启后预查一个未命中的域名 |
| `API_ENABLED` | `false` | 启用站长管理页和需要 Token 的开发者 API |
| `API_PRIVATE_BETA` | `false` | API 示例页与 FAQ 显示内测说明并隐藏联系入口，不改变鉴权规则 |
| `API_ADMIN_KEY_SHA256` | （空） | 管理员密钥的 SHA-256 摘要，64 个十六进制字符 |
| `API_TLDS` | （空） | 留空禁用 API。用英文逗号分隔的列表按完整后缀匹配，单独填写 `*` 允许所有语法合法的后缀，含多段后缀 |
| `API_CONTACT` | （空） | API 开放时展示的公开联系方式，支持 `mailto:` 和 `https://` |
| `API_DB_PATH` | `data/dmcheck-tokens.sqlite` | 私有 SQLite 文件，可用相对工作目录的路径或绝对路径 |
| `API_BATCH_ONLY` | `false` | 对所有 API 调用方取消单个 Token 的请求速率、域名额度和并发限制 |
| `API_MAX_BATCH` | `20` | 每批原始输入数量上限，1–20。按 Token 限流时也用作域名突发容量 |
| `API_DOMAINS_PER_MINUTE` | `60` | 单个 Token 每分钟补充的域名额度，1–60。仅在 `API_BATCH_ONLY=false` 时生效 |
| `AVAILABLE_CACHE_TTL` | `0` | 可注册域名的缓存时长。`0` 表示不缓存这类结果 |
| `REGISTERED_CACHE_TTL` | `2160h` | 已注册和保留域名的缓存时长上限，默认为 90 天。即使上限低于 1 小时也会生效。`0` 关闭这两类缓存 |
| `CACHE_TTL` | （空） | 仅在未设置 `AVAILABLE_CACHE_TTL` 时作为可注册域名的缓存时长 |
| `REGISTRAR_PRICES_ENABLED` | `false` | 从 `config/registrar-prices.json` 启用注册商跳转和价格比价 |
| `GA_ID` | （空） | Google Analytics Measurement ID；留空表示禁用 |
| `SITE_URL` | `https://dmcheck.app` | 公开站点地址，用于页面规范链接（含 `/privacy.html` 和 `/tos.html`）、`/robots.txt` 和 `/sitemap.xml` |
| `APP_VERSION` | 构建信息 | 可选固定版本号，写入 `app-version` 元数据；留空时使用构建/git metadata |

## 项目结构

```text
├── main.go              # 入口、路由和中间件
├── seo.go               # 站点地址、robots.txt、站点地图和法律页面
├── lookup.go            # 查询调度、请求合并和取消
├── whois.go             # WHOIS 查询与解析
├── rdap.go              # RDAP 引导和查询
├── handlers.go          # 网页搜索与域名详情
├── preview.go           # 即时查询与上游冷却
├── ratelimit.go         # 网页 IP 限流和并发保护
├── developer_api.go     # 批量查询 API
├── developer_limits.go  # 独立 Token 额度和过载保护
├── admin_routes.go      # 管理页路由与联系入口
├── token_admin.go       # 站长会话、签发与撤销
├── token_store.go       # SQLite 持久化
├── adminui/             # 站长管理页
├── CHANGELOG.md         # 中英文更新日志
├── docs/                # 中英文 API 站长指南
├── config.go            # 配置和环境变量加载
├── config/
│   ├── whois-servers.json
│   ├── default-tlds.json
│   └── registrar-prices.json
├── scripts/
│   └── update-registrar-prices.mjs
├── static/
│   ├── index.html       # 主页面
│   ├── app.js           # 前端逻辑 + i18n
│   ├── api.html         # 离线 API 示例
│   ├── openapi.json     # 开发者接口说明
│   ├── faq.html         # 常见问题
│   ├── style.css
│   ├── lang/            # 翻译文件
│   │   ├── en.json
│   │   ├── zh.json
│   │   ├── ja.json
│   │   ├── ko.json
│   │   └── es.json
│   ├── tos.html
│   ├── privacy.html
│   └── legal.css
└── deploy/              # systemd、环境变量文件和 nginx 配置
```

## 部署

<a id="upgrade-v1-0"></a>

### 从 V1.0 升级到 v1.1.0

**V1.0 的 systemd 服务文件不会读取 `/opt/dmcheck/dmcheck.env`。** GitHub Actions 只替换二进制文件并重启服务。即使使用自动部署，也要在服务器上更新服务配置。

1. 备份当前程序和配置，保留 `data/` 目录及 `config/` 下的自定义文件。运行 `sudo systemctl cat dmcheck`，检查服务文件和通过 `systemctl edit` 添加的覆盖配置。
2. 保留已有的 `/opt/dmcheck/dmcheck.env`。如果文件不存在，按[示例](deploy/dmcheck.env.example)创建，权限设为 `0600`。将原有 `Environment=` 中的端口、Redis 地址、限流等自定义值按 `KEY=value` 格式合并进去。`SITE_URL` 填写自己的公开站点地址，例如 `https://example.org`。
3. 检查 Redis 缓存时长。V1.0 统一使用 `CACHE_TTL`（默认 `5m`）。升级后该项只控制可注册域名。显式设置的 `AVAILABLE_CACHE_TTL` 优先，模板中为 `0`（关闭）。已注册和保留域名改用 `REGISTERED_CACHE_TTL`（默认上限 `2160h`，即 90 天）。若原来设置了 `CACHE_TTL=10m`，要保留各类结果的 10 分钟上限，请将两个新变量都设为 `10m`。
4. 参照[新版服务文件](deploy/dmcheck.service)，在现有服务文件或覆盖配置的 `[Service]` 段中加入 `EnvironmentFile=-/opt/dmcheck/dmcheck.env`。移除已迁入环境变量文件的重复 `Environment=` 项，保留其余服务设置。

手动升级时，先为服务器构建 v1.1.0，将可执行文件上传为 `/opt/dmcheck/dmcheck.new` 并确保有执行权限。然后在 VPS 上运行以下命令。若 GitHub Actions 已部署新版程序，跳过第一行。

```bash
sudo mv /opt/dmcheck/dmcheck.new /opt/dmcheck/dmcheck
sudo systemctl daemon-reload
sudo systemctl restart dmcheck
sudo systemctl is-active dmcheck
```

访问首页，并确认 `/robots.txt` 中的站点地图链接指向自己的域名。

### 1. VPS 前置要求

- Ubuntu 20.04+，并已安装 Nginx
- 域名 DNS A 记录指向 VPS IP
- （可选）Redis，用于缓存

### 2. 首次服务器初始化

以下示例使用 `deployer` 服务用户。仅首次安装时复制环境变量模板。升级时保留原有环境变量和 `data/` 目录，避免覆盖站长配置或丢失 Token 记录。

```bash
# 在 VPS 上运行，当前目录应包含仓库提供的 deploy/ 模板
sudo mkdir -p /opt/dmcheck
sudo chown deployer:deployer /opt/dmcheck
if ! sudo test -e /opt/dmcheck/dmcheck.env; then
  sudo install -o deployer -g deployer -m 0600 deploy/dmcheck.env.example /opt/dmcheck/dmcheck.env
fi
```

在开发机的仓库根目录构建并上传。以下命令适用于 Linux amd64 服务器，使用自动部署时可跳过。

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dmcheck .
scp dmcheck deployer@your-vps:/opt/dmcheck/
```

回到 VPS 安装并启动 systemd 服务。

```bash
sudo cp deploy/dmcheck.service /etc/systemd/system/dmcheck.service
sudo systemctl daemon-reload
sudo systemctl enable dmcheck
sudo systemctl start dmcheck
```

### 3. Nginx + HTTPS

将 [Nginx 模板](deploy/dmcheck.nginx) 和命令中的 `dmcheck.app` 换成自己的域名，同步设置 `SITE_URL`。模板包含 `www` 跳转，使用时请确保两个域名都指向服务器并由证书覆盖。站长远程登录需要 HTTPS 和同机回环代理，详见[站长指南](docs/api.zh-CN.md)。

```bash
# 复制 HTTP-only 配置并启用
sudo cp deploy/dmcheck.nginx /etc/nginx/sites-available/dmcheck
sudo ln -s /etc/nginx/sites-available/dmcheck /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx

# 签发证书，certbot 会自动向 Nginx 写入 SSL 配置
sudo apt install certbot python3-certbot-nginx
sudo certbot --nginx -d dmcheck.app -d www.dmcheck.app
```

检查两个域名的 HTTPS 访问及 `www` 跳转。确认代理转发原始主机、协议和客户端 IP，再开放站长管理页。

### 4. GitHub Actions 自动部署

`main` 是默认分支。每次推送到 `publish` 时，`.github/workflows/deploy.yml` 会自动构建并部署。首页的 `app-version` 元数据记录当前构建版本。

在 GitHub 仓库的 Settings → Secrets → Actions 中配置部署凭证。

| Secret | Value |
| ------ | ----- |
| `VPS_HOST` | 你的 VPS IP 或主机名 |
| `VPS_PORT` | SSH 端口；如果不是 22 才需要改 |
| `VPS_USER` | `deployer` |
| `VPS_SSH_KEY` | SSH 私钥 |

[部署工作流](.github/workflows/deploy.yml)只上传 `linux/amd64` 二进制文件并重启服务。systemd 服务文件、`/opt/dmcheck/dmcheck.env` 和默认数据库 `/opt/dmcheck/data/dmcheck-tokens.sqlite` 均由站长在服务器上管理。重启后站长需重新验证，原有 Token 和撤销记录随数据库保留。

### 5. VPS 环境变量

将示例中的 `SITE_URL` 换成自己的站点地址。以下示例启用比价，保持 API 关闭。如需开放 API，请按[站长指南](docs/api.zh-CN.md)在同一文件中加入 API 设置。

```bash
sudo nano /opt/dmcheck/dmcheck.env
```

```env
RATE_LIMIT=5
RATE_BURST=10
REGISTERED_CACHE_TTL=2160h
REGISTRAR_PRICES_ENABLED=true
GA_ID=
SITE_URL=https://example.org
# 留空时使用构建/git 生成的版本号。
APP_VERSION=
```

保存文件后重启服务。

```bash
sudo systemctl daemon-reload
sudo systemctl restart dmcheck
```

## 致谢

- [IANA](https://data.iana.org/rdap/dns.json) — RDAP bootstrap 数据
- [rdap.org](https://rdap.org) — RDAP 查询 fallback
- [screenshot.domains](https://screenshot.domains) — 网站截图
- [favicon.im](https://favicon.im) — 网站 favicon
- 注册价格参考来自 [Cloudflare](https://pricing.registrar.cloudflare.com/)、[Porkbun](https://porkbun.com/products/domains/)、[Dynadot](https://www.dynadot.com/domain/prices) 和 [OVHcloud](https://www.ovhcloud.com/en/domains/tld/)

## 贡献

关于添加翻译、WHOIS 服务器和提交 pull request 的说明，请查看 [CONTRIBUTING.md](CONTRIBUTING.md)。

## License

[AGPL-3.0](LICENSE)
