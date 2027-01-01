# 配置

配置文件是一个 JSON，默认读取当前目录的 `config.json`（Docker 镜像默认读取 `/app/data/config.json`），可用 `-config <路径>` 指定。文件不存在时程序会自动生成一份推荐配置（`api_key` 为随机值）。完整样例见仓库根目录的 [`config.example.json`](../config.example.json)，里面的密钥都是 `test_key` 之类的占位值。

大多数配置项都能在面板「配置」页直接修改，保存后立即生效；需要重启的字段，面板会在保存后列出来。

- [最常改的几项](#最常改的几项)
- [国内版防风控保守参数参考](#国内版防风控保守参数参考)
- [字段速查](#字段速查)
- [上游超时](#上游超时)
- [环境变量](#环境变量)
- [热生效与写回规则](#热生效与写回规则)

## 最常改的几项

| 字段 | 默认 | 什么时候改 |
|---|---|---|
| `api_key` | 自动生成时为随机值 | 想换成自己的密钥。**为空 = 不鉴权**，暴露到局域网或公网前务必设置 |
| `listen` | `:7863` | 换端口，或只监听本机（`127.0.0.1:7863`） |
| `pool.max_in_flight` | `3` | 单个账号同时处理几个请求 |
| `pool.cross_realm` | `off` | 同时有国内版和国际版账号，想让不带前缀的模型名在两边合池负载均衡（`merge`），或者国内版优先、国际版只做后备（`cn_first`） |
| `pool.credit_floor` | `0`（关） | 防止收费模型把余额打穿，样例配置里是 `100` |
| `prompt.mode` | `passthrough` | 客户端的系统提示词频繁被上游内容审核误拦时改成 `custom` |
| `schedule.*_enabled` | 全部 `true` | 关掉不需要的定时任务 |
| `global.enabled` | `true` | 只用国内版、想彻底关掉国际版路由时设 `false` |

## 国内版防风控保守参数参考

网关默认配置面向通用场景保持向下兼容；如果运行国内版多账号池、希望降低同出口高频并发与批次集群特征，可在面板「配置」页右上角点击 **「防风控保守预设」** 预览并一键填入表单草稿（全部为热生效项，不直接保存，不改单号最大在途、国际版限频、密钥、代理或设备画像）：

| 配置项 | 默认 | 面板保守预设 | 50+ 大号池可进一步收紧 | 说明 |
|---|---|---|---|---|
| `pool.max_rpm` | `0`（不限） | `6` | `4`–`6` | 限制国内版单账号每分钟请求数，避免单号突发吃 `429` 或风控升级 |
| `schedule.balance_refresh_minutes` | `5` | `30` | `30`–`60` | 降低后台余额轮询频率（本轮结束后才重排下一轮，无重叠） |
| `schedule.keepalive_account_delay` | `0` | `3m` | `3m`–`5m` | 保活专用账号间大间隔异步错峰，避开多号同秒轮换刷新令牌 |
| `schedule.task_account_delay` | `2s` | `15s` | `20s`–`25s` | 签到、余额、批量测活的账号间基础停顿 |
| `schedule.task_account_jitter` | `3s` | `15s` | `25s`–`35s` | 账号间随机附加抖动上限，打破固定节拍 |
| `schedule.checkin_on_add` | `false` | `false` | `false` | 新号入池不立刻发签到，交由定时签到错峰 |
| `upstream.device_token_max_age` | `0`（关） | 动态供票时自动填 `5m` | `5m` | 仅在已接入外部文件 / 按号目录 / 推送 API 时开启，超期停发绝不发死票；未配置或静态配置时保持 `0` |

> [!TIP]
> **大请求（>2 MiB）遭遇 `ECONNRESET` 排查提示**：上游边缘网关在拒收已失效的会话令牌时，若线上传输请求体超过 `2 MiB`（开启默认正文 gzip 后通常对应含大图或超大上下文的请求），往往直接重置连接而非返回 `401`。网关现已自动对该类首字节前重置发起至多一次只读余额探针复核——若探针确认为 `401` 将直接走既有按需刷新 / `12153` 禁用闭环，不再误触发主入口熔断或多 IP 盲重发；未确认 `401` 时会在运行日志与面板「请求记录」中明确标注 `large body reset (wire ... > 2 MiB; possible edge 401)`。

## 字段速查

### 基础

| 字段 | 默认 | 说明 |
|---|---|---|
| `listen` | `:7863` | HTTP 监听地址 |
| `api_key` | 空 | 管理员密钥：能登面板、调全部接口，不受客户端密钥的上限约束；空 = 不鉴权（但建过[客户端密钥](api.md#客户端密钥)后 `/v1/*` 仍必须带密钥） |
| `auth_dir` | `./auths` | 账号凭证目录 |
| `state_file` | `./data/state.json` | 账号池状态文件；用量统计、请求归档、模型探测结果、客户端密钥（`api_keys.json`）、新平台账号与账本（`providers.json`、`providers.json.activity.json`、`providers.json.attempts.json`）、会话记录（`sessions.json`）都放在同一目录 |
| `dns_servers` | 空 | 出站解析只问这几台 DNS 服务器，按顺序试，前一台连不上换下一台；每项是 IP 或 `IP:端口`（没写端口用 53），写域名会在启动时报错。空 = 用系统解析器。用在没有 `/etc/resolv.conf` 的环境（Android、精简容器），那时 Go 的解析器会退回问本机 53 端口，查什么都失败。换的是整个进程的解析器：对话、积分、网页请求，更新检查、Redis 镜像都跟着换；国内版的 HTTPDNS 和钉 IP 的连接本来就直接连 IP，不受影响。需重启 |
| `server.read_timeout` | `300s` | 读取一个入站请求（含上传请求体）的总时长上限。大上下文请求经反代转发超时会报 400 `read body: i/o timeout`，可调大；`0` = 不限制 |
| `debug` | `false` | 调试模式：额外输出带 `DEBUG: ` 前缀的诊断日志（选号、上游响应头耗时、流首帧/结束与有效帧数、空闲看门狗掐流、取消来源等），排查完关掉。只打时序、计数、状态与取消来源，**不打印提示词、响应正文、请求头或令牌**。面板「配置 → 服务 → 调试模式」保存即生效（热生效）；`WB2A_DEBUG=1` 环境变量覆盖 |
| `panel.package_detail_limit` | `5` | 积分构成页单个账号默认展开的最早到期积分包数，其余折叠 |
| `panel.update_check` | `true` | 每 6 小时从 GitHub 读取一次更新日志，有新版本时面板提醒，并可[一键更新](panel.md#一键更新)；`false` = 不联网检查，也不出现一键更新按钮。见[更新提醒](panel.md#更新提醒) |
| `panel.update_channel` | `stable` | 更新通道（热生效）：`stable` 仅追踪正式版；`prerelease` 同时追踪正式版与预发布版（`alpha` / `beta` / `rc`）。需开启 `panel.update_check`；在「配置 → 服务」或侧栏「版本信息」弹窗均可切换 |
| `panel.announcements` | `true` | 启动后立即读取并每 15 分钟从 GitHub Raw 拉取官方公告（失败、超时、非 200 HTTP、超过 256 KiB、非法 JSON、`schema_version` 不匹配或无缓存时意外返回 304 时自动回退到 `cdn.jsdelivr.net` 镜像），热生效；`false` = 停止联网拉取、不再弹窗或显示未读角标（公告中心仍可打开查看关闭状态）。见[全局公告](panel.md#全局公告) |

### 日志留存

请求记录、任务日志、系统日志、积分获取各自按天写文件，各设开关、保留天数和容量上限；用量统计只设保留天数。面板「配置 → 日志留存」里改，**保存即生效**：当场按新规则清理一次，之后每分钟左右再查一次。

- 保留天数 `0` = 永久保留，按天的文件仍受容量上限约束；负数回落默认值。
- 超过容量上限先删最旧的文件；正在写的那份不删。
- 关掉某类留存后不再写新文件，已有的文件照样按保留天数到期删除；任务、系统日志关掉后，运行日志页的「历史」仍查得到关闭前留下的。
- 配置页每类卡片下面显示现有的文件数、大小和最早日期，可以一键清空（要再确认一次）。

| 字段 | 默认 | 说明 |
|---|---|---|
| `logging.request_archive_enabled` | `true` | 请求元数据按天归档为 `request-logs/requests-<日期>.jsonl`。只记模型、账号、耗时、token 等元数据，失败的请求另记失败原因（回给客户端的错误消息，最多 200 字），**不记提示词、响应正文和 Authorization**。关掉后请求记录页只有内存里的最近 100 条 |
| `logging.request_retention_days` | `7` | 请求记录保留天数，`0` = 永久保留 |
| `logging.request_archive_max_mb` | `100` | 请求记录的容量上限（MiB） |
| `logging.request_client_info` | `true` | 是否记录调用来源（客户端 IP 与 User-Agent）。IP 属于个人信息，共享部署可关 |
| `logging.task_log_enabled` | `true` | 运行日志「任务」频道（签到、保活、旅行、成长任务等）按天写进 `runtime-logs/task-<日期>.jsonl` |
| `logging.task_log_retention_days` | `30` | 任务日志保留天数，`0` = 永久保留 |
| `logging.task_log_max_mb` | `20` | 任务日志的容量上限（MiB） |
| `logging.system_log_enabled` | `true` | 运行日志「系统」频道（选号、冷却、熔断、配置改动等）按天写进 `runtime-logs/system-<日期>.jsonl` |
| `logging.system_log_retention_days` | `30` | 系统日志保留天数，`0` = 永久保留 |
| `logging.system_log_max_mb` | `50` | 系统日志的容量上限（MiB） |
| `logging.usage_retention_days` | `0` | 用量统计（`usage.json` 里按小时、按天的用量明细）保留天数，`0` = 永久保留。超期的明细删掉后，用量页能查到的最早时间随之后移；客户端密钥的每天、总量限额另有计数，不受影响 |
| `logging.credit_log_enabled` | `true` | 签到、成长任务领奖、积分补偿、猫猫旅行、新手礼包、连登兑换领到的积分逐笔写进 `credit-logs/credit-<日期>.jsonl`（时间、账号、来源、任务码或档位、积分数），面板「积分获取」页查的就是它。定时任务、面板操作、任务队列领到的都记；命令行工具（`cmd/signin` 等）领到的不记 |
| `logging.credit_log_retention_days` | `0` | 积分获取保留天数，`0` = 永久保留（一个号一天也就几笔） |
| `logging.credit_log_max_mb` | `20` | 积分获取的容量上限（MiB） |

目录都在状态文件（`state_file`）旁边，Docker 部署就是 `data/` 下面。

### 冷却

| 字段 | 默认 | 说明 |
|---|---|---|
| `cooldown.soft_rate` | `600s` | 软限流（429 或限流文案）的冷却基数；同一账号连续触发按 2 倍指数退避 |
| `cooldown.soft_rate_max` | `2h` | 软冷却退避上限（无上游重置时间的退避；带重置时间的模型限流不封顶） |

### 定时任务

时刻按进程所在时区（容器里由 `TZ` 决定）整点触发。各任务的具体行为见[定时任务与积分任务](tasks.md)。

| 字段 | 默认 | 说明 |
|---|---|---|
| `schedule.checkin_hours` | `[9, 21]` | 签到 + 余额查询，顺带跑连登兑换与抽奖 |
| `schedule.checkin_spread` | `false` | 分散签到（热生效）：至少设置两个不同的签到时点时，把 WorkBuddy 个人号随机均分到当天剩余时点。国内版个人号签到后随即跑连登管家（含补偿）。最后一个时点查企业号额度并执行 Trae 国内版签到。手动签到不受影响，见[签到与连登管家](tasks.md#签到与连登管家) |
| `schedule.growth_hours` | `[1]` | 成长任务队列：扫描全部账号并执行待办 |
| `schedule.travel_hours` | `[9, 21]` | 猫猫旅行：领养 / 派出 / 领奖 |
| `schedule.activity_hours` | `[10]` | 对话活跃上报（点亮连登、解锁领养） |
| `schedule.keepalive_hours` | `[22]` | 刷新 token 保活 |
| `schedule.keepalive_renew_before` | `168h` | 定时保活提前续期窗口（默认 7 天）：定时保活仅刷新距过期不足此时长或无到期时间的账号，避免对 30 天令牌每天无条件轮换；`"0"` = 每次定时保活均全量强制刷新。面板手动「全部保活」不受此窗口限制 |
| `schedule.keepalive_account_delay` | `0` | Token 保活专用账号间大间隔（热生效）：`"0"` 沿用 `schedule.task_account_delay`；大号池可单独设为 `"3m"` / `"5m"`，在账号间按该基础间隔 + `task_account_jitter` 错开续期避免多号同秒轮换 RT，且脱离整点槽位异步执行不阻塞其他定时任务（同一时刻仅允许一轮保活运行） |
| `schedule.blackcat_hours` | `[23]` | 夜猫子任务补足 |
| `schedule.<任务>_enabled` | `true` | 每类任务各自的开关：`checkin` / `growth` / `travel` / `activity` / `keepalive` / `blackcat` |
| `schedule.checkin_on_add` | `false` | 面板添加或导入账号完成后是否立即触发一次每日签到（热生效）。默认关闭，交由定时签到错峰执行；手动单号签到、余额查询与国际版注册/试用激活不受影响 |
| `schedule.balance_refresh_enabled` | `true` | 后台周期刷新全部账号余额 |
| `schedule.balance_refresh_minutes` | `5` | 余额刷新间隔（分钟） |
| `schedule.liveness_enabled` | `true` | 定时测活：给整个号在限流冷却、熔断中的号发一条最短的真实对话，测通就提前恢复（见[测活](panel.md#测活)） |
| `schedule.liveness_minutes` | `30` | 定时测活间隔（分钟） |
| `schedule.session_heartbeat_enabled` | `true` | 桌面端会话上报与心跳（热生效）：登录或重登后发送一次 `sessions/report`，随后按周期发送 `sessions/heartbeat` 对齐官方 5.13.x 在线会话；不轮换 `refreshToken`，也不能单独替代外部 `X-Device-Token` |
| `schedule.session_heartbeat_minutes` | `30` | 桌面端会话心跳间隔（分钟，热生效）；上游返回 `next_heartbeat_seconds` 时按服务端建议夹逼在 10 秒–60 分钟内 |
| `schedule.task_slot_jitter` | `5m` | 任务启动随机延迟上限（上限 `55m`，`"0"` = 准点固定）：整点任务到点后在 `[0, task_slot_jitter]` 随机延迟启动；后台余额刷新与定时测活每轮也附加不超过自身间隔的随机抖动 |
| `schedule.task_kind_stagger` | `10s` | 同整点槽位命中多类任务（如 09:00 签到与旅行）时按序错开的基础间隔（`"0"` = 不错峰） |
| `schedule.task_account_delay` | `2s` | 后台任务逐号执行的基础间隔（覆盖签到、连登管家、保活、旅行、活跃上报、夜猫子、后台余额与定时测活；`"0"` = 不停顿） |
| `schedule.task_account_jitter` | `3s` | 账号间随机附加间隔上限（`"0"` = 固定间隔），实际每号等待 `[task_account_delay, task_account_delay + task_account_jitter]`，默认 2s–5s 随机 |
| `schedule.include_disabled_in_tasks` | `false` | 让签到、活跃上报、保活、余额刷新对**已禁用**账号也执行（禁用账号仍不参与选号） |

注意：`*_hours` 写空数组或 `null` 表示「未配置，用默认值」，**不是关闭**；关闭请用对应的 `*_enabled: false`。关闭时小时配置原样保留，改回 `true` 即恢复。小时必须是 0–23，非法值启动即报错。

### 国际版

| 字段 | 默认 | 说明 |
|---|---|---|
| `global.enabled` | `true` | 国际版路由开关。设 `false` 后即使凭证标了国际版也不按国际版路由 |
| `global.chat_base` / `global.billing_base` | 空 | 国际版上游地址覆盖；空 = 内置默认 `https://www.workbuddy.ai` |

### 上游

| 字段 | 默认 | 说明 |
|---|---|---|
| `upstream.timeout_seconds` | `120` | 短请求总时长上限，见[上游超时](#上游超时) |
| `upstream.header_timeout_seconds` | 同 `timeout_seconds` | 聊天请求等到首字节的上限 |
| `upstream.idle_timeout_seconds` | `300` | 聊天流中途无数据的上限 |
| `upstream.user_agent` | 空 | 出站 User-Agent 整体覆盖（任务中心的桌面端上报、外观设置、专家列表除外）。空 = 按请求的来源取官方的 UA：对话、模型目录由桌面端内置的 CLI 发，形如 `WorkBuddy/<client_version> <应用名>/<client_version> CLI/<cli_version>`；联网搜索也由内置 CLI 发，但不经它的请求框架，是 `CLI/<client_version>`；登录、刷新令牌、上报由桌面端后台服务发，两段都是应用名：`<应用名>/<client_version> <应用名>/<client_version> CLI/<cli_version>`；积分、签到由后台服务另用 axios 发，是 `axios/1.16.1`；成长中心、积分补偿、新手礼包、试用只在官网网页上调，用 Mac 上 Chrome 的 UA。应用名国内版是 `WorkBuddy`，国际版是 `workbuddy-ai` |
| `upstream.client_version` | 空（国内版 `5.13.2`，国际版 `5.13.4`） | UA、`X-IDE-Version` 与 `X-Client-Version` 里的桌面端版本；填了就两个域都用这个值 |
| `upstream.cli_version` | 空（两域均为 `2.185.0`） | UA 里 `CLI/` 段与 `extra_vars.harnessMetadata.harnessVersion` 的版本，是各域桌面端内置 CLI 的版本；填了就两个域都用这个值。联网搜索的 UA 例外：官方在那里写的是桌面端版本（`client_version`） |
| `upstream.client_name` | 空（= `WorkBuddy`） | 对话请求的归属头。空或 `WorkBuddy` 时按官方桌面端发送 `X-Agent-Purpose`、`X-IDE-Name`、`X-IDE-Type`、`X-IDE-Version`，并对第一方桌面请求发送 `X-Client-Version`、`X-Client-Platform`、`X-Client-Product`；配 `SaaS` 是旧行为，不发这几组头（联网搜索同样不带 `X-IDE-*` 与 `X-Client-*`），积分、签到这类请求不带 UA。`X-Product` 不受这项影响，带它的请求和官方一样固定为 `SaaS` |
| `upstream.device_token` | 空 | 设备令牌头 `X-Device-Token` 的静态全局兜底值；未配置时不发送、绝不构造 `X-Device-Token-Error`。解析按**实时源优先**：按号推送 API（`PUT /panel/api/accounts/{uid}/device_token`）> `upstream.device_token_file`（单文件或按号目录）> 全局推送 API（`PUT /panel/api/device_token`）> 账号文件里的 `device_token` > 本项；目录模式缺号时不跨号回退，详见[外部设备令牌接入](device-token.md)与[安全与合规](security.md) |
| `upstream.device_token_file` | 空 | 外部实时设备令牌路径（5 秒热读缓存，单文件上限 64 KiB，拒绝含控制字符内容）。支持**单文件**（仅作用于国内版，国际版不混发）与**按号目录**两种形态：传入目录路径时按 `<dir>/<uid>.txt`（兼容 `<uid>.json` 与无后缀 `<dir>/<uid>`）逐号严格隔离读取、绝不跨号兜底（仅无 `uid` 的国内版登录/探测读取显式 `default.txt`）；文件内容同时支持纯单行文本与 JSON `{"token":"v3:...","platform":"windows|macos"}`（声明 `platform` 时该账号自动切换对应 OS 画像）；Docker 部署请挂载父目录，详见[外部设备令牌接入](device-token.md) |
| `upstream.device_platform` | `macos` | 全局默认出站设备画像平台：`macos`（默认，Apple Silicon / `darwin` / `arm64`）或 `windows`（Windows x64 / `win32` / `x64`，核对自官方 Windows 5.13.2.46730741 安装包，用于与 Windows / Linux Wine 外部 `X-Device-Token` 供票保持操作系统画像一致）。面板「上游与高级 → 出站请求」保存即生效；当某个账号命中的外部供票显式声明了 `platform` 字段时，按号自动覆盖本项 |
| `upstream.device_token_max_age` | `0` | 外部设备令牌超期硬作废阈值（热生效）：`"0"` 关闭（超 5 分钟仅在面板标记 `stale` 提醒，仍继续发送）；设为大于 `0` 的 Go 时长（如 `"5m"`）后，只要 `v3:` 外层明文签发时刻（`issued_at`）或动态来源更新时间（文件 `mtime` / 推送时刻）超过此值，网关直接硬作废停发 `X-Device-Token`（宁缺毋滥，绝不回落更旧静态缓存） |
| `upstream.passthrough_ip` | `false` | 是否把客户端 IP 透传给上游（`X-Forwarded-For` / `X-Real-IP` / `X-Client-IP`）。官方客户端从不出站发这类头，严格对齐官方请保持默认关闭 |
| `upstream.model_optimization` | `false` | 是否允许上游用对话做模型优化。关闭时每条对话都带 `X-Private-Data: true`（不允许），等于在桌面端手动关掉「模型优化」：国际版 5.9.4 没动过这个开关时也是这样，国内版 5.9.3 起没动过时个人号发 `false`（允许）。打开时个人号发 `false`，企业号（有企业 id，或账号类型是 `ultimate`、`exclusive`）仍发 `true`，和国内版 5.9.3 没动过开关时一样。面板「上游与高级 → 出站请求」可改，保存即生效 |
| `upstream.tls_fingerprint` | `true` | 出站 TLS 是否按各平台采到的官方运行时 ClientHello 复刻（uTLS；WorkBuddy 桌面、Qoder CLI、Trae Code TTNet、Work 网页及 Trae 授权分别隔离，见[采样基准与边界](official-client.md#分平台传输与身份基准)）。默认开；关掉回落 Go 标准库握手。改 config 后重载生效，对新建连接起用；关闭此项不强制把各平台都改为 HTTP/1.1 |

### 提示词与脱敏

| 字段 | 默认 | 说明 |
|---|---|---|
| `prompt.mode` | `passthrough` | `passthrough` 透传客户端的系统提示词；`custom` 用网关自带提示词替换；`append` 在客户端提示词之后追加网关提示词。详见[网关与选号](gateway.md#系统提示词与内容审核) |
| `prompt.file` | 空 | 自定义提示词文件；空 = 内置默认（约 2KB）；路径非空但读不到会**启动报错** |
| `features.sanitize_blacklist_fingerprints` | `true` | 清洗出站请求体里会被上游审核误拦的客户端指纹串 |

### 账号池

| 字段 | 默认 | 说明 |
|---|---|---|
| `pool.max_in_flight` | `3` | 国内版单账号最大在途请求数；`0` = 不限 |
| `pool.max_in_flight_global` | `2` | 国际版单账号在途上限（国际版风控更紧） |
| `pool.max_rpm` | `0` | 国内版单账号每分钟最多接几个请求（按最近 60 秒算），到了就当这个号忙，换号或排队；`0` = 不限，见[网关与选号](gateway.md#选号策略) |
| `pool.max_rpm_global` | `0` | 国际版单账号每分钟请求数上限，只管国际版的号，不回落到 `pool.max_rpm`；`0` = 不限 |
| `pool.max_tpm` | `0` | 国内版 WorkBuddy 单账号最近 60 秒累计 Token 上限（按上游返回的真实 `usage` 事后记账），到了就当这个号忙，换号或排队；`0` = 不限，见[网关与选号](gateway.md#选号策略) |
| `pool.max_tpm_global` | `0` | 国际版 WorkBuddy 单账号最近 60 秒累计 Token 上限，只管国际版的号，不回落到 `pool.max_tpm`；`0` = 不限 |
| `pool.in_flight_wait` | `30s` | 能接请求的号在途都满、每分钟请求数或每分钟 Token 数到上限时，请求最多排队等多久空位，等满才回 503，见[网关与选号](gateway.md#选号策略)。`0` = 不等。Trae／Qoder 的本地账号等位也使用此值，队满与上游排队见[多平台上游](multi-platform.md) |
| `pool.cross_realm` | `off` | 跨域负载均衡：`off` 关闭、`merge` 合池、`cn_first` 国内版优先；老配置的 `true` 读成 `merge`、`false` 读成 `off`，见[网关与选号](gateway.md#跨域负载均衡) |
| `pool.credit_floor` | `0` | 全局积分保底：余额低于该值的账号不再接实测收费的模型；`0` = 关闭。可在面板账号详情或批量操作按单账号单独覆盖（`0` = 显式关闭本号保底、`>0` = 独立保底、清除则跟随全局） |
| `pool.prefer_expiring` | `true` | 有积分快过期的账号选号权重 ×3，优先把快过期的积分用掉 |
| `pool.expiring_soon` | `168h` | 「快过期」的窗口；空或 `0` 关闭 |
| `pool.cost_explore_interval` | `30m` | 免费层垄断时，每个窗口把一个真实请求改道给成本未知的账号，以便学到它的真实成本；`0` = 关闭 |
| `pool.breaker_threshold` | `3` | 连续失败几次触发熔断 |
| `pool.breaker_cooldown` / `pool.breaker_cooldown_max` | `30m` / `6h` | 熔断基础时长与指数退避上限 |
| `pool.degrade_threshold` | `5` | 未知错误连败几次临时出池 |
| `pool.degrade_cooldown` / `pool.degrade_cooldown_max` | `10m` / `2h` | 连败出池时长与上限 |
| `pool.idle_weight_per_hour` / `pool.idle_weight_max` | `0.5` / `5.0` | 闲置补偿：每闲置一小时加的权重与上限 |
| `pool.restriction_wave_threshold` | `2` | 风控波暂停：`restriction_wave_window` 内同一个域有这么多个号被上游 `11140` 风控限制，就暂停该域其余的号，见[网关与选号](gateway.md#错误分类与账号处置)；`0` = 关闭 |
| `pool.restriction_wave_window` / `pool.restriction_wave_pause` | `15m` / `30m` | 风控波的统计窗口与暂停时长；空或非正值回落默认 |

### 模型路由

`model_routes` 是一个有序数组，支持映射到**单个目标**（`"target"`）或**按顺序兜底的候选列表**（`"targets"`）：默认仅当客户端发来的模型名不在上游目录里时，从上往下找第一条 `match` 匹配的规则改用它的目标；为单条规则设置 `"override_catalog": true` 后，即使该模型名已存在于上游目录，也会按该规则锁定到指定渠道或有序候选池（例如同一国际版账号先走限量免费模型、限额后顺延收费 `-sg` 模型，或跨 WorkBuddy / Trae / Qoder 顺序兜底）。

- 只认 `*` 通配，不区分大小写；当 `match` 中**恰好含 1 个 `*`** 时，目标中也允许写至多 1 个 `*`（不能通配渠道前缀），自动带入匹配到的原始大小写子串，用来剥离或重写外部前缀（如 `trae:*` → `["traecode:cn:*", "cn:*"]` 或 `["*"]`）。
- 带 `cn:` / `global:` / `traework:cn:` / `qoder:cn:` 等已注册渠道前缀的请求，仅在规则自身的 `match` 也显式写了已注册前缀时才参与匹配；普通裸名规则绝不劫持客户端明确指定渠道的请求。面板单号与定时测活始终跳过路由。
- 多目标候选池先跳过密钥无权、隐藏/禁用及协议能力不兼容（如带图请求跳过 Trae / Qoder、带工具请求跳过 `traework:cn`）的候选，优先挑选当前有空闲健康账号的候选；首包发出前遇到模型限额、无权限或上游临时故障时自动顺延下一候选（一次请求跨候选总出站尝试最多 6 次；首包已发出、请求超限 `11115` 或超时立即止损）。
- 不含 `*` 通配的精确规则只要有至少一个候选目标对当前调用者可见，就会额外透出到 `GET /v1/models`（附带 `"routed_to"`，可见候选超过 1 个时另附 `"routed_targets"`）。默认没有规则。完整行为见 [API 参考](api.md#模型路由)。

```json
"model_routes": [
  {"match": "claude-*haiku*", "target": "deepseek-v4.1-flash"},
  {"match": "claude-*", "target": "glm-5.2"},
  {
    "match": "deepseek-v4.1-flash",
    "targets": [
      "global:deepseek-v4.1-flash",
      "traecode:cn:deepseek-v4.1-flash",
      "global:deepseek-v4.1-flash-sg"
    ],
    "override_catalog": true
  },
  {"match": "trae:*", "targets": ["traecode:cn:*", "cn:*"]}
]
```

`match` 与目标不能为空，不能含空白字符，单条最多 16 个候选目标；`match` 不含单个 `*` 时目标不能带 `*`，否则启动和面板保存都会报错。一般在面板「模型与档位 → 模型路由」里编辑，保存即生效。

### 对外展示白名单

`models.visible_mode` 与 `models.visible` 控制 `GET /v1/models` 的全局对外展示范围，**只影响列表展示，不拦截点名调用或模型路由转发**，热生效：

- `models.visible_mode`：`all`（默认，全量展示）或 `whitelist`（仅展示命中 `models.visible` 的条目）；
- `models.visible`：白名单模式下的模型或 `*` 通配模式列表（不区分大小写，匹配最终对外 ID，支持精确路由别名、跨域裸名与带渠道前缀的完整 ID）；在跨域裸名与精确路由别名生成之后过滤，并与客户端密钥的模型白名单取交集；`whitelist` 模式下为空列表时 `/v1/models` 返回空数组 `[]`。完整行为见 [API 参考](api.md#对外展示白名单)。

### 隐藏模型与渠道级禁用

`models.hidden` 可使用 `traecode:cn:模型名` 等完整新平台名称，裸名仍只作用于 WorkBuddy。`models.hidden` 是不对外的模型名单：`/v1/models` 不列，点名调用回 400 + `model_unavailable`。带 `cn:` / `global:` 前缀的只藏那个域，不带前缀的两个域都藏；精确匹配、区分大小写，不认通配。按经模型路由改写后实际发给上游的模型判，和客户端密钥的模型白名单叠加。默认为空。完整行为见 [API 参考](api.md#隐藏模型与渠道级禁用)。

`models.blocked` 是**按渠道禁用**的模型名单：每项必须带已注册的渠道前缀（`cn:`、`global:`、`traework:cn:`、`traecode:cn:`、`qoder:cn:`、`qoder:global:`、`raccoon:cn:`），支持 `*` 通配且不区分大小写。命中的渠道模型从 `/v1/models` 过滤，点名该渠道调用回 400 + `model_unavailable`；WorkBuddy 开启跨域合池时，只禁用其中一个域的模型后裸名请求会自动走未禁用的另一域。默认为空，在面板「模型与档位 → 渠道级禁用的模型」里编辑即刻生效。

```json
"models": {
  "visible_mode": "all",
  "visible": ["claude-sonnet-4-6", "cn:deepseek-*"],
  "hidden": ["glm-4.7", "global:gpt-5.5"],
  "blocked": ["global:deepseek-*", "traework:cn:claude-*"]
}
```

一般在面板「模型与档位」页编辑，加一项、删一项都立即生效。

### 限流时用积分（`models.paid_on_rate_limit`）

`models.paid_on_rate_limit`（默认 `false`，热生效）开启后：请求某个 WorkBuddy 模型撞到**模型级限流**（`6000`–`6008`、`14024`）时，网关在同一请求内自动把模型名加 `-paid` 后缀再试一次（如 `cn:deepseek-v4.1-flash` → `cn:deepseek-v4.1-flash-paid`，`global:` 前缀原样保留），消耗账号积分继续使用该模型；国内版与国际版同一规则。依据是 issue #60 记录的官方客户端「消耗积分继续使用该模型」提示；官方客户端是否把模型名加 `-paid` 后缀未确认，网关按此假设实现。只有模型级限流会触发（上下文超限、内容拦截等不会）；已带 `-paid` 的模型名不会二次追加；与原模型一样受 `models.hidden`、`models.blocked` 与客户端密钥白名单约束（按 `-paid` 名判，白名单可用 `deepseek-v4.1-flash*` 覆盖）。与模型路由候选池同一止损边界：首包已发出（含流式 error 帧）后不重放。在面板「模型与档位 → 限流时用积分（-paid）」开关切换。

### 会话粘性与 Redis

| 字段 | 默认 | 说明 |
|---|---|---|
| `session_sticky.enabled` | `true` | 同一会话尽量固定用同一个账号 |
| `session_sticky.ttl` | `30m` | 会话绑定有效期，每次使用滚动续期。过期后再来的请求先回到这段对话用过的号，见[会话粘性](gateway.md#会话粘性) |
| `session_sticky.gc_interval` | `5m` | 过期绑定清理周期 |
| `session_sticky.max_per_account` | `0` | 单账号同时允许绑定的未过期活跃粘性会话数默认上限（热生效）；`0` = 不限制。老会话 TTL 过期前不再向满额账号分配新会话，既有绑定续用不受影响；可在面板账号详情或批量操作按单账号单独覆盖，见[会话粘性](gateway.md#会话粘性) |
| `upstash.url` / `upstash.token` | 空 | Upstash Redis（或任意 `rediss://` 地址）。空 = 不镜像，功能不受影响；配置后池状态、会话绑定与会话记录异步镜像到 Redis |

## 上游超时

三个超时各管一段：

| 字段 | 作用对象 | 默认 | 行为 |
|---|---|---|---|
| `timeout_seconds` | 短请求：token 刷新、签到、余额、模型列表 | `120` | 总时长硬上限，到期报错并按规则换号或熔断 |
| `header_timeout_seconds` | 聊天请求的**首字节前** | `120` | 超时即换号重发；国内版照官方先在备用入口重发一次（也按这个超时），仍超时再换号 |
| `idle_timeout_seconds` | 聊天流**中途**无数据 | `300` | 只要还在吐数据就不掐；静默超时才断流。断流时客户端还在的：已写出响应字节的流式在流尾补 `finish_reason: "length"`（若上游此前尚未发出 `finish_reason` 或 `error` 帧）与 `[DONE]`，尚未写出任何字节的流式及非流式回 `503 upstream_timeout`（见[流式输出](gateway.md#流式输出)） |

聊天流（流式和非流式都一样）**没有总时长上限**，长思考、长输出不会被掐断。

## 环境变量

加载顺序：配置文件 → `WB2A_*` 环境变量（变量非空才覆盖）。

| 变量 | 对应字段 |
|---|---|
| `WB2A_LISTEN` | `listen` |
| `WB2A_API_KEY` | `api_key` |
| `WB2A_AUTH_DIR` | `auth_dir` |
| `WB2A_STATE_FILE` | `state_file` |
| `WB2A_DNS` | `dns_servers`（逗号分隔，如 `223.5.5.5,119.29.29.29`） |
| `WB2A_DEBUG` | `debug`（布尔，`1` 开 / `0` 关） |
| `WB2A_UPSTREAM_GZIP` | 只能用环境变量设置（默认开；设为 `0`/`false`/`off`/`no` 关闭）：出站对话请求体 gzip（`Content-Encoding: gzip`，对齐官方 5.13.2 / 5.13.4 内置 CLI 的 `RequestBodyGzip`，两域官方入口非空 POST 均启用、无最小字节阈值；跳过自定义中转与 `client_name="SaaS"` 旧行为，压缩出错或上游以 `415` / `400(11101)` 拒收时自动回退明文重试一次；2026-12-28 线上真实账号实测两域小包与 ~10 KB 正文均直接接受、零回退） |
| `WB2A_SOFT_RATE` / `WB2A_SOFT_RATE_MAX` | `cooldown.soft_rate` / `cooldown.soft_rate_max` |
| `WB2A_TIMEOUT_SECONDS` | `upstream.timeout_seconds` |
| `WB2A_HEADER_TIMEOUT_SECONDS` | `upstream.header_timeout_seconds` |
| `WB2A_IDLE_TIMEOUT_SECONDS` | `upstream.idle_timeout_seconds` |
| `WB2A_USER_AGENT` | `upstream.user_agent` |
| `WB2A_CLIENT_VERSION` / `WB2A_CLI_VERSION` | `upstream.client_version` / `upstream.cli_version` |
| `WB2A_CLIENT_NAME` | `upstream.client_name` |
| `WB2A_DEVICE_TOKEN` / `WB2A_DEVICE_TOKEN_FILE` / `WB2A_DEVICE_PLATFORM` / `WB2A_DEVICE_TOKEN_MAX_AGE` | `upstream.device_token` / `upstream.device_token_file` / `upstream.device_platform` / `upstream.device_token_max_age` |
| `CODEBUDDY_LOGIN_DEVICE_TOKEN` / `CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE` | 登录专用环境变量（可选，64 KiB 上限）：仅用于覆盖 OAuth 登录全链路（`/v2/plugin/auth/state`、`/v2/plugin/auth/token`、取账号）的 `X-Device-Token` 并随登录凭证写入 `device_token`；未设时自动复用 `upstream.device_token_file` / 面板推送 / `upstream.device_token` |
| `WB2A_PASSTHROUGH_IP` | `upstream.passthrough_ip`（布尔） |
| `WB2A_MODEL_OPTIMIZATION` | `upstream.model_optimization`（布尔） |
| `WB2A_TLS_FINGERPRINT` | `upstream.tls_fingerprint`（布尔） |
| `WB2A_SESSION_MAX_PER_ACCOUNT` | `session_sticky.max_per_account`（非负整数，`0` = 不限） |
| `WB2A_SANITIZE_FINGERPRINTS` | `features.sanitize_blacklist_fingerprints`（布尔） |
| `WB2A_PROMPT_MODE` / `WB2A_PROMPT_FILE` | `prompt.mode` / `prompt.file` |
| `WB2A_PREFER_EXPIRING` / `WB2A_EXPIRING_SOON` | `pool.prefer_expiring`（布尔） / `pool.expiring_soon` |
| `WB2A_SHUTDOWN_TIMEOUT` | 只能用环境变量设置：停机时等在途请求的上限，默认 `5s`，见[部署与运维](deployment.md#升级备份与停机) |

### 出站代理

发给官方的请求（对话、积分、任务、登录等）照官方客户端读代理环境变量，这几个变量没有对应的配置字段，改了要重启。要让每个号走自己的代理，用面板「代理」页的代理池，见[按号代理与代理池](proxy.md)；用了代理池以后，这里的代理是**默认线路**：没绑代理的号、不带号的请求（官方静态站点、`models.dev`）走它。

| 变量 | 说明 |
|---|---|
| `HTTPS_PROXY`、`https_proxy`、`HTTP_PROXY`、`http_proxy`、`ALL_PROXY`、`all_proxy` | 代理地址，按这个顺序取第一个非空的。支持 `http://`、`https://`、`socks5://`、`socks5h://`，没写协议按 `http://`；其中 `socks5://` 对齐 `curl` 由网关本地解析域名（IPv4 优先），`socks5h://` 交给代理解析。要认证的把用户名密码写进地址，如 `http://user:pass@127.0.0.1:7890` |
| `NO_PROXY`、`no_proxy` | 不走代理的域名，逗号分隔：`*` 全部直连，`example.com` 连同子域，`.example.com` 只管子域 |

- 隧道里照样伪装官方客户端的 TLS 指纹（`upstream.tls_fingerprint`），走不走代理上游看到的握手都一样。
- 本机地址（`localhost`、`127.0.0.1`、`::1`）总是直连。代理连不上时请求报错，不会退回直连。
- 照官方，国内版主入口出错、改用 HTTPDNS 地址或备用 IP 重发的那几次请求直连，HTTPDNS 查询本身也直连，这些请求用的是服务器自己的 IP；拉模型目录走代理时不试备用 IP。绑了代理池里代理的号不一样：重发也经号的代理连到那个 IP。依据见[对齐文档](official-client.md#出站代理)。
- 启动日志会写一行用的是哪个代理；设了但用不了（协议不认、地址写错）时写一行 WARN 并直连。
- 面板的版本检查、一键更新和官方公告另走 Go 标准库的代理处理，同样认 `HTTPS_PROXY`、`NO_PROXY`。

## 热生效与写回规则

- **立即生效**：`api_key`、`cooldown.soft_rate`、`features.*`、`logging.*`、`panel.*`、`pool.*`、`schedule.*`、`session_sticky.max_per_account`、`model_routes`、`models.hidden`、`models.blocked`、`models.visible*`、`models.paid_on_rate_limit`。
- **需要重启**：`listen`、`auth_dir`、`state_file`、`dns_servers`、`server.read_timeout`、`upstream.*`（部分支持热生效见面板标识）、`prompt.*`、`upstash.*`、`session_sticky.enabled`、`session_sticky.ttl`、`session_sticky.gc_interval`。面板在保存后会提示具体是哪几项。
- 代理池（代理、池和设置）不在 `config.json` 里，存在状态文件同目录的 `proxies.json`，在面板「代理」页改，保存即生效，见[按号代理与代理池](proxy.md#存放备份与日志)。
- 面板写回配置时做**深合并 + 原子替换**：只更新表单里出现的键，你手写的其他键（包括程序不认识的键）原样保留。
- 时长字段使用 Go 的写法，如 `600s`、`30m`、`2h`、`168h`。
