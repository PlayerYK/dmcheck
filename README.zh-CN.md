# dmcheck

语言：[English](README.md) | 简体中文

**[dmcheck.app](https://dmcheck.app)** 可以免费批量查询多个后缀下的域名是否可注册，并比较可注册域名的注册商报价。

## 功能

- **输入和预览** — 可输入关键词，也可输入带后缀的名称，例如 `my site.com`。预览会显示词组如何拼接以及输入的后缀。默认查询 15 个后缀，可在浏览器中编辑、排序并保存。
- **实时结果** — 按回车或点击查询后，候选域名立即列出，注册状态逐行更新。明确输入的域名置顶并优先调度。查询过程中可以提交新词，连接中断后可以重试未完成的项目。查询完成后，其余结果优先显示可注册的域名。列表区分已注册、注册局保留和未知状态，并在有数据时显示注册日期。
- **按需查看详情** — 打开结果可查看注册商、注册日期、域名服务器、状态码和原始 WHOIS。列表优先返回注册状态，不等待注册商补齐详情。详情抽屉先展示列表结果，再实时查询。网站截图和 favicon 按需加载。
- **注册商比价** — 可注册域名有报价时，线上会在结果旁显示最低首年价。打开比价抽屉可查看美元首年价、已有的续费价、价格来源和注册链接。
- **分享查询结果** — 可先预览紧凑的 PNG，再复制、下载，或在支持的设备上分享。
- **界面** — 提供 Graphite 和 Carbon 两种主题、独立的 FAQ，以及英语、中文、日语、韩语和西班牙语。

Go 服务使用注册局 WHOIS 和 IANA 引导的 RDAP，预置了 83 个后缀的 WHOIS 服务器映射。结果通过 SSE 实时返回，服务按 IP 限流，可选用 Redis 缓存。前端和默认配置随单个二进制文件部署。

## 快速开始

### 前置要求

- Go 1.25.6+
- （可选）Node.js 18+，用于刷新注册商价格参考数据
- （可选）Redis，用于缓存

### 本地运行

```bash
go run .
```

服务默认启动在 `http://localhost:3300`。

### 构建

```bash
go build -o dmcheck .
./dmcheck
```

### 本地查询测试

```bash
go test -race ./...
node --test scripts/*.test.cjs
go test -run '^$' -bench '^BenchmarkSearch$' -benchtime=1x .
```

基准测试对比当前版本的完整查询、轻量查询和优先查询 `.net` 的轻量模式。测试使用默认后缀列表、实际调度逻辑和模拟的 WHOIS、RDAP 响应，分别报告首条确定状态、`.net` 结果、整批完成的毫秒数及上游调用次数。计时不含 HTTP、Redis 和浏览器渲染。

网页向 `/api/search` 发送 `mode=summary` 开启轻量查询。可选参数 `priority=net` 只会优先调度本批已有的后缀。JSON 保持请求顺序，SSE 每个域名返回一次，正常结束时发送 `done` 事件。不传 `mode` 时沿用完整查询。

## 配置

### 配置文件

| 文件 | 说明 |
| ---- | ---- |
| `config/whois-servers.json` | TLD → WHOIS 服务器映射 |
| `config/default-tlds.json` | 展示给用户的默认 TLD 列表 |
| `config/registrar-prices.json` | 可选注册商链接模板和已配置的 TLD 价格参考；仅在 `REGISTRAR_PRICES_ENABLED=true` 时使用 |

### 注册商跳转和价格比价

自部署默认只查询域名可用性。设置 `REGISTRAR_PRICES_ENABLED=true` 后，可注册域名会附带 `registration_options`。比价采用后缀参考价，按首年注册价从低到高排序。没有报价的后缀会显示注册商跳转链接。最终价格和注册条件以注册商为准。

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

所有运行时环境变量都在 `config.go` 中统一读取，并保存到全局 `AppConfig`。其他模块应从 `AppConfig` 读取配置，不要直接调用 `os.Getenv`。

使用 systemd 部署时，建议把覆盖项集中放在服务器侧文件 `/opt/dmcheck/dmcheck.env` 里。仓库提供的 `deploy/dmcheck.service` 会通过 `EnvironmentFile` 加载它。这个文件不会提交到仓库，也不会被 GitHub Actions 自动部署；请在服务器上创建一次，或把本地私有副本安全复制过去。

| 变量 | 默认值 | 说明 |
| ---- | ------ | ---- |
| `PORT` | `3300` | HTTP 服务端口 |
| `REDIS_ADDR` | `localhost:6379` | Redis 地址；设为空可禁用 Redis |
| `RATE_LIMIT` | `2` | 每个 IP 每秒允许的请求数 |
| `RATE_BURST` | `5` | 限流器突发容量 |
| `AVAILABLE_CACHE_TTL` | `0` | 可注册域名结果缓存时间；`0` 表示禁用可注册结果缓存 |
| `REGISTERED_CACHE_TTL` | `2160h` | 已注册/保留域名的最大缓存时间；到期前会刷新已注册域名 |
| `CACHE_TTL` | （空） | `AVAILABLE_CACHE_TTL` 的旧版别名 |
| `REGISTRAR_PRICES_ENABLED` | `false` | 从 `config/registrar-prices.json` 启用注册商跳转和价格比价 |
| `GA_ID` | （空） | Google Analytics Measurement ID；留空表示禁用 |
| `SITE_URL` | `https://dmcheck.app` | 用于渲染 SEO metadata 的 canonical 站点地址 |
| `APP_VERSION` | 构建信息 | 可选固定版本号，展示在 UI 中；留空时使用构建/git metadata |

## 项目结构

```text
├── main.go              # 入口、路由和中间件
├── lookup.go            # 查询调度、请求合并和取消
├── whois.go             # WHOIS 查询与解析
├── rdap.go              # RDAP 引导和查询
├── handlers.go          # HTTP handlers（搜索、WHOIS API）
├── ratelimit.go         # 基于 IP 的限流器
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

### 1. VPS 前置要求

- Ubuntu 20.04+，并已安装 Nginx
- 域名 DNS A 记录指向 VPS IP
- （可选）Redis，用于缓存

### 2. 首次服务器初始化

```bash
# 创建应用目录和服务器侧环境变量文件
sudo mkdir -p /opt/dmcheck
sudo chown deployer:deployer /opt/dmcheck
sudo install -m 0644 deploy/dmcheck.env.example /opt/dmcheck/dmcheck.env
sudo chown deployer:deployer /opt/dmcheck/dmcheck.env

# 本地构建并上传，或交给 GitHub Actions
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dmcheck .
scp dmcheck your-user@your-vps:/opt/dmcheck/

# 安装 systemd 服务
sudo cp deploy/dmcheck.service /etc/systemd/system/dmcheck.service
sudo systemctl daemon-reload
sudo systemctl enable dmcheck
sudo systemctl start dmcheck
```

### 3. Nginx + HTTPS

```bash
# 复制 HTTP-only 配置并启用
sudo cp deploy/dmcheck.nginx /etc/nginx/sites-available/dmcheck
sudo ln -s /etc/nginx/sites-available/dmcheck /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx

# 签发证书，certbot 会自动向 Nginx 写入 SSL 配置
sudo apt install certbot python3-certbot-nginx
sudo certbot --nginx -d dmcheck.app
```

Certbot 会修改 Nginx 配置，添加 SSL 监听、HTTP→HTTPS 跳转，并配置自动续期。

### 4. GitHub Actions 自动部署

`main` 是默认分支。每次推送到 `publish` 时，`.github/workflows/deploy.yml` 会自动构建并部署。站点页脚和 `app-version` 元数据会显示正在运行的构建版本。

在 GitHub 仓库中添加以下 secrets（Settings → Secrets → Actions）：

| Secret | Value |
| ------ | ----- |
| `VPS_HOST` | 你的 VPS IP 或主机名 |
| `VPS_PORT` | SSH 端口；如果不是 22 才需要改 |
| `VPS_USER` | `deployer` |
| `VPS_SSH_KEY` | SSH 私钥 |

流程：`git push origin publish` → GitHub Actions 构建 `linux/amd64` 二进制 → `scp` 到 VPS → `systemctl restart dmcheck`。该 workflow 只部署二进制，不会上传或覆盖 `/opt/dmcheck/dmcheck.env`。

### 5. VPS 环境变量

编辑 systemd 加载的环境变量文件。这是服务器侧持久文件，不是提交到仓库的文件：

```bash
sudo nano /opt/dmcheck/dmcheck.env
```

```env
RATE_LIMIT=5
RATE_BURST=10
REGISTERED_CACHE_TTL=2160h
REGISTRAR_PRICES_ENABLED=true
GA_ID=G-XXXXXXXXXX
SITE_URL=https://dmcheck.app
# 留空时使用构建/git 生成的版本号。
APP_VERSION=
```

然后执行：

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
