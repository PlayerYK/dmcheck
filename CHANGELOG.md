# Changelog · 更新日志

## v1.1.0 · 2026-12-16

### Faster search, instant previews and a self-hosted API

- **Search** — Type a name such as `studio.co.uk` to check that domain first. The results table shows registration status as it arrives. Open a row for the full record, or save the results as a PNG.
- **Instant previews** — When enabled, previews appear in the same table as you type. Press Enter to finish the search. Operators can use cached results alone or allow a limited live preview.
- **Developer API** — Check up to 20 domains per request with `POST /api/v1/check`. Operators can issue and revoke tokens, choose allowed suffixes and configure limits. The [playground](https://dmcheck.app/api.html) simulates requests locally.
- **Reliability** — Web and API searches share in-flight summary lookups and optional Redis caching. If WHOIS is inconclusive, the service tries RDAP. Rate limits pause the affected host and protocol for 30 seconds while other services continue.
- **Self-hosting** — Full searches preserve registration details after a cache hit. Registered-domain cache lifetimes respect the configured maximum. The sitemap, robots file and canonical URLs use the configured site address.

Instant previews, registrar price comparisons and the API are **off by default**. Price comparisons use a manually updated reference table. Check final availability and prices with a registrar. The hosted API on dmcheck.app remains in private beta.

**Upgrading from V1.0** — Review the [systemd and cache changes](README.md#upgrade-v1-0) before replacing your binary. See the [operator guide](docs/api.md) for self-hosted API setup.

### 查询提速、即时预览与自部署 API

- **域名查询**　输入 `studio.co.uk` 等完整域名时优先查询该域名。注册状态逐行显示，点开可看完整记录，也可以把查询结果保存为 PNG。
- **即时预览**　开启后，输入时即可在同一张表中看到已有结果，按回车查完其余后缀。站长可选择只读缓存，或允许少量实时预查。
- **开发者 API**　通过 `POST /api/v1/check` 每批最多查询 20 个域名。站长可以发放和撤销 Token、选择后缀、设置额度。[示例页](https://dmcheck.app/zh/api.html)仅在浏览器内模拟请求。
- **查询稳定性**　网页和 API 合并同一域名正在进行的摘要查询，并可共享 Redis 缓存。WHOIS 无法确认时会尝试 RDAP。遇到限流，只暂停受影响主机的相应服务 30 秒。
- **自部署修复**　完整查询不再因命中摘要缓存而缺少注册商等详情。已注册域名的缓存时长遵守配置上限。站点地图、robots 文件和页面规范链接使用站长配置的站点地址。

即时预览、注册商比价和 API **默认关闭**。比价数据来自手动更新的参考表，最终可注册状态和价格以注册商为准。dmcheck.app 官方 API 仍在内测。

**从 V1.0 升级**　替换程序前，请先查看 [systemd 和缓存配置变更](README.zh-CN.md#upgrade-v1-0)。如需自建 API，请参阅[站长指南](docs/api.zh-CN.md)。
