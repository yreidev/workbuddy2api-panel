# 更新日志

本文件记录每个版本面向使用者的变更，格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循[语义化版本 2.0.0](https://semver.org/lang/zh-CN/)：

- 主版本号：配置、接口或部署方式出现不兼容的改动，升级需要手动处理；
- 次版本号：向下兼容地新增功能；
- 修订号：向下兼容的问题修正。

条目按「新增 / 变更 / 弃用 / 移除 / 修复 / 安全」分组。面板的更新提醒读的就是这份文件，发版规则见[发版与版本号](releasing.md)。

## [1.16.3-beta.7] - 2027-01-02

预发布测试版，在 `1.16.3-beta.6` 的基础上修复 `/v1/responses` 流式入口在纯思考无可见正文场景下漏发终态事件的问题，并升级三项存在可达漏洞的网络与压缩 Go 依赖。本版 Responses 终态补齐逻辑已通过本地假上游单测覆盖，真实长上下文纯思考场景的线上表现尚未实测（未确认），按规范先发预发布版供 `prerelease` 通道验证；完全向下兼容 `1.16.2` 与此前 `1.16.3-beta.*` 版本，无新增或变更配置项，原有账号凭证、代理池、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.3-beta.7`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.2`；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 修复

- **修复 `/v1/responses` 纯思考流漏发终态事件导致 Codex 误判断流并反复重试的问题**：当上游在长上下文压缩或高思考档位下仅输出思考内容（`reasoning_content`）、无可见正文与工具调用，但已给出明确结束原因（`stop`、`length`、`max_tokens` 或 `content_filter`）时，网关在流收尾阶段自动补齐带递增序号、已闭合思考输出与用量统计的 `response.completed` 或 `response.incomplete` 事件；若上游未给出结束原因即异常断流，则维持不伪造终态（真实长上下文纯思考场景的线上表现尚未实测，未确认）。

### 安全

- **升级核心网络与压缩 Go 依赖，清零 `govulncheck` 检出的可达漏洞**：将 `golang.org/x/net` 升至 `v0.65.0`、`github.com/andybalholm/brotli` 升至 `v1.3.0`、`github.com/klauspost/compress` 升至 `v1.21.0`（并同步更新相关 `golang.org/x/*` 传递依赖），修复 `GO-2026-7051`、`GO-2026-6888`、`GO-2026-6865`、`GO-2026-6617`、`GO-2026-6612`、`GO-2026-6611`、`GO-2026-6610` 与 `GO-2026-6603` 共 8 条可达安全漏洞。

## [1.16.3-beta.6] - 2027-01-02

预发布测试版，在 `1.16.3-beta.5` 的基础上为 Trae Code（`traecode:cn`）通道新增用户消息图片输入与原生 Agent V5 识图支持，并按目录 `multimodal.enable` 逐模型透出视觉能力元数据。本版包含上游图片资源上传协议扩展，社区已在国内个人号实测通过基础识图与 V5 全模型文本／工具调用回归，国际版／企业号与维护者本地独立复测仍未确认，按规范先发预发布版供 `prerelease` 通道验证；完全向下兼容 `1.16.2` 与此前 `1.16.3-beta.*` 版本，无新增或变更配置项，原有账号凭证、代理池、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.3-beta.6`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.2`；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- **Trae Code 通道支持用户消息 base64 图片输入、原生 Agent V5 三步资源上传与目录视觉元数据**：按模型目录 `display_contact_config.multimodal.enable` 在 `/v1/models` 与面板元数据中逐模型透出 `supports_images` 与 `input_modalities`（如 `Doubao-Seed-Code`、`MiniMax-M3`、`Qwen3.7-Plus` 标为支持图片，`GLM-5.2`、`DeepSeek-V4-Pro` 保持纯文本）；OpenAI、Anthropic Messages 与 Responses 三条协议入口的用户消息 base64 图片（`png`/`jpeg`/`jpg`/`webp`/`gif`，单张 ≤ 8MB、单次 ≤ 4 张）经统一桥接后通过官方三步资源上传接口取得 `image_id` 附带至 V5 对话，历史轮旧图在上下文中以 `[图片]` 占位，同账号按 SHA-256 缓存 30 分钟；当前轮 `http(s)://` 远程图、超限图与工具结果／非用户消息带图前置返回 400（不静默丢图、不误触发选号与账号冷却），上传阶段严格校验目标地址并保留 401/403、代理路由错误与取消语义（[#62](https://github.com/yreidev/workbuddy2api-panel/issues/62)），详见[多平台上游](multi-platform.md)与[官方客户端对照](official-client.md#新增平台的协议依据与验收边界)。

## [1.16.3-beta.5] - 2027-01-02

预发布测试版，在 `1.16.3-beta.4` 的基础上为外部设备令牌（`X-Device-Token`）新增可选实机设备画像覆盖能力，让实机供票场景下的登录、会话上报、对话请求头与桌面遥测硬件信息与真实设备保持同源一致。本版包含上游设备标识与硬件画像覆盖改动，真实国内版账号结合实机供票的线上回归尚未实测（未确认），按规范先发预发布版供 `prerelease` 通道验证；完全向下兼容 `1.16.2` 与此前 `1.16.3-beta.*` 版本（不传新字段维持原有模拟派生），无新增或变更配置项，原有账号凭证、代理池、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.3-beta.5`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.2`；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- **外部设备令牌（`X-Device-Token`）支持附带可选实机设备画像覆盖与面板脱敏自检**：面板推送接口（`PUT /panel/api/device_token`、`PUT /panel/api/accounts/{uid}/device_token`）、单文件／按号目录 JSON 与登录环境变量 JSON 统一支持顶层平铺字段与嵌套 `device` 对象，可按需附带 `device_id`、`channel_device_id`、`machine_id`、`device_name`、`platform_version`（支持 `"11"`／`"15.6"` 或 `"windows/11"`／`"macos/15.6"`，自动反推平台并校验冲突）、`arch`（`arm64`／`x64`）、`os_version`、`cpu_model`、`cpu_cores`、`memory_gb`，统一作用于登录、会话上报、对话 SDK 头与桌面遥测；未填字段按生效平台自动一致派生，推送到期、清除或命中超期硬作废后立即回退原画像且不写脏磁盘凭证（老号仅命中全局共享推送重登时保留其磁盘原 `device_id`）；状态接口与面板配置页／账号详情新增脱敏覆盖摘要（不暴露完整 `device_id`），全局携带固定 `device_id` 时给出多号隔离告警，接入文档同步补充纯标准系统命令采集示例（真实账号实机供票在线回归尚未实测，未确认，[#65](https://github.com/yreidev/workbuddy2api-panel/issues/65)），详见[外部设备令牌接入](device-token.md#四可选同步本机实机设备画像与真实-x-device-token-对齐)与[管理面板](panel.md#面板接口)。

## [1.16.3-beta.4] - 2027-01-02

预发布测试版，在 `1.16.3-beta.3` 的基础上优化代理出口 IP 地理归属地查询：经代理仅拿到纯 IP 时自动经默认线路按 IP 补查地区与运营商，并支持批量查询与缓存复用。向下兼容 `1.16.2` 与此前 `1.16.3-beta.*` 版本，无配置项变更，原有账号凭证、代理池、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.3-beta.4`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.2`；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 变更

- **代理出口 IP 归属地按需经默认线路补查与批量缓存**：经代理查出口 IP 后，若已带地区与运营商则直接完成；若拿到公网 IP 但缺地区／运营商（如该代理连 `ip-api.com` 失败回落 `ipify`，或自定义了纯 IP 检测地址），先复用同代理未变 IP 的已有归属地与 24 小时内存缓存（重启从持久化快照预热），未命中再不经目标代理、改经默认线路向 `ip-api.com` 按 IP 补查（单条走 `/json/<ip>`，多条自动走 `/batch` 每批最多 100 条以避开 45 次/分钟限频，遇 429 自动冷却 5 分钟，补查失败静默保留 IP；[#64](https://github.com/yreidev/workbuddy2api-panel/issues/64)），详见[按号代理与代理池](proxy.md#出口-ip)。

## [1.16.3-beta.3] - 2027-01-02

预发布测试版，在 `1.16.3-beta.2` 的基础上补充商汤小浣熊通道工具结果识图支持，并将 Trae Code 对话默认切换至原生 Agent V5 通道以规避旧 v3 接口 `403/4011` 报错。本版包含 Trae Code V5 对话协议切换与 Linux TTNet 请求头对齐，以及小浣熊工具结果图片中继等尚未经本地真实账号在线回归的改动（未确认），按规范先发预发布版供 `prerelease` 通道验证；向下兼容 `1.16.2` 与 `1.16.3-beta.2`，无新增或变更配置项，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.3-beta.3`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.2`；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- **商汤小浣熊通道支持工具结果识图并按官方形态中继**：协议桥接入口（`/v1/messages`、`/v1/responses`）对 `raccoon:cn` 放行合法图片工具结果（继续拦截文档／PDF 与非法图片，Trae／Qoder 仍拦截非文本工具结果；多候选路由遇图片工具结果时可自动跳过 Trae／Qoder 落到小浣熊）；小浣熊适配器对齐官方 `Raccoon-Office/Box-Agent` 形态，将 `role: "tool"` 数组中的图片统一中继到紧随其后的 `role: "user"` 消息中并保持并行工具调用顺序（真实小浣熊账号工具识图推理尚未在线实测，未确认，[#58](https://github.com/yreidev/workbuddy2api-panel/issues/58)），详见[多平台上游](multi-platform.md)。

### 变更

- **Trae Code 对话默认切换至原生 Agent V5（`solo_agent_remote`）并对齐 Linux TTNet 指纹**：Trae Code 对话改走 `POST /api/agent/v5/generate`（`agent_type=solo_agent_remote`）与 `/api/agent/v5/invoke` 内部工具闭环，复用公共代理路由重检与 Brotli 保护，请求头对齐本仓库 Linux TTNet 身份与 `3.4.44`/`20261222`（不发送硬编码 Windows 机型头），并补齐多轮闭环权限重检、已受理／已输出防重放与未受理 `4011` 多号池轮换（Linux TTNet 请求头下真实 Trae CN 账号在线回归及除 `Doubao-Seed-Code` 外其他目录模型的全量兼容性尚未在线确认，[#62](https://github.com/yreidev/workbuddy2api-panel/issues/62)），详见[多平台上游](multi-platform.md)与[官方客户端对照](official-client.md#新增平台的协议依据与验收边界)。

## [1.16.3-beta.2] - 2027-01-01

预发布测试版，在 `1.16.3-beta.1` 的基础上新增国内版限免模型耗尽后消耗积分续用兜底开关与 `6023` 限额识别，开放商汤小浣熊通道图片输入并透出视觉模型能力，并补齐 `12153` 会话吊销阻断的并发与负缓存边界。本版包含新增上游限免授权接口（`/v2/chat/rate-limit/progress` 已于 2027-01-01 在真实国内版个人号只读实测返回 200，端到端 `/v2/chat/rate-limit/authorize` 扣积分与 `6023` 真实报错体尚未在线实测）、小浣熊真实账号带图推理及跨进程令牌采纳等尚未多环境在线回归的改动（未确认），按规范先发预发布版供 `prerelease` 通道验证；向下兼容 `1.16.2` 与 `1.16.3-beta.1`，新增可选配置 `pool.free_quota_credit_fallback` 默认关闭，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.3-beta.2`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.2`；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- **国内版限免模型耗尽消耗积分兜底开关（`pool.free_quota_credit_fallback`）与 `6023` 限额识别**：将 `6023`（`CraftRateMergedLimit`）纳入按模型限频冷却并支持解析结构化 JSON `reset_at`；新增默认关闭的热生效开关 `pool.free_quota_credit_fallback`（环境变量 `WB2A_FREE_QUOTA_CREDIT_FALLBACK`，面板「配置 → 账号池与流量治理 → 选号权重」可改）。开启后仍始终优先用完池内健康免费号，仅当全池已无健康免费号时（优先于 WAF/熔断冷却号试探），为通过客户端密钥权限校验、余额满足生效 `credit_floor` 的健康国内版受限号（仅非瞬时 `6000`/`6003`/`6004`/`6007`/`6008`/`6023`，严格排除瞬时 `6001`/`6002`/`6005`/`6006`、`14024` 与 `11102`/`11158`）先按需续期、再经官方 `/v2/chat/rate-limit/progress` 与单飞防重的 `/v2/chat/rate-limit/authorize` 授权改用积分续用并原位重试一次；授权周期内锁定收费层与 `credit_floor` 保护直至 `reset_at` 自动恢复免费，并附负缓存与授权后循环守卫（真实账号端到端 `/authorize` 扣积分与 `6023` 真实报错体尚未实测，未确认，[#60](https://github.com/yreidev/workbuddy2api-panel/issues/60)），详见[配置](configuration.md#账号池)、[网关与选号](gateway.md#选号策略)与[官方客户端对照](official-client.md#错误码)。
- **商汤小浣熊通道开放图片输入并透出视觉模型能力**：放行合法的 `image_url` 内容段（支持 `data:image/...;base64,...` 内联图与 `http(s)://` 图片地址，继续拒绝空数据与本地文件协议），OpenAI、Anthropic Messages 与 Responses 三条协议入口的用户图片均可自动桥接送达上游；按显式声明、目录 `vision` 标签与官方视觉模型白名单在 `/v1/models` 与面板元数据中透出 `supports_images` 与 `input_modalities`（真实小浣熊账号带图推理尚未在线实测，未确认，[#58](https://github.com/yreidev/workbuddy2api-panel/issues/58)），详见[多平台上游](multi-platform.md)。

### 修复

- **补齐 `12153` 会话吊销阻断并发安全、跨进程凭证采纳与目录负缓存边界**：401 按需刷新入口仅清理与入口快照同刷新令牌的过期非永久记录，避免慢请求误删并发重登后新令牌刚写入的 `12153` 阻断；命中永久阻断前先在锁外检查并采纳外部进程写入磁盘的新凭证，并在定时保活开启禁用号任务时跳过已判死刷新令牌（手动保活仍允许尝试）；模型目录接口本轮尝试全部因 `12153` 被隔离时不再写入 5 分钟共享负缓存，企业号双路目录探测优先透出 `12153`（[#53](https://github.com/yreidev/workbuddy2api-panel/issues/53)、[#57](https://github.com/yreidev/workbuddy2api-panel/pull/57)）。

## [1.16.3-beta.1] - 2026-12-30

预发布测试版，在 `1.16.2` 的基础上修复后台模型目录遇 `12153` 持续空刷问题，优化 `6004` 模型级限流重置时间与积分保底本地实时估算，并削减长上下文对话热路径的 CPU 开销。本版包含令牌刷新阻断、后台会话隔离、选号冷却与实验性热路径性能改动，均已通过前后端静态检查、竞态与本地假上游全量测试，尚未经真实账号在线与多机器配置回归（未确认），按规范先发预发布版供 `prerelease` 通道验证；向下兼容 `1.16.2`，无配置项变更，`state.json` 仅新增可选字段 `credits_frac`（旧数据缺省为 `0`），原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.3-beta.1`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.2`；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 变更

- **削减长上下文请求热路径的重复 JSON 扫描与正则预检（实验性）**：在对话请求预处理、模型字段改写与会话签名分析中引入线性预检、合并重复对象改写与无转义字符串快路径，降低大上下文请求（约 1 MiB 级正文）发往上游前的 CPU 占用与内存分配（仅在本地合成基准测试验证，多机器线上表现尚未确认，[#50](https://github.com/yreidev/workbuddy2api-panel/issues/50)、[#51](https://github.com/yreidev/workbuddy2api-panel/pull/51)）。
- **面板与状态接口支持本地实时小数积分与模型上游重置时刻展示**：账号状态新增 `credits_estimated`，面板账号积分列、详情与分域积分合计按两位小数展示实时估算余额；模型锁池与账号限流台账透出 `reset_at`，直接显示上游重置钟点与剩余倒计时（[#54](https://github.com/yreidev/workbuddy2api-panel/issues/54)、[#55](https://github.com/yreidev/workbuddy2api-panel/pull/55)）。

### 修复

- **修复模型目录刷新遇 `12153`（`refresh token revoked`）未隔离账号且每分钟空刷的问题**：对收到 401 后按需刷新返回 `12153` 的同一刷新令牌永久阻断后续自动重刷，直到重新登录换发新令牌或主动刷新成功；定时域目录刷新（国内版与国际版）、企业号目录刷新、`/v1/models` 与 `/panel/api/models` 遇 `12153` 时立即按刷新会话失效禁用该账号、触发异步只读会话状态探测并切到其他可用账号补拉，国际版单号 `12153` 或代理线路错误不再污染全域 5 分钟负缓存；非 `12153` 单号失败记短退避以免长期卡死目录更新；定时签到遇 `12153` 同步计入会话失效并跳过同轮后续余额查询（[#53](https://github.com/yreidev/workbuddy2api-panel/issues/53)），详见[网关与选号](gateway.md#错误分类与账号处置)与[定时任务](tasks.md#余额刷新)。
- **修复 `6004` 模型级限流被软冷却上限截断提前放行与积分保底两次刷新间不生效的问题**：带上游重置时间的模型级限流直接对齐上游重置墙钟（不再被 `cooldown.soft_rate_max` 截断，仅对超过 7 天的极端异常时间保留护栏）；本地逐笔累计小数 `usage.credit` 零头并持久化，积分保底按实时估算余额判定，估算跌破保底时按 30 秒节流异步向云端刷新真实余额（跳过已禁用与被代理拦截账号、同号在途去重），并原子合并余额解冻与明细提交；余额查询与 401 按需刷新同步支持调用方取消等待（后台安全跑完一次性刷新令牌轮换）（[#54](https://github.com/yreidev/workbuddy2api-panel/issues/54)、[#55](https://github.com/yreidev/workbuddy2api-panel/pull/55)），详见[网关与选号](gateway.md#选号策略)与[配置](configuration.md#冷却与熔断)。

## [1.16.2] - 2026-12-29

正式版汇总自 `1.16.1` 以来的全部用户可见变更（代码与 `1.16.2-rc.1` 一致，向下兼容 `1.16.1` 与此前 `1.16.2-beta.*` / `rc.1`，原有账号凭证、密钥与日志数据原样保留，无数据结构迁移；从 `1.16.1` 正式版直升时面板「本次更新」会自动跳过中间预发布条目）。核心主路径（两域三协议对话、gzip 正文、HTTP/1.1 线序、按号外部设备令牌、桌面端会话上报与心跳、单账号粘性会话上限与单号保底积分覆盖、`/v1/models` 标准 `meta`）已完成真实账号在线回归；部分边界场景（真实连环 `12153` 熔断波、`>2 MiB` 边缘重置、Windows / Wine 外部供票画像、多时点自动分散签到与 Cockpit 客户端实导）的线上实测仍标明「未确认」。Docker 镜像提供 `linux/amd64` 与 `linux/arm64` 双架构（`1.16.2`、`1.16`、`1`、`latest`、`main` 与 `sha-xxxxxxx`）。

### 新增

- **单账号活跃粘性会话数上限与单账号保底积分覆盖**：新增热生效配置 `session_sticky.max_per_account`（默认 `0` 不限，支持环境变量 `WB2A_SESSION_MAX_PER_ACCOUNT`）及单账号持久化覆盖 `max_sticky_sessions`（`null` 跟随全局、`0` 显式不限、`>0` 为独立上限），老会话续用不受阻断，满额账号在新会话分配、回温与换号兜底中均被跳过（高优先级满额自动顺延次优先级），老会话过 TTL 即刻释放名额，全池满额时零上游请求返回 `503`（`code: sticky_session_limit_reached`，附带 `Retry-After`）；同步为积分保底新增单账号持久化覆盖 `credit_floor`（`null` 跟随全局 `pool.credit_floor`、`0` 显式关闭本号保底、`>0` 为本号独立保底，仅对付费模型生效）。管理面板配置页、账号详情抽屉、批量操作菜单及 `/panel/api/accounts/{uid}/{credit_floor,sticky_limit}` 接口同步补齐（已在线上真实账号回归通过，[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)），详见[配置](configuration.md#会话粘性与-redis)、[网关与选号](gateway.md#会话粘性)与[管理面板](panel.md#面板接口)。
- **对话与联网搜索短窗连续多号 `12153` 止损熔断门**：按「域 + 出口」隔离维护滑动窗口，60 秒内连掉 2 个不同且原先未禁用的账号即暂停向该出口派发 2 分钟（跳过同出口余号，无其他可接出口时零上游请求快速返回 `503 session_dead_circuit_open` 与 `Retry-After`，到期自动恢复或单号测活通过提前解除；真实连环 `12153` 场景在线表现未确认），详见[网关与选号](gateway.md#错误分类与账号处置)与[按号代理与代理池](proxy.md#风控波和-waf-按出口分开算)。
- **识别大于 2 MiB 边缘连接重置并经只读探针闭环 401**：线上传输正文超过 2 MiB 且首字节前反复重置连接时，单次请求内至多发一次 5 秒超时的轻量只读余额汇总探针确认是否为边缘 `401`，是则转入既有刷新／`12153` 闭环，否则保留诊断日志且不污染前门熔断器与多 IP 重试（真实 `>2 MiB` 边缘重置线上表现未确认，[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)），详见[官方客户端对照](official-client.md#刷新令牌)。
- **面板配置页新增国内版「防风控保守预设」弹窗与参数速查**：一键对比并仅填入草稿（不自动保存），将国内版 `pool.max_rpm` 调为 `6`、`balance_refresh_minutes` 调为 `30`、`keepalive_account_delay` 调为 `3m`、`task_account_delay / jitter` 调为 `15s`、`checkin_on_add` 设为关闭，启用动态外部令牌时同步填入 `device_token_max_age = 5m`（[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)），详见[配置](configuration.md#国内版防风控保守参数参考)。
- **后台定时任务账号顺序随机打乱与可选「分散签到」（`schedule.checkin_spread`）**：多类后台定时任务每轮先洗牌账号副本；开启分散签到并设置至少两个不同签到时点后，将 WorkBuddy 个人号随机均分到当天剩余有效时点执行，国内版个人号随签随跑连登管家（补偿失败支持同日后续时点补试），最后一个时点查企业号额度并执行 Trae 国内版签到（多时点真实线上运行表现未确认，[#49](https://github.com/yreidev/workbuddy2api-panel/pull/49)），详见[配置](configuration.md#定时任务)与[签到与连登管家](tasks.md#签到与连登管家)。
- **保活专用账号间大间隔错峰（`schedule.keepalive_account_delay`）与入池立即签到开关（`schedule.checkin_on_add`）**：大号池可设 `3m`–`5m` 让保活脱离整点槽位异步错峰续期；`checkin_on_add` 默认关闭，交由定时签到错峰执行（[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)），详见[配置](configuration.md#定时任务)。
- **WorkBuddy 桌面端会话生命周期对齐与吊销探测**：登录或重登自动发送 `sessions/report`，运行期按 `schedule.session_heartbeat_enabled` / `session_heartbeat_minutes` 定期发送 `sessions/heartbeat`，`12153` 禁用时只读探测 `sessions/status` 并持久化服务端吊销原因；面板账号抽屉新增「会话生命周期」卡片与「探测会话状态」按钮，详见[管理面板](panel.md#视图一览)与[定时任务](tasks.md#定时任务一览)。
- **外部设备令牌（`X-Device-Token`）中立接入、双平台设备画像与自检体系**：新增面板鉴权推送 API、按号目录／单文件 5 秒热读（全链路 64 KiB 上限，支持 JSON `platform` 声明）、国际版与国内版全局令牌彻底隔离、零解密解析 `v3:` 外层签发时刻与离线降级态、`upstream.device_token_max_age` 超期硬作废、`upstream.device_platform`（`macos` / `windows`）热切换，以及配置页与账号抽屉脱敏自检卡片（Windows / Wine 供票画像防风控效果未确认，[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)、[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)），详见[外部设备令牌接入](device-token.md)。
- **账号池原账号直接「重新登录」并校验身份**：会话失效账号同时保留「重新登录」与「解冻」，重登沿用原地区、代理与稳定 `device_id` 并按目标 UID 解析外部令牌，落盘前核对 UID 与企业 ID，完整保留分组、备注、优先级与用量记录（[#41](https://github.com/yreidev/workbuddy2api-panel/issues/41)），详见[管理面板](panel.md#原账号重新登录)。
- **全局 `/v1/models` 对外展示白名单与标准 `meta` 元数据对象**：新增热生效 `models.visible_mode` / `models.visible`（仅控制列表展示、不拦截调用）与面板管理入口，统一为 `/v1/models` 补齐标准 `meta` 对象与多平台元数据（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)），详见[配置](configuration.md#对外展示白名单)与[API 参考](api.md#模型名)。
- **全局弹窗公告与公告中心**（`panel.announcements`，支持版本／通道本地定向、强提醒与 jsDelivr 镜像回退）、**调试诊断模式（`debug` / `WB2A_DEBUG`）与请求记录 TTFB / 吐速（`tok/s`）**（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)）、**批量／全部测活选模型**（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)）与 **Cockpit 数组导出格式**（真实 Cockpit 客户端导入未确认），详见[管理面板](panel.md)与[导出到 Cockpit](cockpit-export.md)。

### 变更

- **WorkBuddy 出站协议与隔离全面对齐官方桌面端 `5.13.2` / `5.13.4`**：补齐五类运行时的 HTTP/1.1 头序与原始大小写、按账号隔离 TCP/TLS 长连接池、按账号持久化稳定 `device_id` 并派生连贯硬件画像、默认开启两域对话正文 `Content-Encoding: gzip`（`WB2A_UPSTREAM_GZIP=0` 可关闭，拒收自动回退明文），以及 `X-Feature-Module`、`X-Userinfo`、8 段 W3C `baggage` 与 `harnessMetadata` 等字段对齐（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)），详见[官方客户端对照](official-client.md)。
- **优化长上下文请求预处理并改批量测活为串行错峰**：合并选号前与改写阶段的重复 JSON 解析并统一不转义 HTML（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)）；全部／批量测活改为单并发错峰与探活词轻度随机化。

### 修复

- **换号按账号严格隔离会话、轮次、消息、链路、`prompt_cache_key` 与 `harnessMetadata`**（含联网搜索跨重启隔离），避免多号池换号暴露关联特征（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)）。
- **修复国际版对话与联网搜索因复用陈旧空闲连接导致的间歇性 `503`**，并在「请求记录」与「测活」保留传输层断流、超时与空正文上游错误脱敏根因（[#44](https://github.com/yreidev/workbuddy2api-panel/issues/44)）。
- **完善客户端中途取消保护（`interrupted` 归类不罚号）、非 `12153` 并发 401 短窗合并与原账号重登并发竞态防护**（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)）。
- **修复 WorkBuddy 账号 JSON 多文件导入只取首项并支持单文件多组数组**，详见[部署与导入账号](deployment.md#添加账号)。
- **兼容带 `+build` 构建元数据后缀的本机 SemVer 版本号**（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)），修正内置 `third_party/req` 头序排序缺陷并将上游多行错误正文压成单行输出。

## [1.16.2-rc.1] - 2026-12-29

发布候选版，在 `1.16.2-beta.20` 的基础上补齐单账号活跃粘性会话数上限与单账号保底积分覆盖，并汇总自 `1.16.1` 以来的全部用户可见变更，进入 `1.16.2` 冻结验收阶段。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，默认配置行为不变，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-rc.1`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- **单账号活跃粘性会话数上限与单账号保底积分覆盖**：新增热生效配置 `session_sticky.max_per_account`（默认 `0` 不限，支持环境变量 `WB2A_SESSION_MAX_PER_ACCOUNT`）及单账号持久化覆盖 `max_sticky_sessions`（`null` 跟随全局、`0` 显式不限、`>0` 为独立上限），老会话续用不受阻断，满额账号在新会话分配、回温与换号兜底中均被跳过（高优先级满额自动顺延次优先级），老会话过 TTL 即刻释放名额，全池满额时零上游请求返回 `503`（`code: sticky_session_limit_reached`，附带 `Retry-After`）；同步为积分保底新增单账号持久化覆盖 `credit_floor`（`null` 跟随全局 `pool.credit_floor`、`0` 显式关闭本号保底、`>0` 为本号独立保底）。管理面板配置页、账号详情抽屉（含单号当前活跃粘性会话数与生效保底展示）、账号批量菜单及 `/panel/api/accounts/{uid}/{credit_floor,sticky_limit}` 接口同步补齐（尚未经真实账号在线回归，未确认，[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)），详见[配置](configuration.md#会话粘性与-redis)、[网关与选号](gateway.md#会话粘性)与[管理面板](panel.md#面板接口)。
- **对话与联网搜索短窗连续多号 `12153` 止损熔断门**：按「域 + 出口」隔离维护滑动窗口，60 秒内连掉 2 个不同且原先未禁用的账号即暂停向该出口派发 2 分钟（跳过同出口余号，无其他可接出口时零上游请求快速返回 `503 session_dead_circuit_open` 与 `Retry-After`，到期自动恢复或单号测活通过提前解除），详见[网关与选号](gateway.md#错误分类与账号处置)与[按号代理与代理池](proxy.md#风控波和-waf-按出口分开算)。
- **识别大于 2 MiB 边缘连接重置并经只读探针闭环 401**：线上传输正文超过 2 MiB 且首字节前反复重置连接时，单次请求内至多发一次 5 秒超时的轻量只读余额汇总探针确认是否为边缘 `401`，是则转入既有刷新／`12153` 闭环，否则保留诊断日志且不污染前门熔断器与多 IP 重试（[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)），详见[官方客户端对照](official-client.md#刷新令牌)。
- **面板配置页新增国内版「防风控保守预设」弹窗与参数速查**：一键对比并仅填入草稿（不自动保存），将国内版 `pool.max_rpm` 调为 `6`、`balance_refresh_minutes` 调为 `30`、`keepalive_account_delay` 调为 `3m`、`task_account_delay / jitter` 调为 `15s`、`checkin_on_add` 设为关闭，启用动态外部令牌时同步填入 `device_token_max_age = 5m`（[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)），详见[配置](configuration.md#国内版防风控保守参数参考)。
- **后台定时任务账号顺序随机打乱与可选「分散签到」（`schedule.checkin_spread`）**：多类后台定时任务每轮先洗牌账号副本；开启分散签到并设置至少两个不同签到时点后，将 WorkBuddy 个人号随机均分到当天剩余有效时点执行，国内版个人号随签随跑连登管家（补偿失败支持同日后续时点补试），最后一个时点查企业号额度并执行 Trae 国内版签到（[#49](https://github.com/yreidev/workbuddy2api-panel/pull/49)），详见[配置](configuration.md#定时任务)与[签到与连登管家](tasks.md#签到与连登管家)。
- **保活专用账号间大间隔错峰（`schedule.keepalive_account_delay`）与入池立即签到开关（`schedule.checkin_on_add`）**：大号池可设 `3m`–`5m` 让保活脱离整点槽位异步错峰续期；`checkin_on_add` 默认关闭，交由定时签到错峰执行（[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)），详见[配置](configuration.md#定时任务)。
- **WorkBuddy 桌面端会话生命周期对齐与吊销探测**：登录或重登自动发送 `sessions/report`，运行期按 `schedule.session_heartbeat_enabled` / `session_heartbeat_minutes` 定期发送 `sessions/heartbeat`，`12153` 禁用时只读探测 `sessions/status` 并持久化服务端吊销原因；面板账号抽屉新增「会话生命周期」卡片与「探测会话状态」按钮，详见[管理面板](panel.md#视图一览)与[定时任务](tasks.md#定时任务一览)。
- **外部设备令牌（`X-Device-Token`）中立接入、双平台设备画像与自检体系**：新增面板鉴权推送 API、按号目录／单文件 5 秒热读（全链路 64 KiB 上限，支持 JSON `platform` 声明）、国际版与国内版全局令牌彻底隔离、零解密解析 `v3:` 外层签发时刻与离线降级态、`upstream.device_token_max_age` 超期硬作废、`upstream.device_platform`（`macos` / `windows`）热切换，以及配置页与账号抽屉脱敏自检卡片（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)、[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)），详见[外部设备令牌接入](device-token.md)。
- **账号池原账号直接「重新登录」并校验身份**：会话失效账号同时保留「重新登录」与「解冻」，重登沿用原地区、代理与稳定 `device_id` 并按目标 UID 解析外部令牌，落盘前核对 UID 与企业 ID，完整保留分组、备注、优先级与用量记录（[#41](https://github.com/yreidev/workbuddy2api-panel/issues/41)），详见[管理面板](panel.md#原账号重新登录)。
- **全局 `/v1/models` 对外展示白名单与标准 `meta` 元数据对象**：新增热生效 `models.visible_mode` / `models.visible`（仅控制列表展示、不拦截调用）与面板管理入口，统一为 `/v1/models` 补齐标准 `meta` 对象与多平台元数据（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)），详见[配置](configuration.md#对外展示白名单)与[API 参考](api.md#模型名)。
- **全局弹窗公告与公告中心**（`panel.announcements`，支持版本／通道本地定向、强提醒与 jsDelivr 镜像回退）、**调试诊断模式（`debug` / `WB2A_DEBUG`）与请求记录 TTFB / 吐速（`tok/s`）**（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)）、**批量／全部测活选模型**（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)）与 **Cockpit 数组导出格式**，详见[管理面板](panel.md)与[导出到 Cockpit](cockpit-export.md)。

### 变更

- **WorkBuddy 出站协议与隔离全面对齐官方桌面端 `5.13.2` / `5.13.4`**：补齐五类运行时的 HTTP/1.1 头序与原始大小写、按账号隔离 TCP/TLS 长连接池、按账号持久化稳定 `device_id` 并派生连贯硬件画像、默认开启两域对话正文 `Content-Encoding: gzip`（`WB2A_UPSTREAM_GZIP=0` 可关闭，拒收自动回退明文），以及 `X-Feature-Module`、`X-Userinfo`、8 段 W3C `baggage` 与 `harnessMetadata` 等字段对齐（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)），详见[官方客户端对照](official-client.md)。
- **优化长上下文请求预处理并改批量测活为串行错峰**：合并选号前与改写阶段的重复 JSON 解析并统一不转义 HTML（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)）；全部／批量测活改为单并发错峰与探活词轻度随机化。

### 修复

- **换号按账号严格隔离会话、轮次、消息、链路、`prompt_cache_key` 与 `harnessMetadata`**（含联网搜索跨重启隔离），避免多号池换号暴露关联特征（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)）。
- **修复国际版对话与联网搜索因复用陈旧空闲连接导致的间歇性 `503`**，并在「请求记录」与「测活」保留传输层断流、超时与空正文上游错误脱敏根因（[#44](https://github.com/yreidev/workbuddy2api-panel/issues/44)）。
- **完善客户端中途取消保护（`interrupted` 归类不罚号）、非 `12153` 并发 401 短窗合并与原账号重登并发竞态防护**（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)）。
- **修复 WorkBuddy 账号 JSON 多文件导入只取首项并支持单文件多组数组**，详见[部署与导入账号](deployment.md#添加账号)。
- **兼容带 `+build` 构建元数据后缀的本机 SemVer 版本号**（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)），修正内置 `third_party/req` 头序排序缺陷并将上游多行错误正文压成单行输出。

## [1.16.2-beta.20] - 2026-12-29

预发布测试版，在 `1.16.2-beta.19` 的基础上新增后台定时任务账号顺序随机打乱与可选的个人号「分散签到」（[#49](https://github.com/yreidev/workbuddy2api-panel/pull/49)）。本版分散签到与连登随号执行改动使用本地假上游完成全量与竞态测试，尚未经真实账号在线回归，按规范先发预发布版供 `prerelease` 通道验证；向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，默认配置行为不变（分散签到默认关闭），原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.20`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- **定时任务新增可选「分散签到」（`schedule.checkin_spread`）**：默认关闭，可在面板「配置 → 定时任务 → 自动签到」开启并热生效。设置至少两个不同的签到时点（`schedule.checkin_hours`）后，网关按日将尚未签到的 WorkBuddy 国内版和国际版个人号随机均分到当天剩余有效时点执行，同一时点内仍按账号间隔限速；签到失败、盘中新增账号、迟到补跑、重启或修改时点／开关后，从下一时点起自动按剩余时点重排。国内版个人号签到与查余额后随即执行本号连登管家（含新手礼包与积分补偿，失败时在同日后续时点自动补试），国际版个人号跳过连登；最后一个有效时点照常查询企业号额度并执行 Trae 国内版签到，不再全量扫描连登。仅设单一时点、手动「全部签到」、添加账号时立即签到与保守预设均保持原有行为（真实账号在线表现尚未确认，[#49](https://github.com/yreidev/workbuddy2api-panel/pull/49)），详见[配置](configuration.md#定时任务)与[签到与连登管家](tasks.md#签到与连登管家)。

### 变更

- **后台定时任务每轮随机打乱账号执行顺序**：签到、连登管家、Token 保活、猫猫旅行、活跃上报、夜猫子、后台余额刷新、定时测活与桌面端会话心跳每轮先洗牌账号快照再依次执行，避免大号池每轮总按固定顺序请求上游；不改变账号池选号顺序与手动批量测活顺序（[#49](https://github.com/yreidev/workbuddy2api-panel/pull/49)），详见[定时任务](tasks.md#定时任务一览)。

## [1.16.2-beta.19] - 2026-12-29

预发布测试版，在 `1.16.2-beta.18` 的基础上新增按「域 + 出口」隔离的「短窗连续多号 `12153` 止损熔断门」，避免外部设备令牌陈旧／降级、平台画像不一致或出口实时设备风控导致自动换号与客户端重试把整池健康账号逐个送进火坑。本版包含未经真实账号线上连环 `12153` 场景在线回归的防风控止损策略改动，按规范先发预发布版供 `prerelease` 通道验证；向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，默认配置行为不变，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.19`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- **对话与联网搜索新增短窗连续多号 `12153` 止损熔断门**：在进程内按「域 + 出口」独立维护滑动判定窗——60 秒内同一域同一出口有 2 个不同且原先未禁用的账号在对话或联网搜索路径连续遭遇 `12153`（覆盖临期提前刷新、401 按需刷新与直出 `12153`），立即暂停向该出口派发 2 分钟（激活期内不续期）。触发本次熔断的请求会跳过同域同出口余号（有其他代理出口或开启跨域均衡时无缝切走，多候选路由同步降权），无其他可接出口时立即返回 `503`（`code: session_dead_circuit_open`、附带 `Retry-After` 与排查提示并保留上游 `12153` 原文）；熔断期内后续客户端重试在选号前直接拦回（零上游请求），保住其余健康账号。已禁用号复测再回 `12153` 不计入，国内版与国际版、代理池不同出口严格隔离；到期自动恢复，修复配置后在面板对任意健康号点一次单号测活通过即可提前解除（线上真实连环 `12153` 场景尚未回归，未确认），详见[网关与选号](gateway.md#错误分类与账号处置)与[按号代理与代理池](proxy.md#风控波和-waf-按出口分开算)。

## [1.16.2-beta.18] - 2026-12-29

预发布测试版，在 `1.16.2-beta.17` 的基础上补齐大于 2 MiB 对话请求触发边缘连接重置（`ECONNRESET` / `EPIPE` / `EOF`）时的只读 401 探针闭环与防熔断误伤保护，并在管理面板配置页新增国内版「防风控保守预设」弹窗与参数速查文档（[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)）。本版包含未经真实账号在线回归的大于 2 MiB 边缘重置探针改动，按规范先发预发布版供 `prerelease` 通道验证；向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，默认配置行为不变，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.18`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- **识别大于 2 MiB 边缘重置并经只读账单探针闭环 401**：当对话请求实际发出正文（gzip 压缩后）超过 2 MiB 且未收到首字节即遭遇连接重置，并在既有单次陈旧连接重拨后仍持续重置时，单次请求内最多发送一次 5 秒超时的轻量只读探针 `POST /billing/meter/get-user-resource-summary`（复用账号代理、跳过无关自定义中继、不触发自动刷新）；探针确认返回 `401` 时自动升格为标准上游 `401` 错误交由既有令牌刷新与 `12153` 禁号换号流程闭环，非 `401` 则记脱敏诊断日志与面板请求记录，且跳过前门域名熔断计数与同域名多 IP 重试轰炸（真实账号线上 `>2 MiB` 边缘重置实测结果尚未确认），详见[官方客户端对照](official-client.md#刷新令牌)。
- **管理面板配置页新增国内版「防风控保守预设」弹窗与速查文档**：在「配置」顶栏新增「防风控保守预设」按钮，打开后逐项对比当前值与保守目标值，点击「填入草稿」仅写入未保存草稿、不自动保存——仅调整国内版 `pool.max_rpm = 6`（国际版上限与单账号并发上限 `3` 保持不变），同步将 `schedule.balance_refresh_minutes` 设为 `30`、`keepalive_account_delay` 设为 `3m`、`task_account_delay` 与 `task_account_jitter` 设为 `15s`、`checkin_on_add` 设为关闭，并仅在启用动态外部设备令牌模式时填入 `upstream.device_token_max_age = 5m`（[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)），详见[配置](configuration.md#国内版防风控保守参数参考)与[管理面板](panel.md#视图一览)。

### 变更

- **同步官方客户端对照与外部设备令牌接入文档**：核对并对齐[官方客户端对照](official-client.md#几类请求)中的请求头及设备画像说明，并在[外部设备令牌接入](device-token.md#3-外部脚本对接通用避坑)补充外部脚本对接网关的通用避坑事项与社区讨论入口（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)）。

## [1.16.2-beta.17] - 2026-12-29

预发布测试版，在 `1.16.2-beta.16` 的基础上修复真实分段 `v3:` 设备令牌外层签发时刻解析、精简配置省略超时时误覆盖出站设备画像平台，以及原账号「重新登录」在按号供票模式下未按目标账号透传外部设备令牌与平台画像的问题（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)）。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.17`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 修复

- **兼容真实 `#` 分段 `v3:` 外部设备令牌的外层签发时刻与离线降级态解析**：修正带 `#0#` 分段后缀的真实国内版 `v3:` 令牌无法解析 `issued_at` 与 `downgraded` 的问题，确保面板状态自检与 `upstream.device_token_max_age` 超期硬作废对真实样本正常生效，并同步记录线上核实结果，详见[外部设备令牌接入](device-token.md)与[官方客户端对照](official-client.md#设备与平台)。
- **修复原账号「重新登录」未按目标账号解析外部设备令牌与平台画像的问题**：在按号目录（无 `default.txt`）或按号推送模式下，面板「重新登录」现按目标账号 `uid` 在发起授权、轮询令牌与取账号全三步透传对应 `X-Device-Token` 并自动跟随显式声明的 `platform` 设备画像；已知账号缺号或超期以及登录环境变量超期时严格隔离停发、不再回落 `default.txt` 或全局静态兜底；国内版重登弹窗顶部自检横幅同步改为按目标账号核对并在未命中时显式提示，详见[外部设备令牌接入](device-token.md#五面板自检与常见排查)。
- **修复省略请求超时字段时 `upstream.device_platform` 被重置为 `macos` 的问题**：当配置文件或局部配置提交省略 `upstream.timeout_seconds`（或设为 `0`）时，不再误将显式指定的 `windows` 平台覆盖回 `macos`，非法平台值也会正常报错拦截。

## [1.16.2-beta.16] - 2026-12-29

预发布测试版，在 `1.16.2-beta.15` 的基础上围绕国内版大号池防风控与跨平台外部设备令牌（`X-Device-Token`）供票补齐五项改进：新增官方核对的 Windows x64 设备画像与供票平台自动跟随、国际版与国内版全局外部令牌严格隔离、零解密解析 `v3:` 外层签发时刻与超期硬作废、保活专用账号间大间隔错峰，以及批量测活串行错峰与多行上游报错单行压缩（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)、[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)）。本版包含未经真实 Windows / Wine 供票环境在线回归的 Windows 设备画像改动，按规范先发预发布版供 `prerelease` 通道验证；向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，默认配置行为不变，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.16`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- **支持 Windows x64 设备画像与外部供票平台自动跟随**：对照官方 Windows `5.13.2.46730741` 安装包新增热生效配置 `upstream.device_platform`（`macos` 默认／`windows`，支持环境变量 `WB2A_DEVICE_PLATFORM`，面板「配置 → 上游与高级 → 出站请求」即时切换），同步对齐 `X-Client-Platform`、`X-Stainless-OS` / `Arch`、`X-Client-Platform-Version`、`DESKTOP-` / `LAPTOP-` 设备名、Windows 硬件规格上报与官网网页 UA；外部推送 API（JSON `platform` 字段或可选请求头 `X-Device-Platform`）与 JSON 令牌文件（`{"token":"v3:...","platform":"windows|macos"}`）显式声明平台时按账号自动跟随切换画像（Windows 画像在真实 Windows / Wine 供票下的防风控效果尚待社区实测，未确认），详见[外部设备令牌接入](device-token.md)与[官方客户端对照](official-client.md#设备与平台)。
- **零解密解析 `v3:` 令牌签发时刻／离线降级态与超期硬作废开关**：仅读取 `v3:` 外层未加密前 9 字节提取真实签发时刻（`issued_at`）与离线降级态（`downgraded`，`0x01`），绝不触碰密钥或密文；新增热生效配置 `upstream.device_token_max_age`（默认 `0` 关闭，支持环境变量 `WB2A_DEVICE_TOKEN_MAX_AGE`，面板「配置 → 上游与高级 → 出站请求」可配），设为大于 `0`（如 `5m`）后对签发或更新时间超期的令牌直接硬作废停发（宁缺毋滥，绝不回落更旧静态缓存）；面板状态卡、账号详情与添加账号弹窗同步展示签发时刻、离线降级、超期停发与跨平台画像提示，详见[外部设备令牌接入](device-token.md)与[配置](configuration.md#上游)。
- **保活支持专用账号间大间隔错峰且不阻塞整点槽位**：新增热生效配置 `schedule.keepalive_account_delay`（默认 `0` 沿用 `task_account_delay`，大号池可按需设为 `3m`–`5m`，面板「配置 → 定时任务 → Token 保活」可配），在保活账号间按该基础间隔加随机抖动错开续期以避免多号同秒轮换 RT；启用专用大间隔时整点保活脱离槽位异步运行、不耽误后续夜猫子与成长任务，并带防重入保护（[#47](https://github.com/yreidev/workbuddy2api-panel/issues/47)），详见[配置](configuration.md#定时任务)。

### 修复

- **批量／全部测活改为串行错峰并轻度随机化探活短语**：全部测活与多选批量测活由并发 2、零停顿改为单并发串行并复用 `schedule.task_account_delay` / `task_account_jitter` 错峰等待，探活词改为从简短日常问候中随机挑选（仍限 `max_tokens=16`），降低大号池短时间同模集中探活触发会话吊销的风险，详见[管理面板](panel.md#测活)。
- **国际版账号与登录彻底隔离国内版全局外部设备令牌**：国际版（`realm=global`）账号与国际版 OAuth 登录不再继承单文件 `upstream.device_token_file`、目录 `default.txt`、全局 HTTP 推送或静态 `upstream.device_token`，避免将国内版 `X-Device-Token` 混发至 `www.workbuddy.ai`；仅显式按号推送、按号目录 `<uid>.txt`、账号凭证 `device_token` 或命令行登录环境变量仍正常放行，详见[外部设备令牌接入](device-token.md#四解析优先级与发送范围)。
- **上游多行错误正文压成单行输出**：折叠 APISIX / openresty 401 与 5xx 等多行 HTML 错误页中的换行与多余空白后再截断，避免运行日志把单条上游报错拆散成多条错序片段。

## [1.16.2-beta.15] - 2026-12-28

预发布测试版，在 `1.16.2-beta.14` 的基础上新增全局 `/v1/models` 展示白名单模式与面板可视化开关，并为 `/v1/models` 补齐面向第三方配置切换工具的标准 `meta` 对象与多平台元数据（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)）；同步记录 `1.16.2-beta.14` 在真实线上账号上的两域全链路回归结果。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.15`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- **全局 `/v1/models` 对外展示白名单与面板开关**：新增热生效配置 `models.visible_mode`（`all` 全部展示，默认／`whitelist` 仅展示白名单）与 `models.visible`（支持 `*` 通配、不区分大小写，可填精确路由别名、跨域裸名或带渠道前缀的模型名）。该白名单**仅控制 `/v1/models` 列表展示，不拦截手动点名或模型路由转发**，并在跨域裸名与精确路由别名生成之后过滤，与客户端密钥白名单取交集；原有 `models.hidden` 与 `models.blocked` 行为不变。面板「模型与档位」新增「对外展示列表（`/v1/models`）」卡片即时切换与维护，模型能力表同步以「白名单外」标出未命中白名单的可用模型（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)），详见[配置](configuration.md#对外展示白名单)、[API 参考](api.md#对外展示白名单)与[管理面板](panel.md#视图一览)。
- **`/v1/models` 补充标准 `meta` 元数据对象与多平台能力透出**：保留全部既有顶层字段不变，为 `/v1/models` 每个条目附加 `meta` 对象（按已确认来源输出 `name`、`context_length`、`max_output_tokens`、`tool_call`、`reasoning`、`reasoning_options`、`input_modalities`、`output_modalities`，不编造未知能力，跨域裸名与路由别名同步继承能力交集），便于 CC Switch 等配置切换工具自动识别上下文大小、输出上限与思考档位；同步补齐 Qoder／TraeWork／Trae Code／商汤小浣熊的纯文本 `modalities`、可选输出上限以及商汤小浣熊思考档位映射（面板「模型能力」表同步展示，[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)），详见[API 参考](api.md#模型名)。

### 变更

- **同步记录 `1.16.2-beta.14` 真实账号两域线上实测结果**：更新[官方客户端对照](official-client.md#没对齐或没实测的)与[配置](configuration.md#环境变量)，记录 WorkBuddy 五类 HTTP/1.1 线序配置、按号隔池与默认两域对话正文 `Content-Encoding: gzip` 在真实线上账号均直接返回 HTTP 200 且零明文回退，同时保留尚未经 macOS 真机 MITM 逐行复核与新建号／企业号回归的未确认边界。

## [1.16.2-beta.14] - 2026-12-28

预发布测试版，在 `1.16.2-beta.13` 的基础上进一步对齐 WorkBuddy 官方桌面端 `5.13.2`（国内版）／`5.13.4`（国际版）的出站协议层与防风控隔离：补齐五类官方运行时的 HTTP/1.1 头线序、原始大小写与显式 `Connection: keep-alive`，实现按账号隔离 TCP/TLS 长连接池、按账号确定性派生连贯 Apple Silicon macOS 硬件画像，并默认对齐两域官方对话正文 `Content-Encoding: gzip` 压缩（含拒收自动回退明文与环境变量开关）。本版包含未经真实账号在线回归的协议线序、连接隔池、设备画像与正文压缩改动，供 `prerelease` 通道在线验证；向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.14`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- **对齐 WorkBuddy 官方 HTTP/1.1 头线序、原始大小写与显式 `Connection: keep-alive`**：在 `upstream.tls_fingerprint` 开启时（默认开，支持热关回落标准库），WorkBuddy 出站链路强制 HTTP/1.1 并按对话（OpenAI SDK `7.39.0` + axios `1.16.1` + Node 22）、请求框架、后台直接 axios、Node 内置 `fetch`（undici，联网搜索与网页登录码）及官网网页／小程序五类运行时精确输出头序与大小写（还原全小写 `x-stainless-*`、`traceparent` / `b3` / `baggage`、`X-B3-TraceId` / 空值 `X-B3-ParentSpanId`、`X-Request-ID` / `X-IDE-*` 与 undici 置顶小写 `host`/`connection`，保留 `/v3/config` 的 `Connection: close` 与空体 POST 的 `Host → Connection → Content-Length: 0` 尾序）；`client_name="SaaS"` 旧行为与第三方请求保持透传，不改动 Qoder／Trae／商汤小浣熊平台传输配置（尚未经真机 MITM 与线上真实账号回归，未确认），详见[官方客户端对照](official-client.md#没对齐或没实测的)。
- **WorkBuddy 链路按账号隔离 TCP/TLS 长连接池**：直连、共用同一代理及钉 IP 线路均按账号 UID 拆分独立 `Transport` 与 keep-alive 连接池（收紧单号空闲连接上限并增加缓存 LRU 淘汰），避免同一服务器／代理出口下多个 `X-User-Id` 在同一条 TCP 连接上交错复用；单号遇到传输层故障时仅清理该号自身空闲连接，不影响其他健康账号的长连接复用，详见[官方客户端对照](official-client.md#出站代理)。
- **按账号确定性派生连贯 Apple Silicon macOS 硬件与系统版本画像**：以账号稳定设备标识（优先复用登录 `/auth/state` 落盘的 `device_id`，同时将其大写形式同步给 `/v2/report` 的 `machineId`）为统一种子，从 27 组真实 M1–M4 Mac 机型／核心／内存配置与 7 组真实 macOS `15.2`–`15.6.1` ↔ Darwin `24.2.0`–`24.6.0` 版本中确定性派生一致的 `X-Device-Name`、`X-Client-Platform-Version` 与上报硬件字段，消除多账号全部上报同一台 `Apple M2 / 8 核 / 16 GB / macOS 15.6` 的聚合特征，且全生命周期跨登录、会话上报与行为上报同源一致，详见[官方客户端对照](official-client.md#设备与平台)。

### 变更

- **默认对齐两域官方对话请求体 `Content-Encoding: gzip` 压缩**：按官方 `5.13.2` / `5.13.4` 内置 CLI 的 `GzipRequestProcessor`（两域 `productFeatures.RequestBodyGzip` 均为 `true` 且无最小字节阈值），默认对两域官方入口的非空对话 POST 启用正文 gzip 压缩并将 `Content-Encoding: gzip` 置于 `X-Agent-Purpose` 与 `traceparent` 之间（自动跳过自定义中转与 `client_name="SaaS"` 旧行为）；若上游返回 HTTP `415` 或 `400`（`11101` gzip 无法解析）则自动回退明文重试一次，并可通过环境变量 `WB2A_UPSTREAM_GZIP=0` 关闭（两域真实线上接受度待本预发布版验证，未确认），详见[配置](configuration.md#环境变量)。

### 修复

- **修复内置 `third_party/req` 头序排序与小写系统头写出缺陷**：修正 `SortKeyValues` 严格弱序比较器并改为大小写不敏感检查 `Accept-Encoding` / `User-Agent` / `Connection` 等协议头，避免小写头触发重复头写出或默认 UA 泄漏。

## [1.16.2-beta.13] - 2026-12-28

预发布测试版，在 `1.16.2-beta.12` 的基础上修复 WorkBuddy 国际版（`www.workbuddy.ai`）因复用已关闭的 HTTP/1.1 空闲连接导致的间歇性 `503`（`write tcp ...: use of closed network connection`，[#44](https://github.com/yreidev/workbuddy2api-panel/issues/44)）。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.13`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 修复

- **修复国际版对话与联网搜索因复用陈旧空闲连接导致的间歇性 `503`**：将出站 HTTP/1.1 空闲连接池超时从 30 秒收紧至 10 秒以避开边缘节点 10–15 秒主动断连窗口，并在对话与联网搜索出站链路新增基于连接复用状态与写入阶段判定的透明单次重拨——仅当确认复用到已被对端关闭的空闲连接、尚未收到响应首字节且无重复扣费风险时，清空闲池并用新连接沿用原请求头／正文自动重试一次（新建连接失败、已收首字节、超时或代理错误绝不重试）；同时修正流空闲监控关闭顺序（先关底流再取消请求上下文），消除正常收尾竞态（[#44](https://github.com/yreidev/workbuddy2api-panel/issues/44)）。

## [1.16.2-beta.12] - 2026-12-27

预发布测试版，在 `1.16.2-beta.11` 的基础上补齐管理面板「请求记录」与「测活」在末端 `503` 场景下的失败根因留痕，便于排查国际版／国内版上游偶发断流与空正文回包（[#44](https://github.com/yreidev/workbuddy2api-panel/issues/44)）。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.12`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 修复

- **修复传输层断流、上游超时与空正文上游错误在请求记录中被泛化 `503` 掩盖的问题**：对话、测活与联网搜索（含 MCP 路径）轮转耗尽遇到传输层抖动（如 `EOF`、`connection reset`、TLS／HTTP2 断流）、上游超时或空正文 `5xx`/`4xx` 时，对外 HTTP 响应仍保持安全泛化文案不泄露内部地址，而面板「请求记录」与「测活」结果自动写入脱敏后的真实根因（遮蔽 IP 与 URL 认证信息，如 `upstream transport error: ...`、`upstream server (http 502, empty body)` 或 `upstream timeout: ...`），与真正的本地无可用号（`all accounts are temporarily unavailable`）清晰区分（[#44](https://github.com/yreidev/workbuddy2api-panel/issues/44)），详见[管理面板](panel.md#视图一览)。

## [1.16.2-beta.11] - 2026-12-27

预发布测试版，在 `1.16.2-beta.10` 的基础上对齐 WorkBuddy 官方桌面端 `5.13.x` / `5.14.1` 的在线会话生命周期（登录后会话上报、后台定时心跳与会话吊销只读探测），补齐按账号持久化的稳定设备标识（`device_id`）及管理面板配置与诊断视图，并兼容带构建元数据后缀的本机版本号。本版包含未经真实账号在线回归的上游会话协议与请求头补齐，仍保持轻量 Alpine 3.20 镜像且不含任何闭源组件；向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.11`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- **对齐 WorkBuddy 桌面端会话上报、后台心跳保活与吊销状态探测**：登录或原账号重登后自动发送 `POST /v2/plugin/auth/sessions/report` 登记在线会话并紧随首次心跳，运行期按热生效配置 `schedule.session_heartbeat_enabled`（默认 `true`）与 `schedule.session_heartbeat_minutes`（默认 `30`，优先遵循服务端建议的 `next_heartbeat_seconds` 并夹逼在 10 秒–60 分钟）发送空体 `POST /v2/plugin/auth/sessions/heartbeat`；全程不因会话接口自动触发 `refreshToken` 轮换，也不能单独替代外部 `X-Device-Token`；账号因 `12153` 或刷新失效禁用时自动只读探测 `GET /v2/plugin/auth/sessions/status` 并持久化服务端吊销详情（新增接口与设备上报头组合尚未经真实账号在线回归，未确认），详见[官方客户端对照](official-client.md)、[配置](configuration.md#定时任务)与[定时任务](tasks.md#定时任务一览)。
- **面板新增桌面端会话心跳配置、生命周期卡片与单号只读探测**：配置页「定时任务 → 桌面端会话心跳」可热调整开关与心跳间隔；账号详情抽屉新增「会话生命周期」卡片展示最近会话上报、最近心跳与服务端吊销原因／标题／正文／时间，并提供「探测会话状态」按钮（对应 `POST /panel/api/accounts/{uid}/session_status`）；会话失效判定同步识别服务端 `session_revoked`，引导使用原账号「重新登录」，详见[管理面板](panel.md#视图一览)与[面板接口](panel.md#面板接口)。

### 变更

- **每账号持久化稳定设备标识（`device_id`）并补齐登录系统版本头**：面板登录与命令行登录（`cmd/login`、`login.sh`）发起 `/v2/plugin/auth/state` 时补齐 `X-Client-Platform-Version: macos/15.6` 并将生成的 `device_id` 写入账号凭证（旧号无该字段时按 UID 稳定派生，原账号重登自动沿用），确保登录与 `sessions/report` 使用同一套设备标识，详见[官方客户端对照](official-client.md#设备与平台)。

### 修复

- **兼容带构建元数据后缀的本机版本号**：按 SemVer 2.0.0 规范在公告版本定向、面板「本次更新」历史匹配、版本信息弹窗与预发布判定中兼容并忽略本机运行版本携带的 `+build` 构建元数据后缀，避免同版本带后缀时误报「当前版本较新」或将正式版误判为预发布（发布标签、更新日志与一键更新目标仍保持严格无后缀校验）。

## [1.16.2-beta.10] - 2026-12-27

预发布测试版，在 `1.16.2-beta.9` 的基础上放宽外部设备令牌（`X-Device-Token`）长度上限以兼容桌面端长令牌，补齐 WorkBuddy 多文件／多数组 JSON 导入与 Cockpit 数组格式导出，并优化会话失效账号的「重新登录」与「解冻」按钮布局。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.10`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- **账号凭证导出新增可选「Cockpit（WorkBuddy）」数组格式**：在账号池多选「导出凭证」或账号详情抽屉导出时，默认仍为完整「网关备份」格式，可按需切为 Cockpit 数组格式导出单个 `workbuddy-cockpit-*.json` 文件（在浏览器端仅投影登录必需字段，不带代理密码、设备凭证或原始文档；基于兼容格式合成数据核对，尚未经真实 Cockpit 客户端登录回归，未确认），详见[导出到 Cockpit](cockpit-export.md)。

### 变更

- **放宽外部设备令牌（`X-Device-Token`）全链路长度上限至 64 KiB、面板推送请求体上限至 128 KiB**：覆盖静态配置、文件／按号目录热读、登录环境变量及面板推送 API，兼容桌面端含完整特征块时的数十 KiB 长令牌，仍严格拒绝换行与控制字符，详见[外部设备令牌接入](device-token.md)与[配置](configuration.md#上游)。
- **会话失效账号同时保留「重新登录」与「解冻」操作**：因 `12153 session dead` 或 `refresh session dead` 禁用时，优先高亮展示「重新登录」，同时保留「解冻」入口（表格视图收进「更多操作」，卡片与详情抽屉并列展示），便于排查确认仍可用但需手动解除限制的账号，详见[管理面板](panel.md#原账号重新登录)。

### 修复

- **修复 WorkBuddy 账号 JSON 多文件导入只取首项的问题并支持单文件多组数组**：选择或拖拽多个 JSON 文件时按批依次解析上传（每批最多 1000 个文件、合计 32 MiB、50000 项，支持嵌套数组与紧邻多数组，服务端流式解析并在面板按原文件名标注定位），同批重复 UID 去重并分项列出成功、失败、重复与坏文件计数，详见[部署与导入账号](deployment.md#添加账号)。

## [1.16.2-beta.9] - 2026-12-27

预发布测试版，在 `1.16.2-beta.8` 的基础上补齐管理面板全局与单账号外部设备令牌（`X-Device-Token`）对接状态可视化自检，并支持在配置页直接热更新 `upstream.device_token_file`。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.9`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- **面板「配置 → 上游与高级」新增外部设备令牌对接状态卡与热生效路径配置**：顶部实时展示全局对接就绪状态、生效模式、脱敏前缀与字节长度、覆盖账号数、最近更新与 TTL 到期时间，支持「立即检查」、二次确认「清空推送」与复制占位推送 `curl`；同页「出站请求 → 外部设备令牌路径」（对应 `upstream.device_token_file`）保存后立即清缓存热生效、无需重启网关，清空即移除路径配置，详见[外部设备令牌接入](device-token.md#五面板自检与常见排查)。
- **面板「账号详情抽屉」新增单账号外部设备令牌命中状态与检查接口**：新增 `GET /panel/api/accounts/{uid}/device_token`，严格按网关真实出站优先级展示该账号是否命中按号推送、按号目录、单文件、全局推送、账号凭证缓存或静态配置，明确提示按号目录／按号推送缺号未命中情况，支持立即检查、复制该账号专属按号推送 `curl` 与二次确认清除该号内存推送（全程仅展示脱敏信息，绝不回显原文）。

## [1.16.2-beta.8] - 2026-12-27

预发布测试版，在 `1.16.2-beta.7` 的基础上新增账号池原账号直接「重新登录」与身份核对能力（[#41](https://github.com/yreidev/workbuddy2api-panel/issues/41)），并补充外部设备令牌接入文档。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.8`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- **账号池支持在原账号上直接「重新登录」并校验身份**：WorkBuddy 账号因 `12153 session dead` 或 `refresh session dead` 禁用时，账号行（表格、卡片与详情抽屉）直接显示「重新登录」入口，其他账号也可从「更多操作」或详情发起，临时冷却仍保留「解冻」。授权沿用原账号的地区与出站代理，跳过新号签到与试用领取；落盘前核对 UID、企业 ID 与原账号记录，登错账号、企业不符或原记录已移除／替换时拒绝写入；更新后原样保留分组、备注、优先级与用量记录，手动禁用或上游限制（`11140`）等非会话失效禁用状态保持不自动解除并在弹窗中提示（尚未经真实账号扫码回归，未确认，[#41](https://github.com/yreidev/workbuddy2api-panel/issues/41)），详见[管理面板](panel.md#原账号重新登录)。

### 变更

- 新增[外部设备令牌接入文档](device-token.md)，集中说明面板鉴权推送 API、按号目录热读、单文件与 Docker 挂载避坑、解析优先级及面板自检排查。

### 修复

- 修复原账号重新登录与凭证替换期间的并发竞态：替换落盘后退役旧凭证对象，阻止在途旧刷新写盘覆盖新凭证或从磁盘采纳并消耗新会话刷新令牌；对话、联网搜索、保活与余额刷新遇到 `12153` 时核对当前凭证对象，防止旧请求误禁用刚重登成功的新会话；交接代理池凭证指针时保留期间并发完成的代理改绑；重登清零旧会话 `12153` 连续计数并持久化。

## [1.16.2-beta.7] - 2026-12-27

预发布测试版，在 `1.16.2-beta.6` 的基础上补齐 OAuth 登录全链路外部 `X-Device-Token` 注入与落盘、桌面端 `5.13.x` 对话请求体扩展字段以及换号缓存键与跨重启搜索会话隔离（围绕 [#38](https://github.com/yreidev/workbuddy2api-panel/issues/38) 的纯协议与调度层持续对齐，仍保持轻量 Alpine 3.20 镜像且不含任何闭源组件）。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.7`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 变更

- **OAuth 登录全链路注入外部 `X-Device-Token` 并随凭证落盘**：统一面板登录与命令行登录（`cmd/login` / `login.sh`）的外部设备令牌解析，支持可选环境变量 `CODEBUDDY_LOGIN_DEVICE_TOKEN` / `CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE`（上限 4096 字节）并在未设置时自动复用 `upstream.device_token_file`、面板推送与 `upstream.device_token`，覆盖发起授权、轮询换票与取账号全步骤；登录成功后同步将所用 `device_token` 写入账号文件，已有账号重登且未配置外部实时源时保留原值不误清，详见[配置](configuration.md#环境变量)。
- **对齐桌面端 `5.13.2` / `5.13.4`（内置 CLI `2.185.0`）对话请求体扩展字段**：`extra_vars.harnessMetadata` 新增按账号与会话稳定派生的 UUIDv7 `contextWindowId`（换号自动隔离），`extra_vars` 补齐 `interactionType: "prompt"` 并将末尾为 `tool` / `assistant` 等续步消息时的 `initiator` 补为 `"agent"`，`reasoning_summary: "auto"` 触发条件扩展支持驼峰 `reasoningEffort` 与 `thinking.type: "enabled"`（`disabled` 不触发）；客户端已显式自带的字段均原样保留（新字段组合尚未经真实账号在线回归，未确认），详见[官方客户端对照](official-client.md)。

### 修复

- 补齐多账号池换号时的隔离死角：客户端显式携带 `prompt_cache_key` 时，首次归属账号原样透传、换到其他账号时按账号独立派生稳定 UUIDv7（含重启后历史归属防护，仍绝不给未带该键的请求自动新增）；联网搜索在携带显式 `X-Conversation-ID` 时同步接入历史用号记录，补齐网关重启后的跨账号会话隔离，详见[网关与选号](gateway.md#会话粘性)。

## [1.16.2-beta.6] - 2026-12-26

预发布测试版，在 `1.16.2-beta.3` 的基础上新增全局弹窗公告与公告中心、外部设备令牌按号目录热读与鉴权推送 API、并发 401 短窗合并与入池节拍优化，并保持轻量 Alpine 3.20 双架构镜像（不含任何闭源组件）。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.6`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- 管理面板新增**全局弹窗公告与公告中心**（对应热生效配置 `panel.announcements`，默认开启）：网关启动后立即并每 15 分钟从仓库 `docs/announcements.json` 按 ETag 增量同步（主源 GitHub Raw 异常时自动回退 jsDelivr 镜像），不向远端发送本机版本或账号数据，版本与更新通道定向筛选全部在本地完成；支持普通与强提醒两类弹窗、顶部公告中心入口与命令面板检索、零外部依赖的安全 Markdown 渲染与白名单跳转按钮，详见[管理面板](panel.md#全局公告)、[配置](configuration.md#管理面板)与[安全与合规](security.md)。
- 外部设备令牌（`X-Device-Token`）新增中立的**面板鉴权推送 API**（`PUT/DELETE /panel/api/device_token`、`PUT/DELETE /panel/api/accounts/{uid}/device_token`）与脱敏状态接口（`GET /panel/api/device_token`、`POST /panel/api/device_token/refresh`）：推送令牌仅驻留进程内存、绝不落盘或回显原文，支持可选 0～86400 秒 TTL、删号自动清理及添加账号弹窗状态展示；同步将 `upstream.device_token_file` 升级为 5 秒热读、4KB 上限并支持按号目录 `<dir>/<uid>.txt` 严格隔离读取，详见[配置](configuration.md#上游)与[管理面板](panel.md#面板接口)。
- 新增热生效开关 `schedule.checkin_on_add`（默认 `false`）：面板添加或导入账号后默认不再立即紧接着触发每日签到，交由定时签到错峰执行；批量导入多账号时增加账号间随机节拍与请求取消跳过出站保护，详见[配置](configuration.md#定时任务)。

### 变更

- 对话出站请求补齐桌面端 `5.13.2` 协议头（`X-Feature-Module: local-task`、`X-Root-Request-ID`、`X-Auth-Method: bearer`、`X-Userinfo` 及 8 段 W3C `baggage` 尾部 `x-agent-intent=craft`），刷新令牌轮换与 `12153` 告警日志新增 12 位 SHA-256 短指纹（`rt_fp`）便于排查并发重放。
- 替换 README 顶部为仓库内原创中性 SVG 图标，收敛公开文档表述并在 README 与[安全与合规](security.md)补充权利方通知与下架响应通道。

### 修复

- 同一账号 5 秒短窗口内并发收到多条非 `12153` 网关 `401` 时合并仅计一次连败，避免并发请求瞬间打满降权阈值导致健康号误出池（不影响 `12153` 立即禁用逻辑），并消除 `RefreshAfter401` 失败冷却写入的并发微竞态。

## [1.16.2-beta.3] - 2026-12-26

预发布测试版，在 `1.16.2-beta.2` 的基础上补齐调试诊断模式、请求记录首字耗时与吐字速率、客户端中途取消保护、长上下文预处理优化及按需出站 gzip 压缩（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)）。向下兼容 `1.16.1` 与此前 `1.16.2-beta.*`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.3`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- 面板「配置 → 服务」新增热生效的「调试模式」开关（对应配置项 `debug` 与环境变量 `WB2A_DEBUG`，默认关闭）：开启后在「运行日志 → 系统」（实时与历史）额外输出带 `DEBUG: ` 前缀的选号、上游响应头耗时、流首帧与结束统计、空闲看门狗掐流与取消来源诊断日志，不包含提示词、响应正文、请求头或令牌（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)），详见[配置](configuration.md)与[管理面板](panel.md)。
- 面板「请求记录」的「耗时」列及移动端摘要新增首字耗时（TTFB）与吐字速率（`tok/s`，与用量页和网关流水行同口径），方便排查预填充耗时与流式生成掉速（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)），详见[管理面板](panel.md)。
- 新增出站对话请求体按需 gzip 压缩环境变量开关 `WB2A_UPSTREAM_GZIP`（设为 `1`/`true`/`on`/`yes` 开启，默认关闭）：仅面向官方 WorkBuddy 入口且请求体 ≥ 64KB、压缩后确实变小时发送 `Content-Encoding: gzip`，自定义中转、压缩无收益或压缩出错时自动回退明文（网关侧真实账号在线接受度待灰度验证，未确认，[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)），详见[配置](configuration.md#环境变量)。

### 变更

- 优化长上下文对话请求的出站预处理性能：合并选号前的多次整包 JSON 解析与改写为单趟处理，并统一按官方 `JSON.stringify` 行为不再对 `<`、`>`、`&` 做 HTML 转义（含国际版兜底系统消息路径），显著降低大上下文请求的 CPU 占用与出站体积（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)）。

### 修复

- 完善客户端中途取消的账号保护与状态归类：等上游响应头期间传输层返回未包装 `context canceled` 的错误，以及在轮转退避或排队等位期间客户端断开时，均不再给健康账号记连败或解绑会话粘性，并将请求结果统一归类为 `interrupted` 而非网关 `http_error`（[#40](https://github.com/yreidev/workbuddy2api-panel/issues/40)），详见[网关与选号](gateway.md#错误分类与账号处置)。

## [1.16.2-beta.2] - 2026-12-26

预发布测试版，在 `1.16.2-beta.1` 的基础上补齐 WorkBuddy 批量与全部测活选模型功能。向下兼容 `1.16.1` 与 `1.16.2-beta.1`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.2-beta.2`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板更新通道为 `prerelease` 时可检测并一键更新本版本。

### 新增

- WorkBuddy 账号池右上角「全部测活」与多选「批量操作 → 测活」支持选择测活模型：点击后弹出模型选择框，默认「自动（最便宜）」（按各号目录自动挑最便宜的可用模型，已过滤隐藏、渠道禁用、分组与手动屏蔽模型），也可指定本批统一使用的测活模型；国内外混选时自动标注仅单域可用的模型。对应接口 `POST /panel/api/liveness_all` 与 `POST /panel/api/accounts/batch`（`action: "liveness"`）同步支持可选 `model` 字段（[#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)），详见[管理面板](panel.md#测活)。

## [1.16.2-beta.1] - 2026-12-26

预发布测试版，用于围绕 [#38](https://github.com/yreidev/workbuddy2api-panel/issues/38) 在线验证 401 与令牌吊销排查改进。向下兼容 `1.16.1`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。本版包含未经真实账号在线回归的上游请求头补齐与换号隔离策略；Docker 镜像仅推送完整版本标签 `1.16.2-beta.1`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向 `1.16.1`；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 变更

- WorkBuddy 桌面对话请求补齐对齐官方 `5.13.2`（国内版）／`5.13.4`（国际版）的 W3C `baggage` 上下文头（含会话 ID、对话轮次 ID、提示词请求 ID、客户端发送时间戳与平台标识），并在账号已配置 `device_token` 时将 `X-Device-Token` 按需注入范围扩展至对话、联网搜索、令牌刷新、配置与模型目录拉取、容量排队及事件上报等全部第一方桌面端接口（未配置时不发送，且不向网页或小程序接口发送；新请求头组合尚未经真实账号在线回归），详见[官方客户端对照](official-client.md)与[配置](configuration.md)。

### 修复

- 换号时按账号严格隔离出站会话、轮次、消息、链路追踪与代理续传上下文（含 `X-Conversation-ID`、`X-Conversation-Request-ID`、`X-Conversation-Message-ID`、`X-Trace-ID`、`traceparent`、`baggage` 与 `harnessMetadata`）：同账号粘性多轮对话和同号内重试保持原会话与前缀缓存；因限流或故障切换到其他账号时，自动与显式传入的会话／链路标识均改为按新账号独立分配（含重启后的跨号防护），避免多账号共用同一会话与消息链路被上游识别为号池异常（围绕 [#38](https://github.com/yreidev/workbuddy2api-panel/issues/38) 的排查修复，实际线上效果待验证），详见[网关与选号](gateway.md#会话粘性)与[官方客户端对照](official-client.md)。

## [1.16.1] - 2026-12-26

向下兼容 `1.16.0`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。

### 变更

- 同步各平台官方客户端默认请求身份与请求头：WorkBuddy 国内版更新至 `5.13.2`（内置 CLI `2.185.0`）、国际版更新至 `5.13.4`（内置 CLI 升级至 `2.185.0`），两域对话与联网搜索统一发送 `X-Agent-Core: agent-cli`，两域登录发起授权补齐设备身份头，桌面端对话模型请求补发空值 `X-Feature-Module` 头并按官方区分请求框架与计费服务的 `X-Request-ID` 格式；Qoder 双域 CLI 与 Linux 原生 UMID 提取包更新至 `1.2.6`，Trae 国内版更新至 `3.4.44`（构建 `2.3.124243`）（新版本组合尚未用真实账号在线回归），详见[官方客户端对照](official-client.md)。

### 修复

- 修复上游长时间无输出触发空闲看门狗（`upstream.idle_timeout_seconds`）掐流时，流式对话被误判成客户端断开（记 `interrupted`、仍按成功计账且流尾缺失终态）以及非流式被混报为 `502` 的问题：现客户端仍在线时，已写出响应字节的流式请求会补齐截断终态（`finish_reason: "length"` 与 `[DONE]`）并记为 `stream_error`，未写出首字节或非流式聚合中途超时返回 `503 upstream_timeout`；同时修复首字节前客户端主动取消被误记健康账号连败、解绑粘性并进入换号退避的问题（记为 `499 interrupted`），详见[网关与选号](gateway.md#流式输出)与[常见问题](faq.md)（[#35](https://github.com/yreidev/workbuddy2api-panel/issues/35)）。
- 修复免费版个人号升级或充值套餐后，面板仍把已被上游汇总排除的体验版旧免费包计入最早到期批次与临期统计的问题，并与官方汇总口径对齐；同时将账号列表与详情抽屉的到期倒计时改为按北京时间自然日计算（24 小时内保留分钟／小时），不再因向上取整多显示 1 天（[#34](https://github.com/yreidev/workbuddy2api-panel/issues/34)）。
- 补充 HTTP 401 触发按需刷新令牌的成功／失败运行日志（含刷新前后过期剩余时间）及因 `12153` 禁用账号时的告警日志，并在刷新拿到新令牌后原位重发仍返回非 `12153` 的 401 时启用 60 秒防抖保护（重新登录换入新令牌或主动刷新成功后立即解除），避免上游持续 401 时每次请求反复轮换一次性刷新令牌，详见[官方客户端对照](official-client.md#刷新令牌)。

## [1.16.0] - 2026-12-17

正式版汇总自 `1.15.3` 以来的全部用户可见变更（代码与 `1.16.0-rc.1` 一致，原有账号凭证、密钥与日志数据原样保留，无数据结构迁移；从 `1.15.x` 正式版直升时面板「本次更新」会自动跳过中间预发布条目）。升级注意：存量 `socks5://` 代理（含代理池与环境变量）自本版起改为由网关本地解析域名（对齐 `curl`），如需保留由代理解析域名的原行为，请改用 `socks5h://`（面板「代理池」支持多选后一键切换并自动重测，详见[部署](deployment.md)与[按号代理与代理池](proxy.md)）。Docker 镜像提供 `linux/amd64` 与 `linux/arm64` 双架构（`1.16.0`、`1.16`、`1`、`latest`、`main` 与 `sha-xxxxxxx`）。

### 新增

- 开放 WorkBuddy 国际版个人号每日签到：定时签到、面板单号操作、面板登录与导入、`cmd/signin` 及 `login.sh`（落盘后按登录域签到，跳过企业号与已绑代理账号；源码变更时自动重新编译）现均支持国际版个人号每日签到，国际版企业号以及国际版成长任务与连登兑换继续跳过（真实国际版个人免费号已实测，付费号与企业号暂未实测，[#30](https://github.com/yreidev/workbuddy2api-panel/issues/30)），详见[定时任务](tasks.md)与[管理面板](panel.md)。
- 账号优先级支持负数，范围由 `0～99` 放宽至 `-99～99`（默认仍为 `0`，数字越小越先用），覆盖 WorkBuddy 与多平台账号的单号和批量设置；面板优先级输入新增「置顶 -99」「高优先 -1」「默认 0」「备用 +10」快捷预设，账号表格新增可排序的优先级列，卡片视图下拉支持按优先级排序（[#29](https://github.com/yreidev/workbuddy2api-panel/issues/29)），详见[网关与选号](gateway.md)与[管理面板](panel.md)。
- 面板大号池分页与分域统计：为 WorkBuddy 账号、多平台账号、平台历史累计用量、到期提醒明细、代理列表、积分构成账号对比、逐包明细与平台额度全面补齐分页（常规列表默认每页 24 项，明细与平台额度默认每页 12 项，每页条数记在浏览器，切换筛选自动回首页，平台额度仅按当前页查询缺少缓存的账号）；多选统一为「全选本页 / 取消本页 → 选择全部 N 个 → 取消全选」且翻页保留勾选；同时存在国内版与国际版账号时，账号池与积分构成页展示两域各自的账号数、可用数与剩余 / 总积分并支持点击切换地区筛选；积分到期分布柱状图超过 12 个活跃账号时自动折叠其余系列（[#31](https://github.com/yreidev/workbuddy2api-panel/issues/31)），详见[管理面板](panel.md)与[按号代理与代理池](proxy.md)。
- 实验接入「商汤小浣熊 国内（`raccoon:cn`）」上游（官方桌面端 `1.3.2`），支持双运行时指纹模拟、全部三协议入口的流式／非流式文本、思考档位规范化与客户端工具调用、模型目录与积分余额查询；面板支持 Loopback 网页授权、微信扫码登录与官方凭证导入、桌面端登录奖励与手动「领移动分」按钮及 `22:00` 保活续期（受验证码保护的签到与短信登录不自动执行；令牌长期轮换、微信扫码端到端与移动分延迟风控回扣仍待更多反馈，[#25](https://github.com/yreidev/workbuddy2api-panel/issues/25)），详见[多平台上游](multi-platform.md)与[官方客户端对照](official-client.md)。
- 模型路由（`model_routes`）新增有序多目标候选池（`targets`，兼容单目标 `target`）、单 `*` 前缀捕获映射（如 `trae:*`）与「覆盖目录模型」（`override_catalog`）开关：支持触发 `6004` 模型级限额、套餐无权或渠道满载时在同次请求内自动顺延至下一候选，首包发出或已建计费会话后锁死防重复扣费；不含 `*` 且对当前调用者可见的精确路由名自动透出到 `GET /v1/models`（附 `routed_to`）；面板支持添加、排序备选目标与「试一下」实时预览展开链（[#20](https://github.com/yreidev/workbuddy2api-panel/issues/20)、[#21](https://github.com/yreidev/workbuddy2api-panel/issues/21)、[#24](https://github.com/yreidev/workbuddy2api-panel/issues/24)），详见[配置](configuration.md#模型路由)与[接口说明](api.md#模型路由)。
- 新增渠道级禁用模型（`models.blocked`）与账号分组级「这组号不接的模型」（`blocked_models`），支持 `*` 通配且保存即生效；`/v1/models` 自动过滤当前密钥范围内全部可用账号均确定性拒接的模型；「模型与档位 → 模型能力」及平台账号详情抽屉新增「显示已屏蔽」筛选开关（默认关闭隐藏），并联动过滤测活、屏蔽与路由候选下拉（[#20](https://github.com/yreidev/workbuddy2api-panel/issues/20)、[#21](https://github.com/yreidev/workbuddy2api-panel/issues/21)），详见[配置](configuration.md#隐藏模型与渠道级禁用)与[管理面板](panel.md)。
- Qoder / Trae 首包前遇到明确套餐或模型无权错误（如 `MODEL_PAID_CONFIRM_REQUIRED`、`10404`、`100403`）时，自动将该模型记入账号 `auto_blocked_models` 并当场换号（不冷却整号）；Qoder 配额耗尽码（`110`、`112`–`119`、`122`）对齐官方 CLI 按 `429` 冷却换号（[#20](https://github.com/yreidev/workbuddy2api-panel/issues/20)）。
- 面板「配置 → 定时任务」新增 Token 保活「提前续期窗口」（`schedule.keepalive_renew_before`，默认 `168h`）及「任务间隔与随机抖动」配置（`task_slot_jitter`、`task_kind_stagger`、`task_account_delay`、`task_account_jitter`，保存即生效，设 `0` 可关闭），定时保活默认仅刷新距过期不足 7 天或无到期时间的账号（[#22](https://github.com/yreidev/workbuddy2api-panel/issues/22)），详见[配置](configuration.md)与[定时任务](tasks.md)。
- 面板「密钥」页新增只读「管理员密钥」用量卡片，按北京时间零点展示今日与累计的请求次数、已知 Token 及按平台单位隔离的扣费积分；管理员与客户端密钥均支持一键跳转至 `#/usage?key=...` 按密钥筛选明细（[#13](https://github.com/yreidev/workbuddy2api-panel/issues/13)），详见[管理面板](panel.md)。
- Trae 国内版账号（`traework:cn`／`traecode:cn`，同账号双通道只签一次）支持每日自动与手动签到（含「Trae 一键签到」、批量签到、领取后刷新官方额度并解除临时冷却）；Qoder 因官方自 2026-11-19 取消免费号每日领分且受设备风控限制暂不接入（[#14](https://github.com/yreidev/workbuddy2api-panel/issues/14)），详见[多平台上游](multi-platform.md)与[定时任务](tasks.md)。
- `/v1/models` 补充 `modalities` 与 `supported_reasoning_levels` 字段以兼容 Magpie 等按通用字段识别能力的客户端，原有 `supports_images` 与 `reasoning_supported_efforts` 保持不变（[#15](https://github.com/yreidev/workbuddy2api-panel/issues/15)），详见[接口说明](api.md)。

### 变更

- 区分 `socks5://` 与 `socks5h://` 解析语义：在网关环境变量代理、代理池与出口探测中，`socks5://` 改为网关本地解析域名（IPv4 优先、IPv6 兜底，多 IP 失败自动回退），`socks5h://` 保持由代理解析，隧道内 HTTP `Host`、TLS SNI 与证书校验均沿用原域名；面板「代理池」批量导入新增 `SOCKS5（本地解析）` 与 `SOCKS5H（代理解析）` 默认协议选项，多选后可在底部一键切换（保留原密码并立即重测，与已有代理冲突时整批撤回）；端口实际返回 HTTP 响应时补充中文排查提示（尚未经真实代理连接官方上游实测，[#28](https://github.com/yreidev/workbuddy2api-panel/issues/28)），详见[按号代理与代理池](proxy.md)、[配置](configuration.md)与[部署](deployment.md)。
- 优化大号池前后端性能：后端代理视图与账号代理映射建立索引，消除随账号与代理数量平方增长的查询开销；账号池与代理页按规模自适应放宽轮询间隔（5 秒 / 15 秒 / 30 秒），仅在存在冷却或限流倒计时时按秒刷新（[#31](https://github.com/yreidev/workbuddy2api-panel/issues/31)）。
- 同步各平台官方客户端默认请求身份：WorkBuddy 国内版更新至 `5.13.1`（内置 CLI `2.185.0`，对话与联网搜索补齐 `X-Agent-Core: agent-cli`，登录补齐设备身份头，双域对话 `X-Stainless-Package-Version` 升级至 `7.39.0`），WorkBuddy 国际版更新至 `5.12.5`（内置 CLI 保持 `2.181.0`，并将国际版签到下发的一次性免费积分包 `TCACA_code_053_E7ena9i4Ov` 纳入免费／一次性包分类），Trae 国内版更新至 `3.4.36`（构建 `2.3.118016`），Qoder 双域 CLI 与 Linux 原生 UMID 提取包更新至 `1.1.112`，详见[官方客户端对照](official-client.md)。
- 上游返回模型池使用限额（业务码 `14024`）时，仅冷却该账号对应的单个模型并自动换号，不再把整号按余额耗尽停用，详见[网关与选号](gateway.md#错误分类与账号处置)。
- 整理管理面板全站 11 个页面的桌面端、移动端及深色模式排版与交互（保留原版浅冷灰画布、浮起卡片质感、柔和彩底徽章与彩色胶囊图表）：压缩账号池首屏、积分到期提醒默认折叠为单行临期摘要、筛选条件与状态筛选同步到地址栏、低频及高危单号操作收进更多菜单、代理池展示正在等待代理的具体账号名；「积分构成」保持按账号分色并在左轴以红／橙突出临期批次，详见[管理面板](panel.md)。
- 开启跨域负载均衡时，`/v1/models` 中不带前缀的同名模型仅声明各可选域共有的视觉与思考档位能力，避免请求被分到不支持的域；需要某域特有能力时请选带 `cn:`／`global:` 前缀的模型（[#15](https://github.com/yreidev/workbuddy2api-panel/issues/15)）。

### 修复

- 修复单号签到失败在查到余额时被误报为成功、部分非「已签到」业务错误或句中片段被误判为今日已签（兼容国际版重复签到返回的业务码 `10001`「今天已签到，请明天再来」），以及 `login.sh` 国际版登录仍向国内站发起签到的问题，并兼容签到接口返回 `daily_credit` 与 `bonus_credit` 时的积分统计回落（[#30](https://github.com/yreidev/workbuddy2api-panel/issues/30)）。
- 修复面板积分统计将已禁用账号的缓存余量计入汇总的问题：账号池顶部积分合计、积分到期提醒与「积分构成」（含 `GET /panel/api/packages`）均排除已禁用账号及已停止派发的 Trae／Qoder 账号（存在禁用号时注明「不含已禁用」），账号恢复后自动刷新（[#26](https://github.com/yreidev/workbuddy2api-panel/issues/26)）。
- 修复一次性刷新令牌因超时／5xx 重发、资料同步失败或并发轮换被重放吊销导致 `12153` 的问题：拿到新令牌后立即落盘保存，仅在请求未发出的连接失败或 `429` 时安全重试，避免高并发前后脚重复轮换（[#22](https://github.com/yreidev/workbuddy2api-panel/issues/22)）。
- 修复 Trae 国内版签到因沿用网页端协议与 UUIDv4 设备 ID 稳定报 `code=9004`／`9074` 的问题：对齐官方桌面端协议，新授权默认生成 16 位数字 `device_id`，已有旧账号可重登或在「账号池 → 设置」中粘贴本地客户端 `did`（每台设备每日限签 1 个账号，同设备签第 2 个号提示 `code=9095`，[#19](https://github.com/yreidev/workbuddy2api-panel/issues/19)）。
- 修复孤立 DSML 结束标签透出正文或导致空回复回合静默空转的问题：已有可见正文或工具调用时自动剥离，整条空回复按上游流异常收尾（Responses 返回 `response.failed`、Anthropic 返回 `error`、非流式返回 `502`），不冷却账号并退还密钥次数（[#16](https://github.com/yreidev/workbuddy2api-panel/issues/16)）。
- 修复跨时区时间写入用量账本时的本地时区对齐问题（如 UTC 环境下写入北京时间样本不再产生 8 小时入桶偏移）。
- 修复面板导入与扫码登录新增 WorkBuddy 国内个人号时顺带签到未标「今日已签」、幂等提示阻断弹窗关闭与初始余额未同步快过期积分及最早到期批次的问题；同步修复「积分构成 → 积分到期分布」悬停提示卡片被滚动容器裁剪（[#17](https://github.com/yreidev/workbuddy2api-panel/issues/17)）、1440px 宽屏表格右侧裁切、用量均值标签遮挡柱体、移动端导航抽屉与配置标签栏排版、单号改绑代理未回显当前已绑池、详情抽屉误点遮罩丢草稿、整号解冻残留冷却文案及运行日志级别高亮区分大小写等问题。

## [1.16.0-rc.1] - 2026-12-16

发布候选版，代码与 `1.16.0-beta.15` 一致，正式进入 `1.16.0` 冻结验收阶段。下述条目汇总自 `1.15.3` 以来的全部用户可见变更（原有账号凭证、密钥与日志数据原样保留，无数据结构迁移）。升级注意：存量 `socks5://` 代理（含代理池与环境变量）自本版起改为由网关本地解析域名（对齐 `curl`），如需保留由代理解析域名的原行为，请改用 `socks5h://`（面板「代理池」支持多选后一键切换并自动重测）。Docker 镜像仅推送完整版本标签 `1.16.0-rc.1`（`linux/amd64` 与 `linux/arm64`），固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- 开放 WorkBuddy 国际版个人号每日签到：定时签到、面板单号操作、面板登录与导入、`cmd/signin` 及 `login.sh`（落盘后按登录域签到，跳过企业号与已绑代理账号；源码变更时自动重新编译）现均支持国际版个人号每日签到，国际版企业号以及国际版成长任务与连登兑换继续跳过（真实国际版个人免费号已实测，付费号与企业号暂未实测，[#30](https://github.com/yreidev/workbuddy2api-panel/issues/30)），详见[定时任务](tasks.md)与[管理面板](panel.md)。
- 账号优先级支持负数，范围由 `0～99` 放宽至 `-99～99`（默认仍为 `0`，数字越小越先用），覆盖 WorkBuddy 与多平台账号的单号和批量设置；面板优先级输入新增「置顶 -99」「高优先 -1」「默认 0」「备用 +10」快捷预设，账号表格新增可排序的优先级列，卡片视图下拉支持按优先级排序（[#29](https://github.com/yreidev/workbuddy2api-panel/issues/29)），详见[网关与选号](gateway.md)与[管理面板](panel.md)。
- 面板大号池分页与分域统计：为 WorkBuddy 账号、多平台账号、平台历史累计用量、到期提醒明细、代理列表、积分构成账号对比、逐包明细与平台额度全面补齐分页（常规列表默认每页 24 项，明细与平台额度默认每页 12 项，每页条数记在浏览器，切换筛选自动回首页，平台额度仅按当前页查询缺少缓存的账号）；多选统一为「全选本页 / 取消本页 → 选择全部 N 个 → 取消全选」且翻页保留勾选；同时存在国内版与国际版账号时，账号池与积分构成页展示两域各自的账号数、可用数与剩余 / 总积分并支持点击切换地区筛选；积分到期分布柱状图超过 12 个活跃账号时自动折叠其余系列（[#31](https://github.com/yreidev/workbuddy2api-panel/issues/31)），详见[管理面板](panel.md)与[按号代理与代理池](proxy.md)。
- 实验接入「商汤小浣熊 国内（`raccoon:cn`）」上游（官方桌面端 `1.3.2`），支持双运行时指纹模拟、全部三协议入口的流式／非流式文本、思考档位规范化与客户端工具调用、模型目录与积分余额查询；面板支持 Loopback 网页授权、微信扫码登录与官方凭证导入、桌面端登录奖励与手动「领移动分」按钮及 `22:00` 保活续期（受验证码保护的签到与短信登录不自动执行；令牌长期轮换、微信扫码端到端与移动分延迟风控回扣仍待更多反馈，[#25](https://github.com/yreidev/workbuddy2api-panel/issues/25)），详见[多平台上游](multi-platform.md)与[官方客户端对照](official-client.md)。
- 模型路由（`model_routes`）新增有序多目标候选池（`targets`，兼容单目标 `target`）、单 `*` 前缀捕获映射（如 `trae:*`）与「覆盖目录模型」（`override_catalog`）开关：支持触发 `6004` 模型级限额、套餐无权或渠道满载时在同次请求内自动顺延至下一候选，首包发出或已建计费会话后锁死防重复扣费；不含 `*` 且对当前调用者可见的精确路由名自动透出到 `GET /v1/models`（附 `routed_to`）；面板支持添加、排序备选目标与「试一下」实时预览展开链（[#20](https://github.com/yreidev/workbuddy2api-panel/issues/20)、[#21](https://github.com/yreidev/workbuddy2api-panel/issues/21)、[#24](https://github.com/yreidev/workbuddy2api-panel/issues/24)），详见[配置](configuration.md#模型路由)与[接口说明](api.md#模型路由)。
- 新增渠道级禁用模型（`models.blocked`）与账号分组级「这组号不接的模型」（`blocked_models`），支持 `*` 通配且保存即生效；`/v1/models` 自动过滤当前密钥范围内全部可用账号均确定性拒接的模型；「模型与档位 → 模型能力」及平台账号详情抽屉新增「显示已屏蔽」筛选开关（默认关闭隐藏），并联动过滤测活、屏蔽与路由候选下拉（[#20](https://github.com/yreidev/workbuddy2api-panel/issues/20)、[#21](https://github.com/yreidev/workbuddy2api-panel/issues/21)），详见[配置](configuration.md#隐藏模型与渠道级禁用)与[管理面板](panel.md)。
- Qoder / Trae 首包前遇到明确套餐或模型无权错误（如 `MODEL_PAID_CONFIRM_REQUIRED`、`10404`、`100403`）时，自动将该模型记入账号 `auto_blocked_models` 并当场换号（不冷却整号）；Qoder 配额耗尽码（`110`、`112`–`119`、`122`）对齐官方 CLI 按 `429` 冷却换号（[#20](https://github.com/yreidev/workbuddy2api-panel/issues/20)）。
- 面板「配置 → 定时任务」新增 Token 保活「提前续期窗口」（`schedule.keepalive_renew_before`，默认 `168h`）及「任务间隔与随机抖动」配置（`task_slot_jitter`、`task_kind_stagger`、`task_account_delay`、`task_account_jitter`，保存即生效，设 `0` 可关闭），定时保活默认仅刷新距过期不足 7 天或无到期时间的账号（[#22](https://github.com/yreidev/workbuddy2api-panel/issues/22)），详见[配置](configuration.md)与[定时任务](tasks.md)。
- 面板「密钥」页新增只读「管理员密钥」用量卡片，按北京时间零点展示今日与累计的请求次数、已知 Token 及按平台单位隔离的扣费积分；管理员与客户端密钥均支持一键跳转至 `#/usage?key=...` 按密钥筛选明细（[#13](https://github.com/yreidev/workbuddy2api-panel/issues/13)），详见[管理面板](panel.md)。
- Trae 国内版账号（`traework:cn`／`traecode:cn`，同账号双通道只签一次）支持每日自动与手动签到（含「Trae 一键签到」、批量签到、领取后刷新官方额度并解除临时冷却）；Qoder 因官方自 2026-11-19 取消免费号每日领分且受设备风控限制暂不接入（[#14](https://github.com/yreidev/workbuddy2api-panel/issues/14)），详见[多平台上游](multi-platform.md)与[定时任务](tasks.md)。
- `/v1/models` 补充 `modalities` 与 `supported_reasoning_levels` 字段以兼容 Magpie 等按通用字段识别能力的客户端，原有 `supports_images` 与 `reasoning_supported_efforts` 保持不变（[#15](https://github.com/yreidev/workbuddy2api-panel/issues/15)），详见[接口说明](api.md)。

### 变更

- 区分 `socks5://` 与 `socks5h://` 解析语义：在网关环境变量代理、代理池与出口探测中，`socks5://` 改为网关本地解析域名（IPv4 优先、IPv6 兜底，多 IP 失败自动回退），`socks5h://` 保持由代理解析，隧道内 HTTP `Host`、TLS SNI 与证书校验均沿用原域名；面板「代理池」批量导入新增 `SOCKS5（本地解析）` 与 `SOCKS5H（代理解析）` 默认协议选项，多选后可在底部一键切换（保留原密码并立即重测，与已有代理冲突时整批撤回）；端口实际返回 HTTP 响应时补充中文排查提示（尚未经真实代理连接官方上游实测，[#28](https://github.com/yreidev/workbuddy2api-panel/issues/28)），详见[按号代理与代理池](proxy.md)、[配置](configuration.md)与[部署](deployment.md)。
- 优化大号池前后端性能：后端代理视图与账号代理映射建立索引，消除随账号与代理数量平方增长的查询开销；账号池与代理页按规模自适应放宽轮询间隔（5 秒 / 15 秒 / 30 秒），仅在存在冷却或限流倒计时时按秒刷新（[#31](https://github.com/yreidev/workbuddy2api-panel/issues/31)）。
- 同步各平台官方客户端默认请求身份：WorkBuddy 国内版更新至 `5.13.1`（内置 CLI `2.185.0`，对话与联网搜索补齐 `X-Agent-Core: agent-cli`，登录补齐设备身份头，双域对话 `X-Stainless-Package-Version` 升级至 `7.39.0`），WorkBuddy 国际版更新至 `5.12.5`（内置 CLI 保持 `2.181.0`，并将国际版签到下发的一次性免费积分包 `TCACA_code_053_E7ena9i4Ov` 纳入免费／一次性包分类），Trae 国内版更新至 `3.4.36`（构建 `2.3.118016`），Qoder 双域 CLI 与 Linux 原生 UMID 提取包更新至 `1.1.112`，详见[官方客户端对照](official-client.md)。
- 上游返回模型池使用限额（业务码 `14024`）时，仅冷却该账号对应的单个模型并自动换号，不再把整号按余额耗尽停用，详见[网关与选号](gateway.md#错误分类与账号处置)。
- 整理管理面板全站 11 个页面的桌面端、移动端及深色模式排版与交互（保留原版浅冷灰画布、浮起卡片质感、柔和彩底徽章与彩色胶囊图表）：压缩账号池首屏、积分到期提醒默认折叠为单行临期摘要、筛选条件与状态筛选同步到地址栏、低频及高危单号操作收进更多菜单、代理池展示正在等待代理的具体账号名；「积分构成」保持按账号分色并在左轴以红／橙突出临期批次，详见[管理面板](panel.md)。
- 开启跨域负载均衡时，`/v1/models` 中不带前缀的同名模型仅声明各可选域共有的视觉与思考档位能力，避免请求被分到不支持的域；需要某域特有能力时请选带 `cn:`／`global:` 前缀的模型（[#15](https://github.com/yreidev/workbuddy2api-panel/issues/15)）。

### 修复

- 修复单号签到失败在查到余额时被误报为成功、部分非「已签到」业务错误或句中片段被误判为今日已签（兼容国际版重复签到返回的业务码 `10001`「今天已签到，请明天再来」），以及 `login.sh` 国际版登录仍向国内站发起签到的问题，并兼容签到接口返回 `daily_credit` 与 `bonus_credit` 时的积分统计回落（[#30](https://github.com/yreidev/workbuddy2api-panel/issues/30)）。
- 修复面板积分统计将已禁用账号的缓存余量计入汇总的问题：账号池顶部积分合计、积分到期提醒与「积分构成」（含 `GET /panel/api/packages`）均排除已禁用账号及已停止派发的 Trae／Qoder 账号（存在禁用号时注明「不含已禁用」），账号恢复后自动刷新（[#26](https://github.com/yreidev/workbuddy2api-panel/issues/26)）。
- 修复一次性刷新令牌因超时／5xx 重发、资料同步失败或并发轮换被重放吊销导致 `12153` 的问题：拿到新令牌后立即落盘保存，仅在请求未发出的连接失败或 `429` 时安全重试，避免高并发前后脚重复轮换（[#22](https://github.com/yreidev/workbuddy2api-panel/issues/22)）。
- 修复 Trae 国内版签到因沿用网页端协议与 UUIDv4 设备 ID 稳定报 `code=9004`／`9074` 的问题：对齐官方桌面端协议，新授权默认生成 16 位数字 `device_id`，已有旧账号可重登或在「账号池 → 设置」中粘贴本地客户端 `did`（每台设备每日限签 1 个账号，同设备签第 2 个号提示 `code=9095`，[#19](https://github.com/yreidev/workbuddy2api-panel/issues/19)）。
- 修复孤立 DSML 结束标签透出正文或导致空回复回合静默空转的问题：已有可见正文或工具调用时自动剥离，整条空回复按上游流异常收尾（Responses 返回 `response.failed`、Anthropic 返回 `error`、非流式返回 `502`），不冷却账号并退还密钥次数（[#16](https://github.com/yreidev/workbuddy2api-panel/issues/16)）。
- 修复跨时区时间写入用量账本时的本地时区对齐问题（如 UTC 环境下写入北京时间样本不再产生 8 小时入桶偏移）。
- 修复面板导入与扫码登录新增 WorkBuddy 国内个人号时顺带签到未标「今日已签」、幂等提示阻断弹窗关闭与初始余额未同步快过期积分及最早到期批次的问题；同步修复「积分构成 → 积分到期分布」悬停提示卡片被滚动容器裁剪（[#17](https://github.com/yreidev/workbuddy2api-panel/issues/17)）、1440px 宽屏表格右侧裁切、用量均值标签遮挡柱体、移动端导航抽屉与配置标签栏排版、单号改绑代理未回显当前已绑池、详情抽屉误点遮罩丢草稿、整号解冻残留冷却文案及运行日志级别高亮区分大小写等问题。

## [1.16.0-beta.15] - 2026-12-16

预发布测试版，原有账号凭证、密钥与日志数据原样保留。升级注意：存量 `socks5://` 代理（含代理池与环境变量）自本版起改为由网关本地解析域名（对齐 `curl`），如需保留由代理解析域名的原行为，请改用 `socks5h://`（面板「代理池」支持多选后一键切换并自动重测）。Docker 镜像仅推送完整版本标签 `1.16.0-beta.15`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- 开放 WorkBuddy 国际版个人号每日签到：定时签到、面板单号操作、面板登录与导入、`cmd/signin` 及 `login.sh`（凭证落盘后按登录域签到，跳过企业号与已绑代理账号；源码变更时自动重新编译）现均支持国际版个人号每日签到，国际版企业号以及国际版成长任务与连登兑换继续跳过（[#30](https://github.com/yreidev/workbuddy2api-panel/issues/30)），详见[定时任务](tasks.md)与[管理面板](panel.md)。
- 账号优先级支持负数，范围由 `0～99` 放宽至 `-99～99`（默认仍为 `0`，数字越小越先用），覆盖 WorkBuddy 与多平台账号的单号和批量设置，无需逐个调高其余默认账号即可单独提权；面板优先级输入新增「置顶 -99」「高优先 -1」「默认 0」「备用 +10」快捷预设，账号表格新增可排序的优先级列，卡片视图下拉支持按优先级排序（[#29](https://github.com/yreidev/workbuddy2api-panel/issues/29)），详见[网关与选号](gateway.md)与[管理面板](panel.md)。
- 面板大号池分页与分域统计：为 WorkBuddy 账号、多平台账号、平台历史累计用量、到期提醒明细、代理列表、积分构成账号对比、逐包明细与平台额度全面补齐分页（常规列表默认每页 24 项，明细与平台额度默认每页 12 项，每页条数记在浏览器，切换筛选自动回到首页，平台额度仅按当前页查询缺少缓存的账号）；多选统一为「全选本页 / 取消本页 → 选择全部 N 个 → 取消全选」且翻页保留勾选；同时存在国内版与国际版账号时，账号池与积分构成页展示两域各自的账号数、可用数与剩余 / 总积分，跟随搜索与分组并支持点击切换地区筛选；积分到期分布柱状图超过 12 个活跃账号时自动折叠其余系列（[#31](https://github.com/yreidev/workbuddy2api-panel/issues/31)），详见[管理面板](panel.md)与[按号代理与代理池](proxy.md)。

### 变更

- WorkBuddy 国际版出站请求默认桌面端身份更新至 `5.12.5`（内置 CLI 保持 `2.181.0`），同步更新国际版桌面端构建提交号与发布时间；国际版每日签到下发的一次性免费积分包 `TCACA_code_053_E7ena9i4Ov` 已纳入免费／一次性包分类，详见[官方客户端对照](official-client.md)。
- 区分 `socks5://` 与 `socks5h://` 解析语义：在网关环境变量代理、代理池与出口探测中，`socks5://` 改为网关本地解析域名（IPv4 优先、IPv6 兜底，多 IP 失败自动回退），`socks5h://` 保持由代理解析，隧道内 HTTP `Host`、TLS SNI 与证书校验均沿用原域名；面板「代理池」批量导入新增 `SOCKS5（本地解析）` 与 `SOCKS5H（代理解析）` 默认协议选项，多选后可在底部一键切换 `socks5://` 与 `socks5h://`（保留原密码并立即重测，与已有代理冲突时整批撤回）；端口实际返回 HTTP 响应时补充中文排查提示（[#28](https://github.com/yreidev/workbuddy2api-panel/issues/28)），详见[按号代理与代理池](proxy.md)、[配置](configuration.md)与[部署](deployment.md)。
- 优化大号池前后端性能：后端代理视图与账号代理映射建立索引以消除随账号与代理数量平方增长的查询开销；账号池与代理页按规模自适应放宽轮询间隔（5 秒 / 15 秒 / 30 秒），仅在存在冷却或限流倒计时时按秒刷新（[#31](https://github.com/yreidev/workbuddy2api-panel/issues/31)）。

### 修复

- 修复单号签到失败在查到余额时被误报为成功、部分非「已签到」业务错误或句中片段被误判为今日已签（兼容国际版重复签到返回的业务码 `10001`「今天已签到，请明天再来」），以及 `login.sh` 国际版登录仍向国内站发起签到的问题，并兼容签到接口返回 `daily_credit` 与 `bonus_credit` 时的积分统计回落（[#30](https://github.com/yreidev/workbuddy2api-panel/issues/30)）。

## [1.16.0-beta.14] - 2026-12-14

预发布测试版，向下兼容 `1.16.0-beta.13`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.14`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 变更

- WorkBuddy 国内版出站请求默认桌面端身份更新至 `5.13.1`（内置 CLI 同步至 `2.185.0`），同步更新国内版桌面端构建提交号与发布时间；双域对话请求 `X-Stainless-Package-Version` 升级至 `7.39.0`，国内版对话与联网搜索补齐 `X-Agent-Core: agent-cli`，国内版登录发起授权补齐设备身份头（`X-Device-Id`、`X-Channel-Device-Id`、`X-Device-Name`）；Trae 国内版同步至 `3.4.36`（构建 `2.3.118016`），Qoder 双域 CLI 与 Linux 原生 UMID 提取包同步至 `1.1.112`，详见[官方客户端对照](official-client.md)。
- 上游返回模型池使用限额（业务码 `14024`）时，仅冷却该账号对应的单个模型并自动换号，不再把整号按余额耗尽停用，同一账号切换其他模型仍可正常使用，详见[网关与选号](gateway.md#错误分类与账号处置)。

## [1.16.0-beta.13] - 2026-12-14

预发布测试版，向下兼容 `1.16.0-beta.12`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.13`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 变更

- WorkBuddy 国际版出站请求默认桌面端身份更新至 `5.12.4`（内置 CLI 保持 `2.181.0`），同步更新国际版桌面端构建提交号与发布时间；Trae 国内版客户端版本、构建号与推理侧 TTNet UA 同步更新至 `3.4.35`（构建 `2.3.117616`、`TTNetVersion:5cd600d7 2026-09-15`）；Qoder 国内／国际版 OpenAPI 与 COSY 请求身份及 Linux 原生 UMID 提取包同步更新至官方 CLI `1.1.111`，详见[官方客户端对照](official-client.md)。

## [1.16.0-beta.12] - 2026-12-14

预发布测试版，向下兼容 `1.16.0-beta.11`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.12`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- 实验接入「商汤小浣熊 国内（`raccoon:cn`）」上游，按官方桌面端 `1.3.2`（Electron `41.0.1` + 内置 `box-agent-acp 1.0.8`）实现双运行时 TLS 与 HTTP/1.1 线序指纹模拟，支持全部三协议入口（Chat Completions、Anthropic Messages、Responses）的流式／非流式文本、思考档位规范化与客户端工具调用，并完整保留官方模型目录中的全部对话模型（含 3 个默认内部模型）与积分余额分项查询（[#25](https://github.com/yreidev/workbuddy2api-panel/issues/25)），详见[多平台上游](multi-platform.md)与[官方客户端对照](official-client.md)。
- 管理面板「账号池 → 添加账号」支持商汤小浣熊的浏览器 Loopback 授权（随机空闲本地端口，不与 Trae 端口冲突）、微信扫码登录与官方凭证 JSON 导入（重登或重导入自动保留原持久化设备画像），登录后自动完成可信设备绑定、首次心跳与一次性桌面端登录奖励（`+3000` 积分，已领自动跳过）；账号卡片与详情抽屉额外提供「领移动分」手动按钮（一次性 `+3000` 积分，不改动桌面端可信设备绑定）；`22:00` 保活排程与「全部保活」同步覆盖商汤小浣熊的按需令牌续期与低频设备心跳（受验证码保护的每日签到与短信登录不自动执行），详见[定时任务](tasks.md)与[管理面板](panel.md)。

## [1.16.0-beta.11] - 2026-12-14

预发布测试版，向下兼容 `1.16.0-beta.10`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.11`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 修复

- 修复管理面板积分统计将已禁用账号的缓存余量计入汇总，导致难以判断正常可用账号积分是否即将耗尽的问题：账号池顶部积分合计与相对进度上限现排除已禁用账号（含已禁用的企业不限量号，存在禁用号时注明「不含已禁用」，单号卡片仍保留展示各自余额）；账号池「积分到期提醒」与「积分构成」页（含后端 `GET /panel/api/packages`）同步排除已禁用账号及已停止派发的 Trae／Qoder 账号，不再向已禁用账号发起上游查包请求，并在解冻、重新登录、导入或测活恢复账号后自动同步刷新（[#26](https://github.com/yreidev/workbuddy2api-panel/issues/26)），详见[管理面板](panel.md)。

## [1.16.0-beta.10] - 2026-12-14

预发布测试版，向下兼容 `1.16.0-beta.9`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.10`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 修复

- 恢复管理面板原版浅冷灰画布、纯白浮起卡片阴影、柔灰二级卡片、明快绿／橙／红／蓝主题色及分段切换器柔和蓝高亮，解决 `1.16.0-beta.9` 中浅色界面偏白发平、密钥额度警告进度条发暗发棕的问题，同时完整保留首屏排版、1440px 表格适配、深色表单边界、浅色复选框描边、移动端抽屉／标签栏修复及各项交互防错改进，详见[管理面板](panel.md)。
- 恢复统计指标条柔和彩底圆角图标徽章，以及账号卡片、代理池、密钥与请求记录页的柔和状态／用量胶囊（无调用数据时仍保持轻提示、不铺空壳）；「积分构成」页恢复按账号分色的多彩到期分布柱状图与账号对比进度条，并在左轴以红色（3 天内）与橙色（4 至 7 天）突出临期批次。

## [1.16.0-beta.9] - 2026-12-14

预发布测试版，向下兼容 `1.16.0-beta.8`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.9`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 变更

- 管理面板整体视觉层次与全站 11 个页面的桌面端、移动端及深色模式排版全面整理：收敛顶栏主按钮仅在账号池页高亮，统一分段切换器、紧凑指标条及编辑／删除操作文案，压平账号卡片多层嵌套与常规状态胶囊噪点，并将用量、请求记录与积分流水的底层存储及原始时间戳收纳至提示气泡，详见[管理面板](panel.md)。
- 账号池首屏压缩顶部概览与筛选区域，积分到期提醒默认折叠为单行临期摘要并隐藏无到期批次账号，让桌面端首屏直接露出账号列表；筛选条件与状态筛选同步到地址栏查询参数（跨页返回可保留），列表工具栏补齐当前状态筛选标签与一键清除，低频及高危单号操作收进更多菜单，代理池卡片与指标同步展示正在等待代理的具体账号名。
- 积分构成页的到期分布图与账号对比双进度条统一改为按临期紧迫度着色（3 天内红、4 至 7 天橙、7 天以上灰）并补齐图例说明；任务中心未扫描或 0 待办时以「扫描待办」为主按钮并禁用批量执行；模型路由拆分规则级与候选目标操作按钮、优化移动端回落列表堆叠并加宽测试输入框。

### 修复

- 修复浅色模式下警告黄文字、次级说明、占位文字、复选框／单选框描边，以及深色模式下危险红文字与筛选框边界对比度偏低的问题，同步放宽中文说明行高并收细进度条轨道。
- 修复账号池表格与请求记录在 1440px 宽屏下右侧列裁切、用量柱状图均值标签遮挡柱体、配置页移动端横向标签栏右箭头压字、移动端导航抽屉未完全遮盖顶栏且缺少关闭按钮，以及命令面板 `Esc` 快捷键提示不清的问题。
- 修复单号「改绑代理」未回显当前已绑代理池（未绑定时现按地区默认池预选）、账号详情抽屉未保存备注或优先级误点遮罩静默丢草稿、整号解冻后仍残留整号冷却提示文案，以及运行日志级别高亮区分大小写导致 `[ERROR]`／`[WARN]` 未着色的问题。

## [1.16.0-beta.8] - 2026-12-10

预发布测试版，向下兼容 `1.16.0-beta.7`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.8`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- 模型路由规则（`model_routes`）新增有序多目标候选池（`targets`，单目标仍兼容 `target` 并自动归一化）与单 `*` 前缀捕获映射（如 `trae:*` → `["traecode:cn:*", "cn:*"]`，保留原始大小写）：既支持同一账号先走免费模型、触发 `6004` 模型级限额后自动顺延至收费后缀模型（如国际版 `deepseek-v4.1-flash` → `deepseek-v4.1-flash-sg`），也支持跨平台账号池按优先级顺序兜底与满载溢出；调度前自动按客户端密钥权限、隐藏与渠道禁用名单及图片／工具／联网搜索协议能力过滤不兼容候选，首包发出或上游已建计费会话后立即锁死防二次扣费，整次请求保持 1 条请求日志与最多 1 次密钥请求计数，`GET /v1/models` 精确路由条目同步透出 `routed_targets` 并在首目标不可用时自动顺延 `routed_to`；面板「模型与档位 → 模型路由」支持添加和排序多个备选目标并实时预览展开后的候选尝试链（[#24](https://github.com/yreidev/workbuddy2api-panel/issues/24)），详见[配置](configuration.md#模型路由)、[接口说明](api.md#模型路由)、[多平台上游](multi-platform.md)与[管理面板](panel.md)。

## [1.16.0-beta.7] - 2026-12-10

预发布测试版，向下兼容 `1.16.0-beta.6`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.7`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- 面板「配置 → 定时任务」新增 Token 保活「提前续期窗口」（`schedule.keepalive_renew_before`，默认 `168h`，设 `0` 为每次全量刷新）以及「任务间隔与随机抖动」卡片（启动随机延迟上限 `task_slot_jitter` 默认 `5m`、上限 `55m`，同槽位多任务错峰 `task_kind_stagger` 默认 `10s`，账号间基础间隔 `task_account_delay` 默认 `2s`，账号间随机抖动上限 `task_account_jitter` 默认 `3s`）：全部保存即生效且设 `0` 可关闭，覆盖签到（含 Trae 国内版）、连登管家、保活、旅行、活跃上报、夜猫子、后台余额刷新与定时测活（含 Trae／Qoder）；定时保活默认仅刷新距过期不足 7 天或无到期时间的账号，面板手动「全部保活」仍强制全量刷新（[#22](https://github.com/yreidev/workbuddy2api-panel/issues/22)），详见[配置](configuration.md)与[定时任务](tasks.md)。

### 修复

- 修复上游对刷新令牌执行一次性轮换与重放吊销时，因刷新请求超时／5xx 重发或刷新后同步账号资料失败、身份字段变化未保存新令牌，导致下次重放旧刷新令牌触发 `12153: invalid_grant: refresh token revoked` 使整条令牌链作废需重新扫码登录的问题：现拿到新令牌后立即落盘保存，仅在请求尚未发出的连接失败或 `429` 限流时安全重试，同时避免高并发请求前后脚重复轮换（[#22](https://github.com/yreidev/workbuddy2api-panel/issues/22)），详见[官方客户端对照](official-client.md)。

## [1.16.0-beta.6] - 2026-12-09

预发布测试版，向下兼容 `1.16.0-beta.5`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.6`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- 面板「模型与档位 → 模型能力」新增「显示已屏蔽」筛选开关（默认关闭）：默认收起被渠道级禁用（`models.blocked`）、对外隐藏（`models.hidden`）或该渠道全池可用账号均已屏蔽的模型，展开后对应模型分别标「渠道禁用」「对外隐藏」「全池屏蔽」并在状态列同步标明；平台账号详情抽屉的模型目录同步支持默认收起与开关展开。WorkBuddy 与平台账号的单号／定时测活模型下拉列表，以及各处模型屏蔽、隐藏与路由目标候选列表自动过滤掉已被禁用或已覆盖的模型（[#21](https://github.com/yreidev/workbuddy2api-panel/issues/21)），详见[管理面板](panel.md)。

### 变更

- WorkBuddy 国内版与国际版出站请求默认身份对齐官方桌面端 `5.12.3` 与内置 CLI `2.181.0`；Qoder OpenAPI／COSY 请求身份与 Linux 原生设备 UMID 组件同步更新至官方 CLI `1.1.106`，详见[官方客户端对照](official-client.md)。

### 修复

- 修复面板批量导入凭证与浏览器扫码登录新增 WorkBuddy 国内个人号时，顺带签到成功后未在面板标记「今日已签」、今日已签幂等响应会写入登录提示并阻断添加账号弹窗自动关闭，以及初始余额查询未同步快过期积分与最早到期批次的问题。

## [1.16.0-beta.5] - 2026-12-07

预发布测试版，向下兼容 `1.16.0-beta.4`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.5`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- 新增渠道级禁用的模型（`models.blocked`，须带渠道前缀）与账号分组级「这组号不接的模型」（`blocked_models`，支持全渠道裸通配或带渠道前缀通配），均支持 `*` 通配且保存即生效，可在面板「模型与档位 → 渠道级禁用的模型」与「账号池 → 账号分组」中直接维护；`/v1/models` 同步过滤当前密钥权限范围内所有账号均确定性拒接的模型，临时软冷却不会隐藏模型（[#20](https://github.com/yreidev/workbuddy2api-panel/issues/20)、[#21](https://github.com/yreidev/workbuddy2api-panel/issues/21)），详见[配置](configuration.md#隐藏模型与渠道级禁用)、[接口说明](api.md#隐藏模型与渠道级禁用)与[管理面板](panel.md)。
- 模型路由规则（`model_routes`）新增「覆盖目录模型」（`override_catalog`）开关：开启后即使裸模型名已存在于上游目录，也会强制改道至指定目标渠道（显式渠道前缀请求仍优先直通）；不含 `*` 通配且目标对当前调用者可见的精确路由名还会自动透出到 `GET /v1/models`（附带 `routed_to`），便于下游聚合网关直接拉取路由别名（[#21](https://github.com/yreidev/workbuddy2api-panel/issues/21)），详见[接口说明](api.md#模型路由)。
- 新平台（Qoder／Trae）在首包前遇到明确套餐或模型无权错误（如 Qoder `MODEL_PAID_CONFIRM_REQUIRED`、`10404`、`100403`）时，自动将该完整模型名记入账号 `auto_blocked_models` 持久化，不把整号送进冷却并当场换下一个账号，全池无权时回 `400 model_unavailable`，单号测活成功或在面板账号详情／设置中移除即可解除；Qoder 配额耗尽码（`110`、`112`–`119`、`122`）对齐官方 CLI 按 `429` 冷却换号（[#20](https://github.com/yreidev/workbuddy2api-panel/issues/20)），详见[多平台上游](multi-platform.md)与[官方客户端对照](official-client.md#模型套餐权限与推理错误码2026-12-07)。

## [1.16.0-beta.4] - 2026-12-06

预发布测试版，向下兼容 `1.16.0-beta.3`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.4`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 修复

- 修复 Trae 国内版账号每日签到因沿用网页端请求头与 `req_source=3` 稳定报 `code=9004`、以及 36 位 UUIDv4 设备 ID 无法通过上游 15／16 位数字 `did` 校验报 `code=9074` 的问题：签到请求对齐官方桌面端协议，新发起 Trae 网页授权默认生成 16 位十进制数字 `device_id`；已有旧账号可重新网页授权登录，或在「账号池 → 设置 → Trae 签到设备 ID（did）」中直接粘贴本地 Trae CN／TRAE SOLO CN 客户端 `User/globalStorage/storage.json`（或 `iCubeAuthInfo://icube-dc:<did>`，修改不影响已保存凭证的刷新密钥；每台设备每日限签 1 个账号，同设备签第 2 个号会拦截提示 `code=9095`）（[#19](https://github.com/yreidev/workbuddy2api-panel/issues/19)），详见[多平台上游](multi-platform.md)与[官方客户端对照](official-client.md)。

## [1.16.0-beta.3] - 2026-12-05

预发布测试版，向下兼容 `1.16.0-beta.2`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.3`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 修复

- 修复长上下文或思维链切分中上游偶发只往正文吐出孤立 DSML 结束标签、导致客户端会话历史混入原始标签或回合静默空转的问题：已有可见正文或工具调用时自动剥离孤立结束标签，整条回复既无可见正文也无工具调用时按上游流异常收尾（Responses 返回 `response.failed`、Anthropic 返回 `error`、非流式返回 `502`）并写入请求记录，不冷却账号且退还客户端密钥次数（[#16](https://github.com/yreidev/workbuddy2api-panel/issues/16)），详见[网关与选号](gateway.md#原生工具调用标记还原)。
- 修复面板「积分构成 → 积分到期分布」悬停多批次积分包时提示卡片被列表容器顶底裁剪、撑出横向与纵向滚动条以及双纵轴游标错位的问题：现提示卡片挂载到视口外层，支持边缘自动翻转与滚出可视区自动收起（[#17](https://github.com/yreidev/workbuddy2api-panel/issues/17)）。

## [1.16.0-beta.2] - 2026-12-04

预发布测试版，向下兼容 `1.16.0-beta.1`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.2`，固定下载链接与 `latest` 仍指向最近的正式版；面板将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- `/v1/models` 为兼容 Magpie 等按通用字段识别能力的客户端，支持图像输入的模型额外返回 `"modalities": {"input": ["text", "image"]}`，可选思考档位额外以 `supported_reasoning_levels` 数组返回（省略关闭思考档），原有 `supports_images`、`reasoning_supported_efforts` 等字段照旧返回（#15），详见[接口说明](api.md)。

### 修复

- 开启跨域负载均衡时，`/v1/models` 中不带前缀的同名模型此前沿用国内版条目的视觉与思考档位，客户端可能据此发出图片或特定档位请求却被分到不支持的域；现裸名只声明各可选域共有的能力，任一域不支持图片时显式标为纯文本，需要某域特有能力时请选带 `cn:`／`global:` 前缀的模型（#15）。

## [1.16.0-beta.1] - 2026-12-03

预发布测试版，向下兼容 `1.15.3`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。Docker 镜像仅推送完整版本标签 `1.16.0-beta.1`，固定下载链接与 `latest` 仍指向最近的正式版；面板在「配置 → 服务」或「版本信息」将更新通道切至 `prerelease` 后可检测并一键更新本版本。

### 新增

- 面板「密钥」页新增只读「管理员密钥」用量卡片：已配置 `api_key` 或存在历史管理员调用时，按北京时间零点展示今日与累计的请求次数、已知 Token 及按平台单位隔离的扣费积分（不暴露 `api_key` 明文），管理员与客户端密钥均支持一键跳转至 `#/usage?key=...` 按密钥筛选查看明细（#13），详见[管理面板](panel.md)。
- Trae 国内版账号（`traework:cn`／`traecode:cn`，同账号双通道只签一次）支持每日自动与手动签到：跟随 `schedule.checkin_enabled`、`checkin_hours`、`include_disabled_in_tasks` 与「全部签到」自动执行，面板平台账号栏提供「Trae 一键签到」，卡片与批量菜单支持单号及批量签到；新领取成功后自动刷新该号官方额度快照并解除临时冷却，签到记录保存在 `providers.json` 的 `last_checkin` 并写入任务日志（真实账号在线签到与多日阶梯积分表现待试用验证；Qoder 因官方自 2026-11-19 取消免费号每日领分且受设备风控限制暂不接入，#14），详见[多平台上游](multi-platform.md)与[官方客户端对照](official-client.md)。

## [1.15.3] - 2026-12-03

向下兼容 `1.15.2`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。

### 变更

- Qoder 国内版与国际版客户端协议版本同步至 `1.1.104`（运行时 `Bun/1.4.4`），国际中心节点发现升级至新版接口并按区域头选路，国际版与国内版默认入口同步切换至 `https://api.qoder.sh` 与 `https://gateway.qoder.com.cn`，详见[官方客户端对照](official-client.md)。
- Trae 国内版桌面客户端版本与构建信息同步至 `3.4.28`（构建 `2.3.110868`），详见[官方客户端对照](official-client.md)。

## [1.15.2] - 2026-11-29

向下兼容 `1.15.1`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留，已有历史扣费数据无需清空即可恢复正常显示。

### 修复

- 修复面板「用量 → 积分扣除历史」、平台累计扣费、请求记录、单号测活与账号抽屉中，小数扣费累加后出现浮点长尾（如 `181.52000000000004`）或极小额扣费显示为科学计数法的问题，同时保留多平台小额扣费精度，并修正客户端密钥积分上限在临界值附近的判定与相等积分行的排序（#12）。

## [1.15.1] - 2026-11-26

向下兼容 `1.15.0`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。

### 变更

- WorkBuddy 国际版桌面客户端版本与构建信息同步至 `5.11.7`（内置 CLI `2.176.0`），详见[官方客户端对照](official-client.md)。

### 修复

- 修复 WorkBuddy 账号 `accessToken` 提前失效但本地 `expiresAt` 未到期时，对话、联网搜索、余额与签到、上报及模型目录只报 APISIX `401` HTML 而不会自动续期或暴露真实失效原因的问题：现按需单飞刷新令牌并原位重试一次，有效令牌无感恢复并落盘，若刷新接口返回 `12153`（如刷新令牌已被上游吊销）则直接透出原因并计入会话失效禁用，详见[网关与选号](gateway.md#错误分类与账号处置)与[定时任务](tasks.md#余额刷新)。
- 修正第三方（cockpit 格式）导入凭证时未提供 `expires_at` 会被写成一年后到期、秒级时间戳被误除以 1000 以及 `codebuddy.ai` 域名未按国际版识别的问题。

## [1.15.0] - 2026-11-25

向下兼容 `1.14.0`，升级后不用改配置，原有账号凭证、密钥与日志数据原样保留。

### 新增

- 面板桌面端支持可折叠分组侧边栏：11 个视图按「核心资源 / 观测统计 / 任务与系统」分组，点击顶栏按钮或按 `⌘B`（Windows / Linux 为 `Ctrl+B`）即可在完整导航与精简图标栏之间切换并记住偏好，详见[管理面板](panel.md)。
- 面板新增全局命令面板：点击顶栏「快速跳转」或按 `⌘K`（Windows / Linux 为 `Ctrl+K`），支持中英文模糊检索全部页面以及添加账号、刷新余额、切换明暗主题、折叠侧栏、查看版本信息等快捷操作，方向键选定回车直达。
- 账号池导入 JSON 凭证与代理页导入 `txt` 升级为可视化拖拽上传区，支持直接拖入或点击选择文件，并实时校验文件类型。

### 变更

- 账号池多选、代理池多选与配置页未保存改动统一收进底部悬浮操作栏，滚动长列表或长表单时始终触手可及且不引起页面跳动。
- 面板顶栏升级为半透明毛玻璃样式，侧栏导航、页面切换、统计卡片与用量／积分构成图表补齐微交互过渡与统一提示气泡；全部动效自动遵循系统的「减少动态效果」偏好。

## [1.14.0] - 2026-11-25

正式版汇总自 `1.13.2` 以来的全部用户可见变更。从 `1.13.x` 升级前请先备份整个数据目录（客户端密钥将自动迁移至支持多平台权限的 v2 格式，跨格式回退需先停机恢复备份，详见[多平台上游](multi-platform.md#文件升级与恢复)）；从 `1.14.0-rc.1` / `1.14.0-rc.2` 升级向下兼容，不用改配置。Docker 镜像提供 `linux/amd64` 与 `linux/arm64` 双架构（`1.14.0`、`1.14`、`1`、`latest`）。

### 新增

- 多平台账号接入（实验）：面板可统一管理 Trae Work 国内、Trae Code 国内以及 Qoder 国内／国际账号，支持客户端密钥按产品与地区授权，模型目录、代理、单号测活、用量与请求记录按平台查看与分摊统计；原有 WorkBuddy 模型名、密钥与专属任务继续有效，详见[多平台上游](multi-platform.md)。
- 可选更新通道（`panel.update_channel`，热生效）：默认 `stable` 仅追踪正式版，可在「配置 → 服务」或「版本信息」弹窗一键切换为 `prerelease` 追踪 `alpha` / `beta` / `rc` 预发布版本并支持一键更新；正式版直升时「本次更新」自动跳过中间预发布条目，详见[管理面板](panel.md#更新提醒)与[配置说明](configuration.md)。
- 账号池新增 WorkBuddy 国内版与国际版独立的单号每分钟 Token 上限（`pool.max_tpm`、`pool.max_tpm_global`，默认不限、面板保存热生效），排队与 503 提示可明确区分 Token 满载，详见[配置说明](configuration.md)。
- Docker 镜像新增 `linux/arm64` 双架构构建，并提供 Linux 一键安装脚本 `scripts/install-linux.sh` 与 systemd 服务模板，详见[部署指南](deployment.md)。

### 变更

- WorkBuddy 国际版桌面客户端对齐至 `5.11.4`（内置 CLI `2.176.0`），国内与国际桌面出站请求补齐客户端身份头，对话请求体同步补齐 `cache_retention`、`extra_vars.harnessMetadata` 与首轮 `extra_vars.initiator`，详见[官方客户端对齐](official-client.md)。
- Trae 国内版桌面客户端对齐至 `3.4.24`（构建 `2.3.106768`），Qoder 协议版本与运行时指纹对齐至 `1.1.96` / `Bun/1.4.4`。
- 预发布候选版与正式版分发产物分离：候选版仅推独立预发布 Release 与完整版本镜像标签，正式版推进 Latest、固定下载链接与 `latest` 镜像标签。

### 修复

- 修复整点并发触发签到／旅行与连续保活容易撞上游 429、以及全池无上限并发查余额打爆容器 DNS 超时的问题：同槽位多类任务按序错峰，签到与保活账号间限速并补充有限重试（排除 12153 与代理线路错误），余额刷新改为 3 并发封顶，上游计费维护重试同步排除代理线路错误与主动取消。
- 修复客户端压缩或改写历史内容但消息条数未变时，因输入 token 变少导致的整段前缀缓存未命中被误报为上游缓存丢失 WARN 的问题，改为归类为预期内 INFO。
- 修复局部配置保存可能把 `WB2A_*` 环境变量覆盖（含 `WB2A_API_KEY`）冲回磁盘旧值或空值的问题，并在配置写入与读取间补充并发保护。
- 修复密钥跨版本升级后的回退保护与恢复路径、Windows 保存平台账号与账本时的目录同步误报、以及 WorkBuddy 与 Qoder 排队重送权限核验与防重定向令牌泄露。
- 修复 Qoder 自动设备身份经代理刷新失败透出原始代理地址、跨区 SDK 缓存串读、长排队令牌续期与额度查询并发取消污染缓存的问题，详见[Qoder 设备身份](qoder-device-identity.md)。
- 修复 Trae Work 预流失败误判 HTTP 200 空流或重复扣费、三协议透出内部计费字段、Trae 本地回调冲突与停机监听未释放，以及刷新保护状态下原地恢复与删除分组同步移出平台账号的问题。
- 修复面板请求记录桌面端 `credits` 截断、平台「不接的模型」裸模型名放行、代理页漏计未绑代理平台账号、平台额度零值时间与优先级小数校验问题，完善历史累计用量表与缓存同步。

## [1.14.0-rc.2] - 2026-11-24

候选版更新，向下兼容 `1.14.0-rc.1`，不用改配置。Docker 镜像现提供 `linux/amd64` 与 `linux/arm64` 双架构标签 `1.14.0-rc.2`；固定下载链接与 `latest` 仍指向最近的正式版。

### 新增

- Docker 镜像新增 `linux/arm64` 构建，方便 ARM64 NAS 直接通过镜像部署；同时提供 Linux 一键安装脚本 `scripts/install-linux.sh` 与 systemd 服务模板，详见[部署指南](deployment.md)。
- 账号池新增 WorkBuddy 国内版与国际版独立的单号每分钟 Token 上限（`pool.max_tpm`、`pool.max_tpm_global`，默认不限、面板保存热生效），排队与 503 提示可明确区分 Token 满载，详见[配置说明](configuration.md)。

### 变更

- WorkBuddy 国际版桌面客户端对齐至 `5.11.4`（内置 CLI `2.176.0`），国内与国际桌面出站请求补齐客户端身份头，对话请求体同步补齐 `cache_retention`、`extra_vars.harnessMetadata` 与首轮 `extra_vars.initiator`，详见[官方客户端对齐](official-client.md)。
- Qoder 协议版本与运行时指纹同步对齐至官方 `1.1.96` / `Bun/1.4.4`。

### 修复

- 修复 Qoder 自动设备身份经代理刷新失败时可能透出原始代理地址、未上报代理状态并连坐同地区健康账号的问题；按国内／国际隔离持久化 SDK 缓存，避免跨区串读导致代理模式误判离线回退，详见[Qoder 设备身份](qoder-device-identity.md)。
- 修复 Trae Work 预流失败时被计费回查误判为 HTTP 200 空流或触发多账号重复扣费的问题，并过滤三协议响应中透出的内部计费字段；修复 Trae 本地授权回调重复登录冲突与停机未释放监听的问题。
- 修复刷新保护状态下无法用新 `refresh_token` 或 Qoder `PAT` 原地恢复、旧绑定代理已删时阻断重导入、Qoder 长排队令牌临近过期未续期及额度查询并发取消污染缓存的问题；删除账号分组时同步移出组内平台账号，代理概览与请求日志统一补齐平台账号出口与代理名。
- 修复面板请求记录桌面端误将 `credits` 截断为 `s`、平台「不接的模型」放行无效裸模型名、代理设置页「只许走号的代理」漏计未绑代理的平台账号、平台额度零值时间显示异常与优先级可填小数的问题；历史累计用量表补充账号与密钥列并完善缓存同步。

## [1.14.0-rc.1] - 2026-11-19

本版供小范围试用。升级前请备份整个数据目录，尤其是曾用开发版接入其他平台的实例。平台账号与用量账本须一起备份和恢复，详见[多平台上游](multi-platform.md#文件升级与恢复)。

### 新增

- 面板可管理 Trae Work 国内、Trae Code 国内以及 Qoder 国内／国际账号。客户端密钥可限定产品和地区，模型目录、代理、测活与请求记录可按平台查看。原有 WorkBuddy 模型名与密钥设置继续有效。
- 请求记录和用量页区分已知费用、已确认的零费用与尚未结算的费用。Trae Work 国内已核对真实逐请求费用；Trae Code 和 Qoder 的逐请求实扣仍待确认。
- Qoder 国内和国际均为实验接入。近期国内生成遇到资源排队，国际目录没有已启用模型。试用范围与各通道已验收能力见[真实账号验收待办](multi-platform.md#真实账号验收待办)。

### 修复

- 密钥文件升级后，面板会拦截不兼容的手动回退。一键更新启动失败时，旧面板可恢复管理入口，已撤销的客户端密钥保持失效。手动恢复 v1 并继续使用后可再次升级，保留首次备份和本次迁移的密钥计数。
- WorkBuddy 和 Qoder 在排队重送前重新核验权限；平台 HTTP 请求遇到重定向时终止，保护账号令牌。
- 修复 Windows 保存平台账号、刷新凭据和迁移账本时可能在文件已经替换后仍报告目录同步失败的问题。
- 候选版使用独立的 Release 和完整版本镜像标签。固定下载链接与 Docker 的 `latest` 继续指向最近的正式构建。

## [1.13.2] - 2026-11-14

升级注意：向下兼容，不用改配置。

### 修复

- DeepSeek Harness 等客户端的系统提示词含 `workspace root` 时，可能被上游以 `400 / 11128` 拒绝：开启指纹脱敏后，将 system / developer 消息中的该短语改为 `root of the workspace`，减少因此触发的拒绝和系统提示词降级；用户、助手、工具消息以及工具调用参数中的该短语保留原文。

## [1.13.1] - 2026-11-04

「模型与档位」页在有的环境里一打开就整页报错「childNodes is not supported」，这一版绕开了组件库里会报这个错的那段代码；页面整页出错时会直接显示能复制的错误详情，反馈问题不用再截图。

升级注意：向下兼容，不用改配置。

### 变更

- 页面整页出错时，列出版本、页面、浏览器、报错和堆栈：点「复制错误信息」整段贴进 issue 就行，不用截图，也不用开浏览器调试工具；点「重试」重新加载这一页，侧栏照常能用。

### 修复

- 「模型与档位」页在有的环境里整页报错「childNodes is not supported」：模型路由、隐藏模型，以及账号详情、客户端密钥里选模型的下拉框，改成面板自己按输入过滤，不再走组件库里报这个错的那段代码。
- 国际版企业号的模型目录走企业接口兜底时，同一个模型列了两次会原样进模型页和 `/v1/models`，模型表少几行、一点筛选页面就卡住；现在同一个模型只留一条。
- 国际版个人号拉模型目录失败时，运行日志里记一条带原因的警告，以前一行都没有。

## [1.13.0] - 2026-11-01

号可以分组、设优先级了：主力号先用，都忙了才用备用号；客户端密钥可以只用某几组的号。上游说这类号不能用的模型（`11158`）现在一直屏蔽，不再隔几小时又撞一次。

升级注意：向下兼容。号的优先级默认都是 0，不分组、不设优先级就和以前一样；1.12.0 及以前因为 `11158` 正在避开的模型，升级后直接转进这个号的「不接的模型」名单。

### 新增

- 账号分组：账号池页下方建分组、改名、写备注、删，一个号可以在好几个组里。号在账号详情里勾，或者多选后「批量操作 → 加进分组 / 退出分组」；账号池能按分组筛。
- 客户端密钥可以勾账号分组：用它的请求只用组里的号，组里的号都接不了时回 503（`gateway_hint` 以 `key_groups` 开头），不借别的号；不勾 = 不限。见[网关与选号](gateway.md#选号策略)。
- 号的优先级：账号详情里设，0～99，越小越先用，默认 0；多选后可以批量设。选号只在优先级最高、此刻能接的那一层里挑，那一层都忙、冷却或接不了才用下一层；主力号空出来后，对话会回到主力号上。
- 每个号有一份「不接的模型」：选号时不把这些模型派给它。上游回 `11158` 时自动加上，也可以在账号详情里手动加（支持 `*` 通配），多选后能批量加、删。见[管理面板](panel.md)。

### 变更

- 上游回 `11158`（这类账号不能用这个模型）时，这个号的这个模型一直屏蔽，直到在账号详情里点 × 解除，或者指定这个模型测活通过；以前是避开 6 小时后再试。`11102` 照旧。
- 代理页不再把代理池叫「号的分组」，免得和账号分组混。

### 修复

- 测活自动挑模型时，会挑中这个号不能用的模型（比如国际版免费号挑中 deepseek），号本身没问题却记成不通。现在跳过这个号不接的模型，被上游拒了就换下一个最便宜的再测，最多换 2 次。

## [1.12.0] - 2026-11-01

可以限每个号每分钟接几个请求了；账号池勾选账号后能批量测活、暂停、解冻、禁用、移除。另外修了启动时模型目录没拉到就一直缺目录的问题。

升级注意：向下兼容。每号每分钟请求数上限默认不限，不设就和以前一样，老配置不用改。

### 新增

- 每号每分钟请求数上限：`pool.max_rpm` 管国内版、`pool.max_rpm_global` 管国际版，默认 `0` 不限。按最近 60 秒算，到了上限的号和在途占满一样当作忙：换别的号，能接的号都忙时排队，最多等 `pool.in_flight_wait`，等满回 503，错误里写明是每分钟请求数到了上限（`gateway_hint` 以 `rpm_full` 开头）。面板「配置 → 账号池与流量治理」里可改，保存即生效，见[网关与选号](gateway.md#选号策略)。
- 账号池勾选账号后多了「批量操作」：测活、暂停选号、恢复选号、解冻、禁用、移除，逐号执行，做完提示几个成功、几个失败，失败的列出原因；禁用和移除先确认。要清掉被限制的号：点「已禁用」筛出来，全选，「批量操作 → 移除」。见[管理面板](panel.md)。

### 变更

- 「配置 → 账号池与流量治理 → 跨域负载均衡」的说明改直白：打开后 `/v1/models` 会多列出不带 `cn:` / `global:` 前缀的模型名，用这种名字请求时在国内版、国际版账号里选号；带前缀的名字照旧只走那一域。
- 账号池顶部的「N 个账号在途占满」改成「N 个账号满载」，每分钟请求数到上限的号也算进去。

### 修复

- 启动时模型目录没拉到（没有可用的号、上游出错）的话，以前要等有人调 `/v1/models` 或打开模型页才补拉：这期间开着跨域负载均衡时，不带前缀的模型名全落到国内版（没有国内版号就一直 503），积分保底也判不出模型收不收费。现在没拉到的域每分钟补拉一次，拉到的每 30 分钟刷新。

## [1.11.0] - 2026-11-01

每个号可以走自己的代理了：号绑到代理池上，池里分一个代理固定用，号就从这个代理的 IP 去连官方，不用再全挤在服务器一个 IP 下。代理坏了或到期只停绑在上面的号，久了自动改绑，从不退回服务器 IP。

升级注意：向下兼容。不建代理池就和以前一样，号走环境变量里的代理或直连；建了池也只有绑上去的号走代理，现有的号不会自动放进去。

### 新增

- 面板新增「代理」页：建代理池（号的分组），批量粘贴或上传 txt 导入代理，先预览哪几行认不出、哪几行和已有的重复再导；可以导出备份（带密码）、设到期时间，单个测试、修改、删除。见[按号代理与代理池](proxy.md)。
- 号绑在池上，池里按绑号最少分一个代理后固定；单个号也可以直接指定代理。国内版、国际版各可设一个默认池，新登录、导入的号自动进去。池可以限每个代理最多几个号，满了新号先等着，加了代理或调高上限自动补上。
- 绑定入口：账号池勾选后点「绑定代理」（绑到池、单独指定、解绑），账号详情里改绑，代理页的池卡片上「重新均分」；添加账号时选池，登录请求本身就走分到的代理；导入凭证时也能选池，凭证里带 `proxy_url` 的认出这个代理，导出凭证也带上。
- 自动检查代理：默认每 5 分钟经代理连一次官方入口，测通不通和延迟；每小时经代理查一次出口 IP（先 ip-api.com，再 ipify，地址可以换），标出出口重复、和服务器同 IP、IP 变过的代理。
- 代理连不上、测不通或到期时，绑在上面的号暂停选号、不罚号，请求直接换号；账号池多一栏「因代理暂停」，卡片写明原因。连续不可用超过 30 分钟、同池有能用的代理时，号自动改绑。到期前 3 天在代理页和账号池页提醒。
- 「只许走号的代理」开关（默认关）：开了以后没绑代理的号不接请求、不跑定时任务。
- 账号卡片、表格和详情显示号走的代理和出口 IP，请求记录多了代理名，也能按代理名搜。
- 签到、查积分、领试用、命令行登录这几个工具也按号走代理，`login.sh` 可以加 `--pool=池名` 选池。

### 变更

- 风控波暂停和 WAF 拦截按出口分开算：被限的号都在同一个出口时，只暂停这个出口下的号；不用代理池时和以前一样。
- 绑了代理的号，国内版主入口出错后改用 HTTPDNS 地址或备用 IP 重发时也走号的代理，不再从服务器 IP 出去。

## [1.10.0] - 2026-10-31

每个号都能测活了：给号发一条最短的真实对话，看它现在能不能用；限流冷却、熔断中的号每 30 分钟自动测一次，测通就提前恢复，不用干等冷却到期。

升级注意：定时测活默认开启，升级后自动开始跑。它只测整个号在限流冷却、熔断中的号，但会真的发对话、可能扣一点积分；不想要就在「配置 → 定时任务」里关掉，或设 `schedule.liveness_enabled: false`。其余都向下兼容，老配置不用改。

### 新增

- 账号测活：账号卡片、表格和详情里的「测活」给这个号发一条最短的真实对话（「hi」），走和真实请求同一条路径，只是不换号。弹窗里模型默认挑这个号目录里积分倍率最低的，可以临时换；测完显示通不通、首字和总耗时、扣的积分、失败原因和上游回复。账号池的「全部测活」在后台测所有没被人工禁用的号。卡片、表格和详情显示上次测活，重启不丢。见[测活](panel.md#测活)。
- 定时测活（`schedule.liveness_enabled`、`schedule.liveness_minutes`，默认开、每 30 分钟）：只测整个号在限流冷却、熔断或连败降权中的号；余额不足、风控波暂停、只是某个模型被限额、禁用、暂停选号的号不测。
- 测通了提前解除这个号的冷却和熔断，网关自动加的禁用也解除；人工禁用、暂停选号、风控波整域暂停不动。测不通照真实请求处置，但人工禁用的号不会被改成网关自动禁用，已经禁用的号再回 `11140` 也不会触发风控波整域暂停。
- 测活记进请求记录（密钥一列写「测活」）和这个号的用量（用量页按密钥分时叫「测活」），不算任何客户端密钥的用量。

## [1.9.1] - 2026-10-31

### 移除

- 撤掉 1.9.0 加的「企业切换会话」：令牌带这个标记的号，连登、成长任务、猫猫旅行实际照常计分，1.9.0 却会把它们的活跃上报、连登、旅行、夜猫子和成长任务都跳过。账号上的「企业切换会话」标签也一起去掉。

## [1.9.0] - 2026-10-31

挑进原版 linguo2625469 停更前的最后一批改动（见[同步记录](upstream.md#停更前最后一批)）：Claude Code 自带的联网搜索直接能用，Codex 接网关的 MCP 服务器也能搜；新增积分获取流水、账号备注、隐藏模型、出站代理与 DNS、跨域「国内版优先」；上游容量排队照官方等到号再发。出站请求跟上国际版桌面端 5.9.4，积分、签到请求的形状也改成官方实际发的样子。

升级注意：环境里本来就设了 `HTTPS_PROXY`、`HTTP_PROXY`、`ALL_PROXY` 这类代理变量的部署，升级后发给官方的请求会开始走代理；不想走就去掉这些变量，或用 `NO_PROXY` 排除。其余都向下兼容，老配置不用改。

### 新增

- 联网搜索：Claude Code 自带的 WebSearch 不用配，直接能用；新增 MCP 端点 `/mcp`（只有一个 `web_search` 工具），Codex 照 README 里的配置接上就能联网搜索；`/v1/search/messages` 也可以直接调。选号、换号和对话一样，客户端密钥每搜一次计一次请求。面板密钥的「接入方法」里有 Codex 的配置片段。搜一次扣不扣上游积分还没实测。见[联网搜索](api.md#联网搜索)。
- 面板新增「积分获取」页：签到、成长任务领奖、积分补偿、猫猫旅行、新手礼包、连登兑换领到的积分逐笔记下来，按时间、账号、来源查。留存在「配置 → 日志留存」里设（`logging.credit_log_*`，默认永久保留）。升级之前领的没有记录。
- 账号备注：在账号详情里给账号写一句备注，存在网关上，各页的账号名都先显示备注。
- 隐藏模型（`models.hidden`）：在「模型与档位 → 对外隐藏的模型」里加，`/v1/models` 不列，点名调用回 400 `model_unavailable`。见[隐藏模型](api.md#隐藏模型)。
- 模型页加「状态」列：按模型锁和最近一次真实请求标出每个模型现在能不能用，两个域都标，悬停看依据。
- 出站代理：发给官方的请求照官方客户端读 `HTTPS_PROXY`、`HTTP_PROXY`、`ALL_PROXY`、`NO_PROXY`，支持 http、https、socks5 代理，走代理时 TLS 握手指纹照样伪装。见[出站代理](configuration.md#出站代理)。
- 出站 DNS 可以指定：`dns_servers`（环境变量 `WB2A_DNS`），给没有 `/etc/resolv.conf` 的环境用，需重启。
- `pool.cross_realm` 加一档 `cn_first`（国内版优先）：国内版此刻有能接的号就只用国内版，没有才用国际版。老配置的 `true` 读成 `merge`（合池）。面板「配置 → 账号池与流量治理」里可选，见[跨域负载均衡](gateway.md#跨域负载均衡)。
- 认出「企业切换会话」的号（浏览器停在企业空间时登录的个人号）：成长任务、连登、旅行这些做了也不计分，网关跳过并在账号上标出来，提示重新登录。

### 变更

- 上游回 `6020`（容量排队中）时，照官方在原来的号上排队、到号后重发，最多等 `pool.in_flight_wait`（默认 30 秒），等不到回 503；`6022`（这个号排队数到上限）换下一个号。
- 成长任务排程和「执行全部待办」会顺带领掉已达标还没领的奖，包括靠真实使用点亮的任务；「一键完成」遇到这种任务也先补领。
- 积分包到期时刻照官方按包类型取：订阅、体验这类按周期刷新的包按刷新时刻算，不再显示成好几年后到期；到期提醒和快过期加权用同一个口径。
- 出站请求跟上国际版桌面端 5.9.4：国际版按 `5.9.4` / CLI `2.165.0` 发 UA 和 `X-IDE-Version`，两个域的对话都带 `X-Agent-Runtime`。
- 积分查询、签到、企业用量照官方后台服务实际的请求形状发（UA `axios/1.16.1`，不再带 `X-Requested-With`、`X-Product`、`X-Department-Info`）；国际版后台请求和刷新令牌的 UA 改成 `workbuddy-ai/<版本> workbuddy-ai/<版本> CLI/<版本>`。积分查询照官方新版：国内版纯免费号不再查付费包，付费包多了 BuddyOne 会员。见[官方客户端对照](official-client.md)。
- 成长中心接口的 `Accept-Language` 照官网设成 `zh-CN`。
- 积分补偿弹窗里，离领取截止不到 48 小时的标红，写明还剩几小时。

### 修复

- 部门额度、企业资源包用完（`14022`、`14023`）按余额不足冷却到次日 04:00，以前当普通错误换号。
- 冷却到期后，账号状态不再挂着过期的冷却原因。
- 模型级限额同时写出网关重试时刻和上游恢复时刻，倒计时跟网关。
- 同一个号同时只发一个刷新令牌请求；刷新回 `12153` 时改用凭证文件里别的进程换过的令牌再刷一次。
- 上游排队满（`6021`）不罚号、不换号，直接回 503。
- 模型无权限（`11158`）按号避开，可选的号都没权限时回 400 `model_unavailable`，面板也显示成「模型不可用」。
- 消息里的思考片段（`reasoning_text`）发上游前去掉，避免 `11101`。
- 缓存命中为 0、未命中很小时按 prompt 反推命中，不再误报整段未命中。
- 拉国内版模型目录失败时记一行 WARN。

## [1.8.0] - 2026-10-28

出站请求照官方桌面端新版（国内版 5.9.3、国际版 5.8.4）又对齐了一轮：版本号、链路与风控请求头都跟上，TLS 握手也默认伪装成官方客户端的指纹，整体更难被按客户端特征识别。都是向下兼容的改动，升级不用改配置。

### 新增

- 出站 TLS 握手默认伪装成官方桌面端客户端的握手指纹，降低被按握手特征识别的概率。新配置项 `upstream.tls_fingerprint`（默认开，环境变量 `WB2A_TLS_FINGERPRINT`），关掉回落到旧的标准库握手；改后重启生效，对新建连接起用。见[配置](configuration.md)。

### 变更

- 出站的版本号与请求头对齐官方桌面端新版：国内版按 `5.9.3` / CLI `2.165.0`、国际版按 `5.8.4` / CLI `2.161.0` 发 User-Agent 和 `X-IDE-Version`，国内版对话补发 `X-Agent-Runtime`。需要时仍可用 `upstream.client_version` / `upstream.cli_version` 覆盖。见[官方客户端对照](official-client.md)。
- 对话按官方补齐 OpenAI SDK 发出的 `Accept` 和一组 `X-Stainless-*` 头，取值照官方桌面端内置的运行环境。
- 对话也带设备风控头 `X-Device-Token`，但只在填了 `upstream.device_token`（或凭证文件里的 `device_token`）时才带，没填就不带。见[配置](configuration.md)。
- 云端 / 付费专家的对话按官方加内容审核头 `X-Moderation-Type`，普通对话不受影响。
- `X-Private-Data`（是否允许上游用对话做模型优化）按官方新版调整判断：默认仍发「不允许」，打开 `upstream.model_optimization` 时个人号发「允许」、企业号仍「不允许」。见[配置](configuration.md)。

### 修复

- `WorkBuddy_Valorant`（无畏契约拼豆专家）任务：2026-10-28 在真实账号上实测，按名字搜索后能召唤、对话、点亮，去掉了之前「可能需要官方客户端」的试探提示。

## [1.7.0] - 2026-10-28

新增日志留存：请求记录、任务日志、系统日志、用量统计各设保留天数，运行日志能按时间范围查历史。能接请求的号在途都满时，请求先排队等空位，不再马上回 503。客户端没带会话 id 的对话，换了号也接着用原来的上游会话 id。`WorkBuddy_Valorant` 改成照官方专家页按名字搜索专家。

### 新增

- 日志留存：请求记录、任务日志、系统日志、用量统计各设保留天数，在配置页新的「日志留存」分组里改，保存即生效。任务日志和系统日志按天写进数据目录的 `runtime-logs/`，默认保留 30 天、容量上限分别是 20 MiB 和 50 MiB，可以分别关掉；用量统计默认永久保留。每类卡片下面显示现有的文件数、大小和最早日期，可以一键清空（要再确认一次）。见[日志留存](configuration.md#日志留存)。
- 运行日志页加了「历史」：按时间范围（今天、近 7 天、自定义等）从磁盘上的留存里查任务和系统日志，频道、级别、关键字照样能筛，一次最多 5000 行，不是今天的行带上日期。「实时」还是最近 500 行。
- 号都满时排队（`pool.in_flight_wait`，默认 30 秒）：能接这个请求的号都健康、只是在途都满了时，请求等其中一个号放出名额再转发，一个请求合计最多等这么久，等的时间不算换号次数。等满仍没有空位才回 503，错误信息写明是号都在忙（`all accounts are busy`）。号在冷却、禁用、暂停，或者被模型级冷却、积分保底拦下时不排队，照旧马上回错；设成 `0` 回到以前的做法。面板「配置 → 账号池与流量治理」里可以改，保存即生效，见[网关与选号](gateway.md#选号策略)。

### 变更

- 客户端没传 `conversation_id` 时，换号重试、换号续聊都沿用这段对话原来的 `X-Conversation-ID`，不再每个号各用一个。2026-10-28 实测 `glm-5.3-flash` 的缓存跟着会话 id 走、不认号：同一个 id 换到别的号上 4/4 命中，换新 id 12 次都没命中。1.6.0 的说明写它「要同一个号、同一个会话 id 才命中」，号的那一半不对。升级前开始的对话接着用 1.6.0 记下的会话 id，见[会话粘性](gateway.md#会话粘性)。
- 「大前缀未命中」的 INFO 日志里，换号的原因改写成「部分模型按号缓存」（以前写「上游按号缓存」）。
- 四个 `expert_use_*` 任务已在真实账号上点亮，跑完进度没动时不再提示「该任务可能需要官方客户端」。
- 请求记录归档的开关、保留天数和容量上限改成保存即生效，不用再重启。「记录调用来源」从「上游与高级」挪到「日志留存 → 请求记录」。
- `logging.request_retention_days` 填 `0` 改为永久保留（仍受容量上限约束）。以前 `0` 会回落成 7 天；配置里写了 `0` 的，升级后不再按天数删旧文件，想保持 7 天要改成 `7`。
- 关掉请求归档后，已有的文件照样按保留天数到期删除。以前关掉后旧文件一直留着。
- 数据目录多了 `runtime-logs/`，备份时一起带上，见[部署](deployment.md)。

### 修复

- `WorkBuddy_Valorant` 做不成：1.6.0 在专家列表前 5 页里找「无畏契约拼豆专家」，没找到。现在照官方桌面端 5.9.3 的专家页按名字搜索并上报搜索事件，再召唤、对话；搜不到就不做，不召唤别的专家。改后能不能点亮还没在真实账号上验证，见[任务](tasks.md)。
- 专家列表接口回 `items` 时，网关以前只认 `experts`，会读成空列表；现在照官方先取 `items`。

## [1.6.0] - 2026-10-28

任务中心补上官方新出的「体验某位专家」任务。客户端没带会话 id 的对话，上游会话 id 从第一轮起就不变，网关重启、换号再换回来也接着用；`glm-5.3-flash` 这类要同一个号、同一个会话 id 才命中缓存的模型，不会再因为网关换了 id 而整段重算。

### 新增

- 任务中心和「一键完成」支持官方 2026-10 新上的 5 个「体验某位专家」任务（`WorkBuddy_Valorant` 和四个 `expert_use_*`）：网关找到对应的专家，召唤后真实对话一次。这批任务还没在真实账号上点亮过，跑完进度没动时，面板会提示可能需要官方客户端。同一批的关注公众号任务要在微信里做，面板做不了。见[任务](tasks.md)。
- 网关记下每段对话最近用过的 3 个号。粘性绑定过期、当前的号用不了或者换号重试时，先回到这些号，上面还留着这段对话的前缀缓存，见[会话粘性](gateway.md#会话粘性)。

### 变更

- 客户端没传 `conversation_id` 时，出站的 `X-Conversation-ID` 从第一轮起就定下，整段对话不变。以前第二轮会换一次，`glm-5.3-flash` 第二轮因此整段未命中。开头（系统提示词和第一条消息）逐字相同的请求，在同一个号上第一轮共用一个会话 id，第二轮看到回复不同再分开。
- 会话 id 的记录和每段对话用过的号存进 `state_file` 同目录的 `sessions.json`，配了 Upstash 时另存一份，保留 7 天，网关重启后接着用。数据目录已经挂卷的 Docker 部署不用改，备份时把这个文件一起带上，见[部署](deployment.md)。
- 「大前缀未命中」的日志改成按对话对照上一轮：换了模型、换了号、会话 id 变了、客户端压缩了历史，记 INFO 并写明原因；号和会话 id 都没变仍未命中才记 WARN，带上距上一轮多久。以前只要这个模型命中过，之后哪一轮整段未命中都记 WARN，分不出是换了号还是上游没留住缓存。

### 修复

- 单个任务点「一键完成」时先接受任务。上游不给没接受的任务记进度，以前只有任务中心队列和批量的「一键完成可自动任务」会先接受。

## [1.5.1] - 2026-10-24

对照官方 npm 上新发的 CLI 2.174.0 核对了登录：登录和刷新令牌的接口没有变，网关不用跟着改。顺带补上两处跟官方不一致的地方。

### 修复

- 添加账号时，上游以「席位已满 / 授权已过期 / 试用已过期」（`12005` / `11212` / `11216`）拒绝登录，面板直接显示原因和上游的提示，例如「登录被拒：席位已满（code=12005）：…」。以前只显示 `http_error: upstream 403`，看不出为什么。其他登录请求出错时，错误信息也带上上游的业务码和提示。
- 导入官方客户端格式的凭证时，到期时间按毫秒认：官方存的是毫秒，以前当成秒，网关一直以为令牌离到期还早、不会主动刷新，令牌真到期后这个号的对话全部 401。网关自己登录、刷新写的凭证不受影响。

## [1.5.0] - 2026-10-24

上游成批风控一个域的账号时，网关会暂停这个域，不再把剩下的号一个个送进风控；被 11140 限制的号提示去官方申诉。渠道指纹多清洗几类常见的客户端提示词。账号池宽屏默认改成卡片；请求记录和运行日志分成两页，失败的请求直接显示原因。

### 新增

- 风控波暂停：15 分钟内同一个域有 2 个号被上游 `11140`「账号存在异常行为」限制，就把这个域其余的号暂停 30 分钟，账号池里显示为「风控暂停」，到期自动恢复，点「解冻」可提前恢复单个号。另一个域照常可用。阈值、统计窗口和暂停时长可在配置页的「账号池与流量治理」里改，阈值填 `0` 关闭，见[网关与选号](gateway.md#错误分类与账号处置)。
- 请求记录显示失败原因：失败的请求多一列「原因」，是回给客户端的错误消息（流中途出错时是上游的错误帧），最多 200 字，悬停看全文，搜索框也能搜；归档里一起保存。
- 渠道指纹清洗多认几类会被上游以 `code 11128` 拦下的内容，系统提示词、用户、助手、工具消息里都会改：
  - 「You are … powered by / built on / created by …」这类自我介绍句，整句换成中性的一句；
  - DeepSeek Harness 的提示词；
  - OhMyOpenCode 插件的身份句。

### 变更

- 「请求记录」从「运行日志」页拆出来，侧边栏单独一个入口。「运行日志」只放网关的系统和任务日志，每次调用的流水行不再写进去（终端和 `docker logs` 照常打印）：以前三类日志共用最近 500 行，请求一多，签到结果和告警很快就被挤掉。频道改成「全部 / 任务 / 系统」，旧的「对话」频道链接会转到请求记录。
- 账号池宽屏默认显示卡片，放得下几列就排几列；冷却中的卡片描橙边、禁用的描红边，冷却原因和限流的模型单独列出，点卡片右上角的箭头看详情。搜索框那一行可以切回表格，选了哪种记在本浏览器；卡片视图用旁边的下拉排序，手机端也能排序了。
- 被 `11140` 限制而禁用的号，原因从「重新登录」改成「去官方申诉」：这类号 token 是有效的，重新登录一般解不开。
- 面板里的悬停说明（积分、限流解封时间、User-Agent、积分构成分段等）不再用浏览器自带的小字提示，改成跟面板配色一致的提示框，悬停片刻淡入，用键盘 Tab 移到上面也会显示；代码、密钥和日志框的底色也统一跟随浅色 / 深色主题。

## [1.4.0] - 2026-10-21

面板有了网页图标。

### 新增

- 面板有了网页图标，浏览器标签页和手机主屏幕上都能认出来。

### 变更

- 更新开源许可，见仓库的 [NOTICE](https://github.com/yreidev/workbuddy2api-panel/blob/main/NOTICE)；发布包和 Docker 镜像附带许可文件，「版本信息」窗口列出许可和源码地址。

## [1.3.0] - 2026-10-21

可以给别人发客户端密钥了：每个密钥单独限到期、用量和模型，用量按密钥统计。Base URL 多写了 `/v1` 时，客户端能直接看到怎么改。

### 新增

- 面板新增「密钥」页，管理[客户端密钥](api.md#客户端密钥)：给别人用时建一个发过去，不用再把 `api_key` 发出去。
  - 客户端密钥只能调 `/v1/*`，登不了面板。`api_key` 改叫管理员密钥，照旧能登面板、调全部接口，不受下面这些限制。
  - 每个密钥可以停用、设到期时间、设每天（北京时间 00:00 重置）和总量的请求次数 / token / 积分上限、设模型白名单。
  - 白名单按经模型路由改写后实际发上游的模型名匹配，只认 `*` 通配；`/v1/models` 只列放行的模型。
  - 原文随时能复制、能重新生成；「接入方法」给出各客户端的填法。
- 被拦下的请求按入口协议回错误并说明原因：
  - 停用、过期、删掉回 401；
  - 白名单外的模型回 403；
  - 到上限回 429，带 `X-Should-Retry: false` 让 SDK 别自动重试，每天的上限另带到 00:00 的 `Retry-After`。
- 请求次数只算成功的请求：没号可用、上游报错的事后退还，号池出问题时客户端的自动重试不会把次数烧光。
- 用量统计加密钥维度：
  - 用量页多了「按密钥」明细，可以按密钥筛，整页只算这个密钥的请求；
  - 请求记录多了「密钥」列，搜索也认密钥名；
  - 1.3.0 之前的数据显示为「未区分」。
- 只要建过客户端密钥，`/v1/*` 就必须带有效密钥，`api_key` 为空也一样，免得白名单和上限一绕就过。`api_key` 为空时面板谁都能打开、看得到密钥原文，「密钥」页会提醒先设管理员密钥。
- 密钥存在数据目录的 `api_keys.json`（`0600`），备份时记得带上。

### 修复

- 请求发到 `/v1/v1/...`（客户端自己会拼 `/v1`，Base URL 又写了 `/v1`）时，网关回 400 并说明「Base URL 不要带 /v1」。以前回 404，Claude Code 收到 404 一律提示所选模型不存在或没有权限，看不出是地址写错了。Claude Code 的路径按 Anthropic 格式回，其余入口按 OpenAI 格式回；这类请求不校验密钥，也不打上游。

## [1.2.1] - 2026-10-20

上游错误按官方客户端的错误码表重新归类，国际版 deepseek 不再因为一次「模型繁忙」整号停十分钟；客户端发来的压缩请求体也能正常处理了。

### 变更

- 上游错误先看业务码再看状态码和文案，码表和归类照官方客户端（内置 CLI 的错误码枚举），对照见[官方客户端对照 · 错误码](official-client.md#错误码)：
  - `14003`「模型繁忙」和每秒、每分钟限额（`6001` `6002` `6005` `6006`）没给重置时间时，只冷却这个号的这个模型约 30 秒，当场换号重试。以前落进通用 429，整个号冷却约 10 分钟：10-20 生产上两个国际版号各撞一次 14003 就全停了。所有号的这个模型都在冷却时回 429 并带 `Retry-After`，客户端稍等重试即可；
  - 按模型限额从只认 `6004` 扩到 `6000`–`6008`，冷却到上游给的重置时间，换别的模型照样可用；
  - 额度用完的业务码（`14001` `14012` `14013` `14014` `14019`，以前只认 `14018`）按余额不足冷却到次日 04:00，不再冷却十分钟后又被选中；
  - `14015`（授权过期）、`14016`（企业未激活）按账号故障软冷却，原因里带业务码；`10105`（同时进行的会话太多）账号冷却约 60 秒；
  - 流式回复中途的错误帧同样按业务码处置；
  - 错误响应的 `gateway_hint` 按业务码细分：模型繁忙、按模型限额、会话太多各有说明。
- 上下文超限按官方的词表认各家模型供应商的说法（`maximum context length`、`Input length too long`、413 `Request Entity Too Large` 等），不罚账号、不换号、原文返回；以前只认 `11115` 和 `prompt is too long`，其余的会被当成限流或普通错误换号重试。

### 修复

- 客户端发来压缩过的请求体（`Content-Encoding` 为 gzip、deflate、br、zstd，或没标头但内容是 gzip）时网关先解开再处理。以前原样转给上游，上游回 `11101`（`invalid character '\x1f'`），生产 10-19 至 10-20 有四十多次。解不开或不是合法 JSON 的请求在网关就回 400，不再打上游。

## [1.2.0] - 2026-10-20

Claude Code 和 Codex 可以直接接网关了，配上模型路由后客户端不用配模型。两个入口目前只用离线测试验证过翻译与转发，还没有拿真实的 Claude Code、Codex 跑过长对话。

### 新增

- Claude Code 入口 `POST /v1/messages`（Anthropic Messages 格式）与 `POST /v1/messages/count_tokens`，Codex 入口 `POST /v1/responses`（OpenAI Responses 格式）。请求翻译成 OpenAI 对话格式后走和 `/v1/chat/completions` 完全相同的流程：选号、换号重试、会话粘性、出站对齐、用量与请求日志都一样，回复再翻译回客户端的格式，流式逐帧转换。协议翻译用 [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) 的翻译层。错误按客户端协议返回；模型名不在上游目录里时直接回 404 并说明该设哪个变量，不拿每个号去试。`count_tokens` 只按字数估算。Claude Code 用 `ANTHROPIC_API_KEY` 时发的 `x-api-key` 头也认。接法见 README 的[接入客户端](../README.md#接入客户端)，细节见 [API 参考](api.md#claude-code-与-codex-入口)。
- 模型路由：面板「模型与档位」顶部新增规则表，客户端发来上游目录里没有的模型名时，从上往下找第一条匹配的规则改用目标模型，三个对话端点都生效。只认 `*` 通配、不区分大小写；目录里有的名字和带 `cn:` / `global:` 前缀的名字不改。可以一键把 Claude Code 三档（opus、sonnet、haiku）加到最前面；被前面更宽的规则挡住、永远轮不到的规则会标红；「试一下」输入模型名看会被怎么处理。规则存在 `config.json` 的 [`model_routes`](configuration.md#模型路由)，保存即生效，默认没有规则。

### 变更

- 一键更新的进度窗改成「下载安装包 → 校验并试运行 → 重启网关」三步，配一条贯穿全程的总进度条：下载按字节走，每做完一步填满一段；下载那一步做完后仍显示下了多少，重启时显示已等几秒；进度每 0.8 秒刷新一次（原来 1.5 秒，服务器上安装包一两秒就下完，常常看不到进度）。进度窗是正在运行的版本的页面，所以要从 1.2.0 再往后更新时才看得到。
- 从源码编译需要 Go 1.26（原来 1.22）；Docker 镜像的编译环境同步升级。翻译层让程序变大：Linux x64 的发布包约 4.4 MB → 7.6 MB，解压后的可执行文件约 11.5 MB → 21.3 MB。

## [1.1.2] - 2026-10-20

出站请求按官方 WorkBuddy 桌面端安装包对齐（国内版 5.8.3、国际版 5.8.4，两者都内置 CLI 2.161.0），依据和未对齐的项目见[官方客户端对照](official-client.md)。实测只用了国内版、国际版各几个个人免费号和少数几个模型（deepseek、glm、kimi），企业号、付费号以及 GPT、Gemini、Grok 都没有测到。

### 新增

- 国内版请求出错时照官方内置 CLI 换入口、换地址（国际版官方没有这一套，网关也不做）：
  - 对话换入口：`www.workbuddy.cn`（或 `copilot.tencent.com`）返回 408、502、503、504，连不上、超时（含响应头超时），或者 2xx 却没有内容时，同一请求改发备用入口 `wb.tencentbuddy.com` 一次；响应体 `retry_policy.retry` 为 `false` 时不换。60 秒内连续 3 次基础设施类失败就熔断 15 秒，期间直接发备用入口；
  - 对话换地址：DNS 解析失败时先换地址再换入口；408、502、503 和传输错误在换不了入口时换地址（504 不换）。候选地址是腾讯云 HTTPDNS 查到的 IP，备用入口另加官方内置的备用 IP；请求钉到这个 IP 上发，域名和证书校验不变。30 秒内失败过的 IP 跳过，上次成功的排第一个；同一请求换过的地址记住，后续重发沿用；
  - HTTPDNS 照官方：调用方最多等 600 毫秒，查询本身不取消、查完写进缓存；单个请求连续 300 毫秒没有收发才算超时；结果缓存 300 秒，过了 225 秒在后台续期，续期时现取服务 IP 列表；缓存没命中时每次各查一路；
  - 拉模型目录：5 秒总预算内依次试主入口、备用入口、备用 IP，408、502、503、传输错误或返回的目录无效时换下一个；
  - 登录与刷新令牌不换入口（官方也不换）；发起授权和刷新令牌在 408、502、503、传输错误或返回无效内容时依次换 HTTPDNS 地址重发。每次尝试单独计时：发起授权、刷新令牌 8 秒，轮询、取账号 4 秒；
  - `chat_base_cn` 配成备用入口时只换地址，配成别的地址时整套不生效；
  - 生产（美国机房）实测：HTTPDNS 查到三个入口的 IP，钉到每个 IP（含备用 IP）拉模型目录都成功。这种网络下一次完整查询约 1.4 秒，第一次按没有结果返回，之后命中缓存。

  见[官方客户端对照](official-client.md#备用入口)。
- 配置项 `upstream.model_optimization`（面板「上游与高级 → 出站请求」里的「允许上游用对话做模型优化」），默认关闭：每条对话都带 `X-Private-Data: true`。两个安装包的产品配置都让「模型优化」默认关闭，所以这就是官方客户端没动过这个开关时的行为。打开等于在桌面端打开这个开关：个人号发 `false`，企业号仍发 `true`（新版官方 CLI 对企业号一律不允许）。保存即生效，见[配置](configuration.md)。

### 变更

- 客户端没传 `conversation_id` 时，同一段对话的 `X-Conversation-ID` 不再每轮都换：对话的第一个请求新生成一个；历史里出现第一条助手回复以后，按「账号 + 系统提示词 + 第一条用户消息 + 第一条助手回复」认出这段对话，第一次认出时生成一个记在内存里，此后整段对话不变，两个域相同。记录在最后一次使用后保留 2 小时，网关重启或隔了更久再接着聊会换一个新 id，上游缓存断一次。官方客户端也是整段对话用同一个会话 id，上游的前缀缓存按它命中：实测 `glm-5.2` 在会话 id 稳定时第二轮 8 次全部命中，每轮换新 id 只命中 3/10，没命中的一轮积分是命中时的 3 倍多。加上第一条助手回复，开头逐字相同的两段不相干对话仍会拿到不同的 id；两个域、4 个模型共 29 次串会话测试，都没有带出别的对话的内容。1.1.0、1.1.1 里「每轮新生成」「国内版客户端没给就不发」的做法由此取代，见[会话粘性](gateway.md#会话粘性)。
- 会话 id、轮次 id、消息 id 改成官方的形状（内置 CLI 2.161.0 的 `uuidv7()`）：会话 id 是带连字符的 36 位 UUID v7，轮次 id 和消息 id 是去掉连字符的 UUID v7，前 48 位都是生成时的毫秒数。以前都是随机或哈希出来的 32 位十六进制，按内容派生的会话 id 和轮次 id 现在第一次派生时生成、记在内存里。链路头的 span id 改为每条消息单独随机，不再截消息 id。
- 任务中心和各类上报不再发带网关名字的 id：以前对话活跃上报、夜间对话、领养前置、连登上报、任务中心的事件链里，会话 id、轮次 id 是 `wb2api-rm-…`、`wb2api-tpl-…`、`wb2api-<毫秒>` 这类自造值，消息 id 是 `msg-pb`、`msg-…-assistant` 这类值，定时任务的名字是「wb2api 自动化」。现在都用上面官方形状的 id，三个 `chat_message_*` 事件带同一个模型消息 id，定时任务名改成「每日资讯简报」。真发了对话的几处（夜间对话、体验模型的对话任务），上报和这次对话用同一个会话 id、轮次 id。
- 网关不再自动补 `prompt_cache_key`（客户端自己带的照转）。官方客户端不发这个字段，实测它也没有让哪个模型的缓存命中变多，`glm-5.2` 每轮换新会话 id 时带上它反而命中更少。1.0.0 同步自上游的「`prompt_cache_key` 回退到会话键」和 1.1.0 里「`prompt_cache_key` 仍按会话键区分不同对话」的做法一并去掉。
- 新会话分配账号时也看成本分层：先只留这个模型最便宜的一层（实测免费 > 尚无观测 > 实测收费，成本探索照常），再按会话键挑号。以前新会话不看成本分层，会绑到实测收费的号上，即使池里还有免费的号。已经绑定的会话不因此换号，见[选号策略](gateway.md#选号策略)。
- 企业号补上部门全名：官方给有部门全名的账号在桌面端请求上带 `X-Department-Info`、在上报事件里带 `enterprise`，网关以前没存这一项。现在登录时取账号就存进凭证文件的 `account.departmentFullName`（命令行登录工具和 `login.sh` 也写），1.1.2 以前的凭证文件在下一次刷新令牌时补上；有值才发，个人号不变。池里没有带部门的企业号，没有实测。
- 国内版请求全部改发官方产品入口 `www.workbuddy.cn`。以前对话、刷新令牌、登录、模型目录、成长任务和任务中心发往 `copilot.tencent.com`（官方的备用入口），积分、签到、积分补偿、开学季活动和小程序上报发往 `www.codebuddy.cn`（桌面端里只用于网页链接）。生产对比了两个域名：对话、模型目录、积分与签到状态、成长任务和猫猫旅行的查询、任务中心的专家列表、登录的发起授权和轮询，结果都相同。会改动账号状态的请求，网关本来就会自动做的几样用新代码在生产上真做了一次：两个域各刷新一个号的令牌、3 个号的旅行领奖、1 个号的旅行出发，都成功；其余的用必然失败的参数按新形状发（今天已签过的签到、没完成的任务领奖、不存在的兑换档位、没有次数的抽奖、已领过的积分补偿、小程序领不存在的任务等），都返回业务错误，说明路径和认证都对。面板添加国内版账号时打开的授权页随之变成 `www.workbuddy.cn`。详见[官方客户端对照](official-client.md#国内版域名)。
- 对话请求：
  - 补上官方每条都带的 `X-Agent-Intent`、`X-Agent-Type`、`X-Private-Data`、W3C `traceparent` 与单行 `b3`；企业号多带一个与企业 ID 同值的 `X-Tenant-Id`；
  - 带了思考档位时补 `reasoning_summary: "auto"`；
  - `X-Product` 由 `WorkBuddy` 改成 `SaaS`：官方请求框架给经过它的每个请求都加部署类型，两个安装包都是 `SaaS`；
  - 去掉官方对话请求里没有的头：`Origin`、`Referer`、`Accept-Language`、`X-CodeBuddy-Request`、`X-Machine-ID`、`X-Session-ID`、`X-Root-Request-ID`、`X-Device-Token`，以及个人号的 `X-No-Enterprise-Id`、没有登录域时的 `X-No-Department-Info`；
  - User-Agent 改成内置 CLI 的取值：国内版 `WorkBuddy/5.8.3 WorkBuddy/5.8.3 CLI/2.161.0`，国际版 `WorkBuddy/5.8.4 workbuddy-ai/5.8.4 CLI/2.161.0`；`X-IDE-Version` 跟着改成 5.8.3 / 5.8.4。
- 积分、签到、上报、外观、专家列表这些请求改成桌面端后台服务的形状：
  - UA 由单段的 `WorkBuddy/5.5.4` 改成 `<应用名>/<版本> WorkBuddy/<版本> CLI/2.161.0`，应用名国内版是 `WorkBuddy`、国际版是 `workbuddy-ai`；
  - 补上官方请求框架每个请求都带的 `X-Requested-With`、`X-Product: SaaS` 和 `X-Request-ID`（32 位十六进制，每次新生成）；`X-Domain` 改成登录域（任务中心几个请求以前填的是带 `https://` 的完整地址）；
  - 不再带 `X-CodeBuddy-Request`；
  - `Accept-Language` 只在积分查询上带，值为 `zh` 或 `en`（以前每条都带 `zh-CN` / `en-US`）；
  - `X-Device-Token` 只在签到上带。
- 各类请求的 `Accept-Encoding` 照官方各自的取值发（以前都是 Go 默认的 `gzip`）：
  - 桌面端的请求（对话、刷新令牌、登录、模型目录、积分、签到、上报等）是请求框架 axios 的 `gzip, compress, deflate, br`；
  - 网页登录码请求是 Node 内置 fetch 的 `br, gzip, deflate`，另补它默认带的 `Accept-Language: *`、`Sec-Fetch-Mode: cors`；
  - 官网网页和国际版注册页是 Chrome 的 `gzip, deflate, br, zstd`，小程序网页是 iOS WebKit 的 `gzip, deflate, br`；
  - 响应按 `Content-Encoding` 解压，br、zstd 用 [andybalholm/brotli](https://github.com/andybalholm/brotli)、[klauspost/compress](https://github.com/klauspost/compress)。生产实测上游目前不压缩响应，对话流照常。
- 设备与平台按 macOS 版官方客户端对齐（对照的两个安装包都是 macOS 版）。以前上报事件里写的是 Windows，Windows 版官方会带腾讯闭源 SDK 算出的设备标识 qimei36，网关做不出来；macOS 版官方本来就不带它和 `X-Device-Id-List`。具体是：
  - 桌面端上报和对话活跃上报的公共字段照 5.8.3 的事件处理器补齐：系统 `darwin` / `arm64` / `24.6.0`、`cpuModel: Apple M2`、8 核、16 GB，`machineId` 改成 macOS 的大写 UUID 形状，补上 `cpuModel`、企业号的 `enterpriseId`，后台服务事件的 `sessionId` 改为空串，去掉 5.5.6 才有的 `presentAt`；对话活跃上报以前只有业务字段，现在也带这些公共字段；
  - 官网网页、client-login 和国际版注册页的 UA 改成 Mac 上的 Chrome 152（国际版注册以前是 Windows 上的 Chrome 120），`Sec-CH-UA-Platform` 改成 `"macOS"`；
  - 网页上报照官网前端的公共参数：`os` / `osVersion` 由 UA 解析（`macOS` / `10.15.7`，以前是 `Win32` / `10.0`），补上 `sessionId`、`username`、`type`、`product: UserCenter`，`machineId` 改成 32 位十六进制，去掉 `arch`；
  - 生产实测这几种上报都返回成功，成长任务列表正常。见[官方客户端对照](official-client.md#设备与平台)。
- 积分查询改用官方桌面端的三个接口：汇总、付费包、免费包同时查，两个域路径相同。余额以汇总为准，单包额度按官方读精确值字段。以前的 `/v2/billing/meter/get-user-resource` 在官方 5.8.3 里已经没有了；生产对比，按旧接口整数字段算出的余额和官方汇总对不上，新算法一致。命令行积分工具 `cmd/credit` 改用同一套查询，企业号改查企业额度，不限量的企业号标 `unlimited`、不计入总计。见[官方客户端对照](official-client.md#积分与签到)。
- 签到前先查签到状态：活动没开或今天已签就不再发签到请求（官方桌面端也是先查状态，用户点了才签）。国际版不再先试一遍不带 `/v2` 的签到路径。
- 成长中心（任务、猫猫旅行、连登、抽奖、补签卡、兑换）、积分补偿、新手礼包、试用、账号资料（同步昵称）改成官网网页的形状：这些接口官方只在官网网页上调，桌面端点“成长中心”打开的就是浏览器。请求发往官网域，带 `X-Client-Platform: web` 和浏览器的 UA、客户端提示（`Sec-CH-UA*`）、`Sec-Fetch-*`，不带 `X-User-Id`、`X-Domain` 等桌面端的头。认人照官方的流程用网页登录态：先用账号令牌换一次性登录码（`POST /v2/plugin/device/auth/code`），再打开 `/console/client-login` 换到 session Cookie（照浏览器跟随它的跳转打开目标页），之后这些请求只带 Cookie、不带 `Authorization`；Cookie 失效（401）时自动重取一次。每个账号一份登录态，只存在内存里，重启后重取。另外：任务列表先查订阅任务状态；接受任务改用不带 `/v2` 的路径；领奖、领养等不再带空请求体，旅行领奖发 `{}`；兑换、抽奖的 `client_token` 带上网页的前缀；新手礼包先查领取状态，开放且没领过才领。国际版没有成长体系，任务列表直接返回空，不再请求上游。见[官方客户端对照](official-client.md#官网网页的请求)。
- 小程序限定任务（列表、接受、领奖）改成官网网页嵌在微信小程序里的形状：发往官网域（以前发往对话域），带 `X-Client-Platform: miniprogram`、`Authorization: Bearer` 和微信小程序 web-view 的 UA，其余和网页相同；不再带旧版 CLI 的 `X-CodeBuddy-Request`、`X-User-Id`、`X-Domain`、`X-Device-Token`。开学季活动的接口和小程序埋点上报以前没设 UA（发的是 Go 默认的 `Go-http-client/1.1`），改用同一个小程序 UA。领奖不再在 400 时改走网页领奖（官方小程序只有这一种形状）。生产实测任务列表正常，领不存在的任务回「任务没完成」。
- 登录（面板添加账号和命令行登录工具）改成官方桌面端后台服务的形状：发起授权的 `platform` 国内版改为 `workbuddy`、国际版改为 `workbuddy-ai`；带上官方的 `X-No-Authorization` 等标记、`X-Custom-Channel-Id` 和后台服务的 UA；不再带旧版 CodeBuddy CLI 的 UA 和 `Origin`、`Referer`；国内版取账号改用 `/v2/plugin/account`；国际版取到账号后照官方再取一次账号列表 `/v2/plugin/accounts`（失败只记日志）。链路头照官方：每次登录生成一个登录会话 id，发起授权、轮询、取账号带同一条 trace 的 `X-Trace-ID`、`b3`、`X-B3-*`（国际版发起授权不带这几个，官方也不带）和各自子 span 的 `traceparent`；授权页地址追加 `version=<客户端版本>`，国内版另加 `traceparent`、`loginSessionId`、`login_owner_id`。生产实测发起授权、轮询、取账号都正常，加了参数的授权页两个域都能打开；国内版扫码登录走完了整个流程：扫码后拿到令牌和账号，按面板的方式落盘、读回，再用它拉模型目录、查积分包都成功。见[官方客户端对照](official-client.md#登录)。
- 刷新令牌改成官方的形状和流程：
  - 请求体 `{}`（以前没有请求体），仍带 `X-Auth-Refresh-Source: plugin`，补上 `X-Product: SaaS`、`X-Request-ID` 和根 span 的链路头，去掉官方没有的 `Origin`、`Referer`、`Accept-Language`、`X-CodeBuddy-Request`、`X-Machine-ID`、`X-Session-ID`；
  - 刷新成功后用新令牌取一次账号（国内版 `/v2/plugin/account`，国际版 `/v2/plugin/accounts`），照官方挑出对应的那个账号，把昵称、部门全名等合并进本地，再照官方比对身份（账号类型、企业 id、`oneidAccountId`、部门全名、`idp`、令牌的 `tokenType` 和登录域），变了就当刷新失败；取不到账号、新令牌和旧的一样也当失败，新令牌不写回。为此凭证文件多存账号的 `type`、`oneidAccountId`、`idp` 和令牌的 `tokenType`，1.1.2 以前的文件第一次刷新时补上、不比对。uid 对不上照官方保留本地账号、照常用新令牌（以前当刷新失败）；
  - 生产实测两个域各刷新一个号：两个令牌都换了，旧的访问令牌刷新后仍能用；有效期国内版 30 天、国际版约 1 年。
- 模型目录：
  - 个人号只用内置 CLI 的 UA 拉一次 `/v3/config`，拉到的和官方桌面端是同一份；请求头同样是官方请求框架的形状；
  - 不再换成 IDE、CLI 的 UA 各拉一遍，也不再调只给企业号用的企业模型接口；
  - 企业号改用官方的企业模型接口 `/console/enterprises/{企业 ID}/config/models`（两个域都是），带 `chat` 标签的模型并进名单，和 `/v3/config` 合并。以前国内版用 `/console/enterprises/personal/models`、国际版用 `/v2/enterprises/personal/models`，都不是官方的接口。池里没有企业号，没有实测；
  - 名单更准：去掉的 `glm-4.7`、`glm-5.0`、`o4-mini`、`auto-chat`、`deep-model` 实测都用不了；国内版新增 18 个、国际版新增 8 个；带思考档位的模型国内版从 12 个增加到 18 个，国际版从 10 个增加到 18 个。

  代价有三条：
  - 少数模型的可选档位收窄到桌面端的范围，例如国内版 `deepseek-v4-pro` 只有 high / xhigh，请求 low 会被提到 high，扣费更多；
  - 只在旧目录里出现的模型（国内版 `default`，国际版 `gpt-5.3-codex`、`enhance-1.0`）不再列出，但直接请求照样转发；国际版专属的名字不带前缀时默认发往国内版，要加 `global:` 前缀；
  - 国内版几个模型在 `/v1/models` 里显示的最大输出从 393,216 变成桌面端目录里的 128,000，这个值只用于展示，不截断请求。
- 任务中心：
  - 桌面端上报的 UA、`X-IDE-Version`、事件里的版本号和提交号从 5.5.6 一起改成国内版 5.8.3，和其余请求用同一个版本；事件的公共字段见上面的「设备与平台」；
  - 专家对话改成普通对话请求的形状，只多带官方的 `X-Expert-Id`，团队专家另带 `X-Expert-Team-Task: true`，不再带 `x-codebuddy-request`；会经过上面的备用入口切换；
  - 网页上报照官网的 `sendBeacon` 发（`Content-Type: text/plain;charset=UTF-8`），用网页登录态（Cookie），事件里的 UA 和请求头一致；
  - 各事件的业务字段照 5.8.3 逐个核对改齐（以前照的是 5.5.6 的抓包）：
    - 对话链补上官方带的会话 id、轮次 id、模型等字段，去掉官方普通对话里没有的空 `buddyId`、`buddyName`；
    - `buddyapp_enter_click` 的 `isFirstPage` 由字符串 `"1"` 改成布尔值；
    - 设计画布、定时任务的事件补齐官方的字段；
    - 界面上报的事件（模板、灵感案例的点击、换主题、专家召唤、定时任务、Buddy 应用）照官方补上 `mode: LOCAL` 和空的 `buddyId`、`buddyName`。Buddy 应用的发现、曝光、进入三个事件以前把应用 id 填进 `buddyId`，官方是空串，只有授权确认、跳过绑定两个事件带应用；
    - 灵感案例改从官方静态站点现拉真实案例（和发现页同一份），事件里的案例 id、名字、类型、分类、提示词长度、在分类里的位置都是真实值，以前是写死的一个案例、提示词长度填 0。补上发现页的三次点击（分类、卡片、做同款按钮）和回首页发送时的 `query_recommend_prompt_send`；来源改成分类列表 `scene`，以前的 `discover` 不是官方的取值。站点拉不到时这个任务不上报；
    - 模板任务改用官方首页的模板列表，取工作模式下前 5 个按钮的真实 id 和名字，以前是编的 1 到 5。`template_used` 的 `template_id` 照官方改成数字，补上点模板按钮的埋点，建任务事件带上 `has_template`、模板 id 和名字。列表拉不到时这个任务不上报；
    - 尝鲜技能任务的 `fileCount` 改按 5.8.3 内置技能数算（49），以前照抓包写的 56；
    - 专家召唤的 `type` 改取专家的第一个分类（没有分类为 `all`），召唤按钮的页面地址改成专家中心 `#/experts`；
    - 和专家对话时，对话链带上专家 id（建任务事件的 `has_expert` 等四项、四个对话事件的 `expertId`）；专家使用事件的 `cost`（召唤到使用的毫秒数）和 `characterCount`（提示词长度）按实际算，以前是固定的 9000 和 14；
    - 换主题任务照外观设置页的顺序，先拉主题列表、再按账号的订阅包取版本档，然后设置主题、上报事件。事件里的 `vipLevel`、`series`、`type` 用真实值，以前是 `free`、空串、`unknown`；生产查到 `theme-tkmw7j` 是 `free`、`craft`。这个主题限时到 2026-11-02，下架后任务报「主题列表里没有」，不再盲设。

    仍是典型值的字段见[官方客户端对照](official-client.md#没对齐或没实测的)。
  - 去掉调试开关 `WB2A_DEBUG_CHAT`：它会把带令牌的请求头打到标准输出。

### 修复

- `upstream.client_name` 的文档说留空只发 `X-Product: SaaS`，实际留空等于 `WorkBuddy`，已更正。`upstream.client_version`、`upstream.cli_version` 的默认值、`upstream.user_agent` 的说明和面板里的占位文字也按新取值更正。

## [1.1.1] - 2026-10-19

### 修复

- 国际版账号对话被上游拒绝，返回 400 `code 11128`「request illegal」：1.1.0 起客户端没传 `conversation_id` 时网关不再发 `X-Conversation-ID`，国内版不受影响，国际版上游却要求必须带。现在国际版在客户端没给时用本轮新生成的轮次 id 补上，每轮都不一样，开头相同的两段对话不会撞成同一个会话；客户端给了照旧原样转发。国内版仍是客户端没给就不发。
- 上游 400 `code 11128` 不再被当成封号：这个码表示上游拦下了这一条请求，和账号状态无关，但文案和封号的 11140 一样是「request illegal」，以前混在一起，一条请求就能把账号禁用。现在按内容拦截处理：这条请求返回错误，账号不禁用、不冷却。升级前因此被禁用的国际版账号，在账号池点「解冻」即可恢复。
- 国际版账号不再显示「签到」按钮：国际版没有签到活动，上游会回「签到活动未开启或已过期」。后台定时签到本来就跳过国际版账号；直接调单个账号的签到接口时，现在也只刷新余额、不再请求上游。

## [1.1.0] - 2026-10-19

### 新增

- 导出凭证：账号池可以勾选账号后「导出凭证」，表头勾选框一次选中当前筛选结果，手机端在搜索框旁「全选」；单个账号在详情里导出。单个账号得到 `workbuddy-<uid>.json`，和数据目录里的凭证文件一模一样；多个账号得到一个 JSON 数组文件。文件里是能直接登录的凭证，请妥善保管。
- 企业版模型：每个国内版企业号单独拉一份自己的模型目录，拉的时候带齐企业身份（否则上游给的是个人号的名单）。只在企业号目录里出现的模型，比如企业开通的 Claude，会出现在 `/v1/models` 和面板「模型与档位」里并标「企业专属」，请求只派给目录里有它的企业号；别的号能用、企业号自己目录里没有的模型，也不再派给这个企业号。做法参考了 dsh-workbuddy-connect 与 cli2api，见[企业版模型](tasks.md#禁用暂停与企业版账号)。
- 导入认网关自己的凭证：「添加账号 → 导入 JSON」除了 cockpit tools 的文件，也能导入上面导出的文件（单个或批量），企业 ID、国内版 / 国际版、设备 token 原样保留，适合备份或迁到另一台网关。

### 变更

- Go 模块路径改为 `github.com/yreidev/workbuddy2api-panel`。只影响从源码编译或引用本仓库代码的人；镜像、二进制和配置不受影响。

### 修复

- 打开跨域负载均衡后，国际版账号几乎分不到不带前缀的请求：带会话的请求（客户端没传会话 id 时网关也会自己算一个，所以几乎是全部请求）分配账号时只在国内版号里挑。现在会话也在两域合池里分配，新会话可能绑到国际版号；已经绑定的会话不换号，等绑定过期（默认 30 分钟没有请求）、请求失败或绑定的号暂时用不了时才重新分配。
- 导入企业版账号时不再顺带签到（企业版没有签到，上游会拒绝）。
- 国际版企业号对话时不再声明「无企业」，改为带上企业 ID，与 cli2api、dsh-workbuddy-connect 的做法一致（国际版企业号尚未实测）。
- 客户端没传 `conversation_id` 时，网关不再把自己算出的会话键当作 `X-Conversation-ID` 发给上游。这个会话键只由系统提示词和第一条用户消息决定，开头相同的两段不相干对话会得到同一个值，上游可能把它们当成同一个会话。`prompt_cache_key` 仍按会话键区分不同对话，前缀缓存命中不受影响。
- 同样是客户端没传 `conversation_id` 时，两段对话的内容撞上不再共用同一个 `X-Conversation-Request-ID`：以前开头相同、中途走向不同的两段对话在同一位置发同一句话（比如「继续」），或者首轮逐字相同（同样的系统提示词和第一句话，中转站的渠道测试也是这样），上游会把它们并成一轮。现在每次用户发言新生成一个值，同一轮里的工具调用续轮凭网关转出去的工具调用 id 找回它，换号重试也沿用它，上游用量明细照旧按轮合并；网关重启时正在进行的那一轮会拆成两条记录，见[会话粘性](gateway.md#会话粘性)。
- 非流式请求：上游同时给了结构化的工具调用、正文里又带工具调用标记时，不再用从正文还原出来的调用覆盖真实的调用。
- 任务列表「全部接受」：常规任务都接受过时，不再直接回「所有任务均已接受」而漏掉还没接受的小程序任务（如小程序首对话）。
- 任务中心「使用平台专家」类任务：上游回复里同一段数据先出现别的 id、后出现服务端请求 id 时，不再误报「未找到服务端 requestId」。
- 国际版模型列表：`/v3/config` 探测全部失败、只剩企业端点而且它只给模型名时，不再当成探测失败（以前会把国际版号的模型列表清空）；探测到的模型顺序也固定按 id 排列，不再每次刷新都变。
- 连登奖励日志：奖品内容超长截断时不再把中文切成半个字（日志里会出现乱码）。
- 命令行签到工具 `signin_bin`：token 在两小时内过期时先刷新再签到。以前时长单位写错，只有已经过期的 token 才会刷新，快过期的 token 可能在签到途中失效。

## [1.0.0] - 2026-10-17

首个独立编号的版本。此前随上游编号（最后一个是 `1.13.0-panel`），从这一版起按语义化版本单独编号；相对上游与原始项目的全部能力见[项目来源与上游同步](upstream.md)。

### 新增

- 独立版本号：每个版本在 GitHub 上有对应的 Release（附五平台二进制和本版更新内容），Docker 镜像同时打 `1.0.0`、`1.0`、`1` 三个版本标签。
- 更新提醒：网关每 6 小时读取一次仓库里的更新日志，有新版本时面板弹窗列出新版本的变更和升级方法，没升级前侧栏版本号旁一直显示「有新版本」；可在配置页「服务」关闭（`panel.update_check`）。
- 一键更新：「有新版本」弹窗里点「更新到 vX」，网关从 GitHub Release 下载当前平台的程序，核对 sha256、试运行通过后放进数据目录的 `bin/`，再优雅停机、原地重启到新版，页面自动刷新。程序自带的版本保持不变：新版连续 3 次没能稳定运行会自动退回；点侧栏版本号打开「版本信息」，可以立即检查更新或手动退回。支持 Linux 与 macOS，Windows 仍需手动升级，详见[一键更新](panel.md#一键更新)。
- 本次更新：升级后第一次打开面板，弹窗列出这次升级包含的变更。
- 积分补偿：任务中心的「积分补偿」弹窗逐账号查询官方补偿活动，可单号领取或领取全部；签到排程会自动检查并领取。已禁用账号照常列出、可单独领取，但不参与「领取全部」。

### 变更

- 到期提醒在点「检查」之前，先用账号池的本地快照显示每个账号最早一批到期的积分。
- 同步上游至 `6b31db6`：客户端没传 `conversation_id` 时，`prompt_cache_key` 回退到会话键；请求发出前剔除工具名为空的工具调用。
