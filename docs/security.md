# 安全与合规

## 凭证

- 账号凭证保存在 `auths/workbuddy-<uid>.json`，内容是**明文** access token、refresh token 与账号信息。拿到这个文件就等于拿到了账号。
- token 刷新时以 `0600` 权限原子写回；`login.sh` 首次落盘遵循当前 umask，建议手动 `chmod 600 auths/*.json`。
- 容器默认以非 root 用户运行。
- 用了[代理池](proxy.md)时，代理地址（含用户名密码）存在 `data/proxies.json`（`0600`）。面板里显示的地址密码打了码；代理页的「导出」和账号池的「导出凭证」（绑了代理的号带 `proxy_url`）会带上完整地址和密码，导出的文件和凭证一样要保管好。
- 外部设备令牌（`X-Device-Token`）可通过 `upstream.device_token_file`（单文件或按号目录）或鉴权推送接口（`PUT /panel/api/device_token`、`PUT /panel/api/accounts/{uid}/device_token`）注入。推送令牌仅驻留进程内存、绝不落盘，支持可选 `ttl_seconds` 到期失效，且任何状态接口与日志均只输出脱敏前缀、绝不回显完整正文；网关本体不内置、不下载任何闭源采集组件，完整接入规范见[外部设备令牌接入](device-token.md)。
- `.gitignore` 已排除 `auths/`、`data/`、`backups/`、`config.json`、`*.key`、`*.pem`、`*.env`，不要手动把它们加进版本库。

## 网络暴露

- 服务默认监听 `:7863`，只提供 HTTP，没有内置 TLS。
- **`api_key` 为空时不鉴权**。自动生成的配置会填好随机密钥；手写配置时请自己设置。
- 给别人用请在面板「密钥」页建[客户端密钥](api.md#客户端密钥)，不要把 `api_key` 发出去：客户端密钥只能调 `/v1/*`，登不了面板，可以单独停用、限额、限模型。客户端密钥的原文存在 `data/api_keys.json`（`0600`），面板里随时能复制，所以 `api_key` 为空时面板谁都能打开、能看到这些原文，建了客户端密钥就一定要设 `api_key`。
- 样例配置 `config.example.json` 里的 `api_key` 是公开的占位值 `test_key`，从它复制出的配置部署前务必改掉；程序自动生成的配置用的是随机密钥。
- 公网部署请放在 HTTPS 反向代理（Nginx、Caddy 等）之后，并在反代上做访问限流；只在本机或内网使用时可以直接运行。
- 用了代理池时，网关会经各个代理向第三方查出口 IP（默认 `ip-api.com`、`ipify`，地址可以在代理页换），默认每个代理每小时一次，见[出口 IP](proxy.md#出口-ip)。
- 除了访问 WorkBuddy 上游，网关每 6 小时还会向 `raw.githubusercontent.com` 发一个 GET，读取本仓库的更新日志用于[更新提醒](panel.md#更新提醒)，不带任何本机信息；不希望联网检查可把 `panel.update_check` 设为 `false`。
- 网关启动后立即读取并每 15 分钟向 `raw.githubusercontent.com` 发一个普通 GET 读取本仓库的 `docs/announcements.json` 用于[全局公告](panel.md#全局公告)（主源失败、超时、非 200 HTTP、超过 256 KiB、非法 JSON、`schema_version` 不匹配或无缓存时意外返回 304 时自动回退至 `cdn.jsdelivr.net` 镜像）；重定向仅允许 HTTPS（禁止 HTTPS→HTTP 降级），仅携带 `If-None-Match` ETag，不发送任何本机版本、账号或用量数据，目标筛选全部在本地完成。不希望联网拉取可将 `panel.announcements` 设为 `false`。公告不设独立签名校验，信任前提为到 `raw.githubusercontent.com` / `cdn.jsdelivr.net` 的 HTTPS 传输，并受 256 KiB 文件上限、100 条有效公告上限及粗粒度 `check_error`（避免泄露内部代理或 DNS 信息）约束；公告 Markdown 中的原始 HTML 标签会按纯文本转义显示（在 CSP 下绝不执行），并禁止脚本与非 `https:` 外部链接。
- [一键更新](panel.md#一键更新)只在面板里点了才会下载：地址固定是本仓库的 GitHub Release，版本必须是检查到的、比本机新的版本，安装包要和同一 Release 的 `checksums.txt` 对得上，重定向只跟 `https`。拿到面板密钥的人能做的只是把网关换成本仓库发布过的版本，或退回程序自带的版本。新程序放在数据目录的 `bin/` 下并会被执行，数据目录不要让其他人可写。

## 日志

- 终端日志只含请求序号、模型、状态码、UID 前 8 位、耗时与 token 数，不读取 `Authorization` 头，不含任何 token 或 `api_key` 明文。
- 请求归档只记元数据，不记提示词与响应正文；失败的请求另记回给客户端的错误消息（最多 200 字），其中可能带上游错误原文和请求 ID。
- 调用来源（IP、User-Agent）属于个人信息，可用 `logging.request_client_info` 关闭。
- 代理的 IP 不进日志：没起名字的代理名字就是「IP:端口」，日志里一律遮成 `<IP>`；面板里照常显示。
- 运行日志的任务、系统两个频道默认按天落盘到 `data/runtime-logs/`（保留 30 天）。内容就是面板「运行日志」里的那些行，和终端日志同一来源：有账号昵称和 UID、签到与冷却记录、上游报错原文，不含 token 和 `api_key`。不想留可在「配置 → 日志留存」关掉或改短保留天数，见[日志留存](configuration.md#日志留存)。

## 使用边界

- 本项目是 WorkBuddy 的**非官方**网关，上游接口均为逆向所得的非公开接口。
- 仅限管理**你自己的**账号，在本机或私有环境使用。
- 不得共享、转售、违规分发，严禁批量注册账号做 API 业务、二次加壳或捆绑卡密售卖，详见 README 的[使用声明](../README.md#使用声明)。
- 使用目标平台的账号做 API 网关涉及其服务条款与账号风险，作者不对账号封禁、条款违约或任何使用后果负责。
- **权利方通知与下架响应**：如相关权利方认为本仓库的任何内容侵犯合法权益，请通过本仓库 [GitHub Issues](https://github.com/yreidev/workbuddy2api-panel/issues)、[GitHub Security Advisory](https://github.com/yreidev/workbuddy2api-panel/security/advisories) 或 [GitHub 官方 DMCA 通道](https://docs.github.com/zh/site-policy/content-removal-policies/dmca-takedown-policy) 提交说明，核实后将第一时间移除对应内容或下线仓库。
