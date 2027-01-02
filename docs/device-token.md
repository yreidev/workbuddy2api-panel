# 外部设备令牌接入（`X-Device-Token`）

本文说明如何通过网关提供的中立外部接口，为 WorkBuddy 第一方出站请求按需注入 `X-Device-Token` 请求头，覆盖接入方式选型、配置与接口规范、Docker 挂载注意点、解析优先级与排查方法。

> [!IMPORTANT]
> **项目边界与使用前提**
> - 本网关本体**不内置、不下载、不分发**任何第三方运行时或闭源安全组件，也**不会伪造**假的 `X-Device-Token` 或 `X-Device-Token-Error`。
> - 未配置外部令牌时，网关默认优雅省略该请求头，不影响正常启动与基础功能。
> - 本文仅说明本网关自身的外部配置与接口契约。请仅在**个人自用、本人合法授权账号**环境下使用，切勿将令牌用于共享、转售或批量滥用，也不要在日志、截图或公开 Issue 中粘贴令牌原文。

---

## 一、先判断是否需要配置

| 使用场景 | 是否建议配置 | 说明 |
|---|---|---|
| 仅使用国际版（Global） | 通常不需要 | 国际版当前通常不依赖该头即可正常调用 |
| 国内版（CN）目前调用稳定 | 不需要 | 保持留空即可，网关不会发送该头 |
| 国内版个人自用账号出现登录后短时间 `401` / 刷新 `12153`，希望与本人桌面端请求头对齐 | 可按需配置 | 配合外部动态更新（热读文件或面板推送）让登录、刷新与对话链路保持一致 |

---

## 二、令牌的来源边界与格式特征

- **来源说明（点到为止）**：`X-Device-Token` 是官方 WorkBuddy 桌面端在向第一方服务发请求时携带的设备请求头。在个人自用排障或协议对齐场景下，用户可通过常见的本机 HTTPS 调试工具（如 Charles、Proxyman、Fiddler、mitmproxy 等）观测**本人设备上正常运行的官方桌面端**发往 `www.workbuddy.cn` 的请求头，确认该字段的形态与刷新周期，再按需通过下文标准接口交给网关使用。
- **社区对接讨论入口**：不同系统环境下关于外部供票对接与排障的社区讨论可参考 [#38](https://github.com/yreidev/workbuddy2api-panel/issues/38)。第三方社区脚本与本仓库无隶属关系，运行环境、账号安全与合规风险请自行评估；本主仓文档仅维护本网关自身的中立接口契约与配置说明。
- **格式与长度要求**：
  - 必须为**单行 ASCII 可见文本**，首尾空白会被自动裁剪；
  - **拒绝包含换行或任意 ASCII 控制字符**（防止请求头注入）；
  - 完整令牌长度可能超过 1 KiB（部分桌面端含完整特征块时可达数十 KiB），本网关全部入口（文件、目录、HTTP 推送、环境变量）统一支持最高 **64 KiB（65536 字节）** 上限。
- **时效与一致性**：
  - 该令牌具有时效性，静态手填一次往往只能短期生效；长期使用时建议通过**外部热读文件 / 按号目录**或**面板鉴权推送 API** 定期刷新；
  - 如需在外部供票断更时「宁缺毋滥」避免继续携带陈旧死票，可开启热生效配置 `upstream.device_token_max_age`（或环境变量 `WB2A_DEVICE_TOKEN_MAX_AGE`，如 `"5m"`；默认 `"0"` 关闭）：开启后只要 `v3:` 明文签发时刻（`issued_at`）或动态来源更新时间超期，网关即自动硬作废停发该头（且绝不回落到更旧的账号文件缓存），面板状态同步标记 `expired: true`（`已超期停发`）；
  - 网关在 **OAuth 登录（`/v2/plugin/auth/state`、`/v2/plugin/auth/token`、取账号）、令牌刷新、对话、联网搜索、积分与签到、模型目录、容量排队** 等全部第一方桌面端通道共用同一套解析来源，确保同一会话从登录签发到后续调用都能一致携带；
  - 多账号场景下，若希望不同账号彼此隔离，请优先使用下文的**按号推送 API** 或**按号目录模式**，避免大量账号共用同一设备标识。

---

## 三、四种接入方式对比与详细配置

| 方式 | 适用场景 | 免重启热生效 | 按号隔离 | 是否落盘 | 推荐度 |
|---|---|:---:|:---:|:---:|:---:|
| **1. 面板鉴权推送 API** | 跨机器 / 无共享卷 / 容器部署，外部任务经 HTTP 定时推送 | 是（即时） | 支持（全局或按 UID） | 否（仅驻留内存） | 推荐 |
| **2. 按号目录热读** | 同机或共享卷部署，多账号各自维护独立令牌文件 | 是（5 秒内） | 严格隔离（缺号不回退） | 外部文件只读挂载 | 推荐（多号） |
| **3. 单文件热读** | 同机单号或简单部署，外部定时原子更新单个文本文件 | 是（5 秒内） | 全局共享 | 外部文件只读挂载 | 常用 |
| **4. 静态配置 / 环境变量** | 临时验证，或命令行 `./login.sh` 登录阶段临时指定 | 配置热改 / 环境变量需重启 | 仅账号文件 `device_token` | 是 | 仅作兜底 |

---

### 方式 1：面板鉴权推送 API（推荐）

推送的令牌**仅驻留网关进程内存、绝不写入磁盘**，也不受文件系统挂载或跨主机限制；删除账号时网关会自动清理该账号对应的内存推送令牌。

- **鉴权方式**：与全部管理面板接口一致，使用网关管理员密钥（`api_key`）通过请求头 `Authorization: Bearer <api_key>` 鉴权（客户端密钥无权调用）。
- **请求限制**：单次请求体上限 128 KiB；`token` 最长 64 KiB（65536 字节）且不得含控制字符；`ttl_seconds` 可选，范围 `0`～`86400`（24 小时），省略或为 `0` 表示不设硬过期（超过 5 分钟未更新或 `v3:` 令牌签发已超 5 分钟时在状态接口标记 `stale: true`）；`platform` 可选（`"windows"` 或 `"macos"`，兼容 `win`/`win32` 与 `mac`/`darwin`），也可改由可选请求头 `X-Device-Platform` 声明（JSON 字段优先于请求头），并支持附带**可选实机设备画像覆盖字段**（详见下文[实机设备画像覆盖](#四可选同步本机实机设备画像与真实-x-device-token-对齐)）；按号推送最多同时保留 `2048` 个 UID。

#### 1) 推送全局令牌

```bash
curl -fsS -X PUT "http://127.0.0.1:7863/panel/api/device_token" \
  -H "Authorization: Bearer <你的api_key>" \
  -H "Content-Type: application/json" \
  -d '{"token":"<你的外部设备令牌>","ttl_seconds":600,"platform":"windows"}'
```

#### 2) 按账号 UID 隔离推送

UID 仅允许 1～128 位 ASCII 字母、数字、下划线或连字符（与凭证文件 `workbuddy-<uid>.json` 中的 `uid` 一致）：

```bash
curl -fsS -X PUT "http://127.0.0.1:7863/panel/api/accounts/<uid>/device_token" \
  -H "Authorization: Bearer <你的api_key>" \
  -H "Content-Type: application/json" \
  -d '{"token":"<该账号对应的外部设备令牌>","ttl_seconds":600,"platform":"windows"}'
```

> [!NOTE]
> 一旦启用了**按号推送**且未配置全局推送，没有对应按号令牌的其他账号**不会回退到 `upstream.device_token` 静态全局配置**，避免不同账号意外串用同一令牌。

#### 3) 查询脱敏状态与手动刷新

状态接口**绝不返回令牌完整正文**，仅返回脱敏前缀、字节长度、来源模式、平台画像与陈旧标记；对标准 `v3:` 令牌，网关还会零解密读取外层未加密前 9 字节，在在线态（`0x00`）提取真实签发时刻 `issued_at`（用于识别重拷旧文件或重复推送旧票导致的真实陈旧），并在离线降级态（`0x01`）标记 `downgraded: true` 提醒供票端排查网络：

```bash
# 查看脱敏健康状态
curl -fsS "http://127.0.0.1:7863/panel/api/device_token" \
  -H "Authorization: Bearer <你的api_key>"

# 立即清空文件缓存并淘汰已过期的内存推送项
curl -fsS -X POST "http://127.0.0.1:7863/panel/api/device_token/refresh" \
  -H "Authorization: Bearer <你的api_key>"
```

典型返回示例：

```json
{
  "mode": "push_per_account",
  "source": "push",
  "ready": true,
  "stale": false,
  "token_prefix": "v3:a1b2…9z",
  "token_len": 1064,
  "platform": "windows",
  "effective_platform": "windows",
  "device_profile_overridden": true,
  "device_id_prefix": "11223344…",
  "device_name": "DESKTOP-WORK01",
  "platform_version": "windows/11",
  "arch": "x64",
  "issued_at": "2026-12-27T00:59:58Z",
  "updated_at": "2026-12-27T01:00:00Z",
  "expires_at": "2026-12-27T01:10:00Z",
  "active_accounts": 1
}
```

#### 4) 清除已推送的令牌

```bash
# 仅清除全局推送令牌
curl -fsS -X DELETE "http://127.0.0.1:7863/panel/api/device_token" \
  -H "Authorization: Bearer <你的api_key>"

# 一并清空全局与全部按号推送令牌
curl -fsS -X DELETE "http://127.0.0.1:7863/panel/api/device_token?all=1" \
  -H "Authorization: Bearer <你的api_key>"

# 仅清除单个账号的推送令牌
curl -fsS -X DELETE "http://127.0.0.1:7863/panel/api/accounts/<uid>/device_token" \
  -H "Authorization: Bearer <你的api_key>"
```

---

### 方式 2：按号目录热读（多账号严格隔离）

将 `upstream.device_token_file`（或环境变量 `WB2A_DEVICE_TOKEN_FILE`）配置为一个**已存在的目录路径**，网关自动切换为按号目录模式（每路径 5 秒热读缓存）：

```json
{
  "upstream": {
    "device_token_file": "/app/device-tokens"
  }
}
```

#### 目录结构与读取约定

```text
/app/device-tokens/
├── <uid-1>.txt      # 仅供账号 uid-1 使用（兼容无后缀 <uid-1>）
├── <uid-2>.txt      # 仅供账号 uid-2 使用
└── default.txt      # 可选：仅用于 OAuth 发起登录等尚未确定 uid 的只读/登录阶段
```

- **严格隔离**：对已知 `uid` 的账号，网关只查找 `<dir>/<uid>.txt`（兼容 `<dir>/<uid>.json` 与无后缀 `<dir>/<uid>`）；文件不存在、为空或格式非法时**直接返回空（不发送 `X-Device-Token`）**，**绝不回退**到 `default.txt`、其他账号文件、全局推送或静态配置。
- **支持纯文本与 JSON 两种内容格式**：既可直接写入单行 `v3:...` 原文，也可写入 JSON 对象 `{"token":"v3:...","platform":"windows","device_id":"...","device_name":"...","platform_version":"windows/11"}`（同时兼容嵌套 `"device": {...}`，全部实机画像字段均可选）。
- **文件过滤**：目录统计与校验自动忽略隐藏文件（以 `.` 开头）、子目录、`.tmp` 临时文件与非标准文件名。
- **原子更新写法**：外部写入文件时请始终「先写同目录临时文件 → 再 `mv` 原子替换」，避免网关在 5 秒热读窗口恰好读到半截内容：

```bash
printf '%s\n' "$TOKEN" > "/host/device-tokens/${UID_NAME}.txt.tmp"
chmod 600 "/host/device-tokens/${UID_NAME}.txt.tmp"
mv -f "/host/device-tokens/${UID_NAME}.txt.tmp" "/host/device-tokens/${UID_NAME}.txt"
```

---

### 方式 3：单文件热读（适合轻量单号或 Docker 挂载）

将 `upstream.device_token_file`（或环境变量 `WB2A_DEVICE_TOKEN_FILE`）指向一个普通纯文本文件：

```json
{
  "upstream": {
    "device_token_file": "/app/device-tokens/device_token.txt"
  }
}
```

> [!WARNING]
> **Docker / NAS 部署避坑：请挂载目录，不要挂载单文件**
>
> 在 Linux / Docker 中，如果把宿主机上的单文件直接 bind mount 进容器（例如 `-v /host/device_token.txt:/app/device_token.txt:ro`），当宿主机通过 `mv` 原子替换文件时，宿主机文件名会指向新的 inode，而容器内挂载点仍锁定在旧 inode 上，导致网关**永远读不到新令牌**。
>
> **正确做法**：始终以只读方式挂载**父目录**，配置路径指向目录内的文件：

```yaml
services:
  wb2api:
    image: ghcr.io/yreidev/workbuddy2api-panel:latest
    environment:
      WB2A_DEVICE_TOKEN_FILE: /app/device-tokens/device_token.txt
    volumes:
      - ./data:/app/data
      - ./auths:/app/auths
      - ./device-tokens:/app/device-tokens:ro
```

---

### 方式 4：静态配置、账号文件与登录专用环境变量

- **静态全局兜底**：`config.json` 中的 `upstream.device_token` 或环境变量 `WB2A_DEVICE_TOKEN`（仅当无动态实时源时兜底）。
- **账号级静态字段**：`auths/workbuddy-<uid>.json` 顶层的 `"device_token"` 字段。
  - 通过面板登录或 `./login.sh` 成功添加账号时，如果当时存在有效外部令牌，网关会将其一并写入该账号的 `device_token` 作为离线兜底；
  - 已有账号重新登录且当前未配置外部实时源时，网关会保留账号原有的 `device_token`，不会误清空。
- **OAuth 登录专用环境变量（可选，适用于面板登录与 `./login.sh` / `cmd/login`）**：
  - `CODEBUDDY_LOGIN_DEVICE_TOKEN`：直接传入登录阶段使用的设备令牌（64 KiB 上限，优先于文件）；
  - `CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE`：指向登录阶段使用的设备令牌文件路径（64 KiB 上限）；
  - 两者均未设置时，面板登录自动复用 `upstream.device_token_file`（新号发起读取单文件或目录的 `default.txt`；原账号「重新登录」直接按目标账号 `uid` 命中按号推送或 `<dir>/<uid>.txt` 并在 `auth/state`、`auth/token`、取账号全三步透传与跟随 `platform` 画像）、全局推送或 `upstream.device_token`，无需重复配置第二份文件。

```bash
# 命令行登录临时指定外部设备令牌文件示例
CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE=/path/to/device_token.txt ./login.sh
```

---

## 四、可选：同步本机实机设备画像（与真实 `X-Device-Token` 对齐）

当外部供票来自真实电脑时，`X-Device-Token` 载荷内部会携带该实机的系统与硬件特征。若只推送 `token`，网关的 `X-Device-Id` / `X-Channel-Device-Id` / `X-Device-Name` / `X-Client-Platform-Version`、`X-Stainless-OS/Arch` 以及 `/v2/report` 硬件遥测仍会使用模拟派生值。

本网关在**面板推送 API**（`PUT /panel/api/device_token`、`PUT /panel/api/accounts/{uid}/device_token`）、**单文件 / 按号目录 JSON** 以及 **登录环境变量 JSON** 中统一支持以下**全部可选**的实机设备画像覆盖字段（同时兼容顶层平铺字段与嵌套 `"device": {...}` 对象；顶层非零字段优先）：

| 字段 | 覆盖目标 | 格式与校验规则 |
|---|---|---|
| `platform` | `X-Client-Platform`、OS 基准与官网网页 UA 平台 | `macos` / `windows`（兼容 `mac`/`darwin`、`win`/`win32`）；省略时可由 `platform_version` 前缀自动反推 |
| `device_id` | `X-Device-Id`、默认 `X-Channel-Device-Id`、默认 `/v2/report` `machineId` | 8～64 位 `[A-Za-z0-9-]`，网关统一转小写；派生 `machineId` 时按平台规则（macOS 大写 UUID、Windows 小写 UUID） |
| `channel_device_id` | `X-Channel-Device-Id`（可选单独覆盖） | 8～64 位 `[A-Za-z0-9-]`，留空默认与 `device_id` 相同 |
| `machine_id` | `/v2/report` `machineId`（可选单独覆盖） | 8～64 位 `[A-Za-z0-9-]`（保留大小写），留空按 `device_id` + 平台自动派生 |
| `device_name` | `X-Device-Name`（网关出站统一按官方规则 URL 编码） | 填原始主机名（≤ 64 字符，拒绝换行/控制字符） |
| `platform_version` | `X-Client-Platform-Version` | 支持 `"15.6"` / `"11"` 或带前缀 `"macos/15.6"` / `"windows/11"`；若带前缀且与 `platform` 冲突直接返回 `400` |
| `arch` | `X-Stainless-Arch`、`/v2/report` `arch` | `arm64` / `x64`（兼容 `aarch64` → `arm64`、`x86_64`/`amd64` → `x64`） |
| `os_version` | `/v2/report` `osVersion` | 如 macOS Darwin 内核版 `"24.6.0"`、Windows `"10.0.26100"`（≤ 32 字符） |
| `cpu_model` | `/v2/report` `cpuModel` | 如 `"13th Gen Intel(R) Core(TM) i7-13700K"`、`"Apple M4 Pro"`（≤ 128 字符，拒绝控制字符） |
| `cpu_cores` | `/v2/report` `cpuCores` | 逻辑线程数，整数 `1`～`256` |
| `memory_gb` | `/v2/report` `memorySize` | 内存容量（GB），整数 `1`～`2048` |

### 1. 行为边界与回退语义

- **部分覆盖保持同平台连贯**：只传部分字段（如只传 `platform_version: "windows/11"` 与 `device_name`）时，未填的硬件字段会按生效平台自动确定性派生，绝不跨平台混拼（例如不会出现 Windows 配 Apple CPU）。
- **与外部令牌同生命周期、绝不写脏磁盘**：实机覆盖仅在对应外部 `X-Device-Token` 有效期间生效；一旦推送 TTL 到期、手动 `DELETE` 或命中 `upstream.device_token_max_age` 超期停发，网关立即平滑回退至账号原有持久化 `device_id` 与默认派生画像，不会把运行期推送写进磁盘凭证。
- **登录落盘策略**：
  - 发起 `/v2/plugin/auth/state` 时，出站头始终对齐当前命中的实机覆盖；
  - 落盘 `auths/workbuddy-<uid>.json` 时，**首次新增账号**与**按号独立供票重登**会同步记录该实机 `device_id`，而**已有老号仅命中全局共享推送重登**时保留老号磁盘上原有 `device_id`，避免把多个老号的持久化设备标识洗成同一个。
- **多号隔离提醒**：单号/单机部署可以在全局推送中附带 `device_id`；若号池包含多个账号，**请勿在全局推送或单文件中填入固定 `device_id`**（网关状态接口也会给出 `hint` 提醒），否则所有账号对外会表现成同一台机器，多号场景请使用**按号推送**或**按号目录**。
- **脱敏回显**：状态接口绝不返回完整 `device_id` 原文，仅返回脱敏前缀 `device_id_prefix`（如 `11223344…`）与 `device_profile_overridden`、`device_name`、`platform_version`、`arch` 摘要。

### 2. 推送示例（顶层平铺 / 嵌套 `device` 均支持）

```bash
curl -fsS -X PUT "http://127.0.0.1:7863/panel/api/accounts/<uid>/device_token" \
  -H "Authorization: Bearer <你的api_key>" \
  -H "Content-Type: application/json" \
  -d '{
    "token": "<该账号对应的外部设备令牌>",
    "ttl_seconds": 600,
    "platform": "windows",
    "device_id": "11223344-5566-4777-8888-99aabbccddee",
    "device_name": "DESKTOP-WORK01",
    "platform_version": "windows/11",
    "arch": "x64",
    "os_version": "10.0.26100",
    "cpu_model": "13th Gen Intel(R) Core(TM) i7-13700K",
    "cpu_cores": 24,
    "memory_gb": 32
  }'
```

### 3. 本机标准系统信息只读采集示例（中立脚本）

以下脚本仅调用操作系统内置标准命令读取本机基础软硬件信息并输出 JSON 片段（不触碰任何第三方软件或闭源组件），可与你自己的供票流程合并使用：

**Windows（PowerShell）**：

```powershell
$reg = Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Cryptography' -Name MachineGuid
$os  = Get-CimInstance Win32_OperatingSystem
$cpu = Get-CimInstance Win32_Processor | Select-Object -First 1
$cs  = Get-CimInstance Win32_ComputerSystem
$build = [int]$os.BuildNumber
$winVer = if ($build -ge 22000) { '11' } else { '10' }
$arch = switch ($env:PROCESSOR_ARCHITECTURE.ToLower()) { 'arm64' { 'arm64' } default { 'x64' } }

[ordered]@{
  platform         = 'windows'
  device_id        = $reg.MachineGuid.ToLower()
  device_name      = $env:COMPUTERNAME
  platform_version = "windows/$winVer"
  arch             = $arch
  os_version       = $os.Version
  cpu_model        = $cpu.Name.Trim()
  cpu_cores        = [int]$cs.NumberOfLogicalProcessors
  memory_gb        = [int][Math]::Round($cs.TotalPhysicalMemory / 1GB)
} | ConvertTo-Json
```

**macOS（zsh / bash）**：

```bash
UUID=$(ioreg -rd1 -c IOPlatformExpertDevice | awk -F'"' '/IOPlatformUUID/{print tolower($4)}')
NAME=$(scutil --get ComputerName 2>/dev/null || hostname -s)
PVER=$(sw_vers -productVersion)
KVER=$(uname -r)
ARCH=$(uname -m); [ "$ARCH" = "x86_64" ] && ARCH="x64"
CPU=$(sysctl -n machdep.cpu.brand_string)
CORES=$(sysctl -n hw.logicalcpu)
MEM_GB=$(awk -v b="$(sysctl -n hw.memsize)" 'BEGIN { printf "%d", (b / 1073741824) + 0.5 }')

python3 -c 'import json,sys; print(json.dumps({
  "platform": "macos",
  "device_id": sys.argv[1],
  "device_name": sys.argv[2],
  "platform_version": "macos/" + sys.argv[3],
  "arch": sys.argv[4],
  "os_version": sys.argv[5],
  "cpu_model": sys.argv[6],
  "cpu_cores": int(sys.argv[7]),
  "memory_gb": int(sys.argv[8]),
}, ensure_ascii=False, indent=2))' "$UUID" "$NAME" "$PVER" "$ARCH" "$KVER" "$CPU" "$CORES" "$MEM_GB"
```

---

## 五、解析优先级与发送范围

### 1. 解析优先级（高 → 低）

网关遵循**实时源优先**原则，保证新刷新的外部令牌绝不会被账号文件里落盘的旧值挡住：

1. **按号 HTTP 推送**（`PUT /panel/api/accounts/{uid}/device_token`）
2. **`upstream.device_token_file`**
   - 目录模式：只查 `<dir>/<uid>.txt` / `<dir>/<uid>`，未命中直接返回空（不向下回退）；
   - 单文件模式：非空时立即采用。
3. **全局 HTTP 推送**（`PUT /panel/api/device_token`）
4. **账号凭证文件顶层 `device_token`**
5. **`upstream.device_token` 静态全局兜底**（若已启用按号推送且未设全局推送，对已知 `uid` 账号不回退本项）

> OAuth 登录阶段（`LoginDeviceTokenForRealm`）在此之前额外优先检查 `CODEBUDDY_LOGIN_DEVICE_TOKEN` > `CODEBUDDY_LOGIN_DEVICE_TOKEN_FILE`，未设时无缝回落上述规则。
>
> **国际版隔离保护**：当账号属于国际版（`realm=global`）或发起国际版 OAuth 登录时，网关**绝不会**继承全局共享来源（单文件 `upstream.device_token_file`、目录 `default.txt`、全局 HTTP 推送或全局静态 `upstream.device_token`），避免把国内版设备令牌混发到 `www.workbuddy.ai`；仅当管理员显式为该国际版账号配置了按号推送、按号目录 `<uid>.txt`、账号凭证 `device_token` 或命令行登录环境变量时才附带。

> [!WARNING]
> **多号与跨平台供票注意事项**
> - **平台画像一致性（支持自动对齐）**：网关默认设备画像为 `macos`（Apple Silicon）。由于 `v3:` 令牌除明文前 9 字节（模式位与毫秒时间戳）外其余平台信息均在密文内，网关不会解密令牌密文，而是提供两种安全对齐方式：在「配置 → 上游与高级 → 默认出站设备画像」切换为 **`windows`**（热生效），或在推送 API（JSON `"platform": "windows"` 或请求头 `X-Device-Platform: windows`）/ JSON 令牌文件中显式声明平台让对应账号自动切换，避免图灵密文 OS 与 HTTP 请求头前后矛盾；不接外部供票时保持默认 `macos` 即可（官方 Windows 客户端额外带闭源 `qimei.node`，macOS 本身不带）。
> - **避免同设备指纹多号并发**：按号目录模式下，若多个 `<uid>.txt` 实际都来自同一台宿主机或同一运行环境循环采集，底层硬件指纹仍可能指向同一设备；请配合合理限频（如 `pool.max_rpm`）并避免对国内版大号池频繁执行全量测活。

### 2. 发送范围

- **会按需发送的通道**（仅在解析结果非空时发送）：WorkBuddy 第一方桌面端接口——OAuth 登录全三步（`auth/state`、`auth/token`、取账号）、会话上报与心跳（`sessions/report`、`sessions/heartbeat`、`sessions/status`）、令牌刷新、对话（`/v2/chat/completions`）、联网搜索（`/agenttool/v1/search`）、模型目录、积分查询、每日签到、容量排队、桌面端事件上报。
- **绝不发送的通道**：官网网页接口（成长中心、补偿、礼包等）、小程序接口、公开静态资源（如 `models.dev`）以及多平台其他上游。

### 3. 外部脚本对接通用避坑

无论外部供票脚本是自写还是社区方案，对接本网关时请留意以下契约细节：

- **不要直接改写运行期 `auths/` 凭证 JSON**：网关运行期会在定时保活与 401 按需刷新时原子写回 `auths/workbuddy-<uid>.json`。外部脚本直接修改该文件容易与一次性 `refresh_token` 轮换写盘冲突，也无法享受即时推送或 5 秒热读；请统一经由**面板推送 API** 或**外部文件 / 按号目录**（`upstream.device_token_file`）注入。
- **注意发送端的长度上限**：部分外部脚本默认将令牌长度限制在 4 KiB（4096 字节），而完整桌面端 `v3:` 令牌（含 `#0#` 分段附加块）可能达到数十 KiB。如在发送端遇到超长截断或报错，请调大发送端上限（本网关全链路已支持最高 64 KiB 令牌正文、128 KiB 推送请求体），并去除首尾换行。
- **核对接口路径与只读挂载方式**：不同开源项目的推送接口路径并不一致，本网关固定为 `PUT /panel/api/device_token`（全局）与 `PUT /panel/api/accounts/{uid}/device_token`（按号），鉴权头为 `Authorization: Bearer <api_key>`；若外部工具只支持自定义路径或仅支持写文件，建议采用「同目录临时文件 + `mv` 原子替换」并向容器只读挂载父目录，配合 `upstream.device_token_file` 接入。
- **保持平台画像一致并核对真实签发时刻**：通过全局 `upstream.device_platform` 或每票 `platform` / `X-Device-Platform` 让网关出站画像与供票端操作系统保持一致；对接完成后，在面板「配置 → 上游与高级」与「账号详情」点「立即检查」，确认 `issued_at` 随刷新周期更新（避免重复写入旧票）且未出现 `downgraded`（离线降级态）或 `expired`（超期停发）。

---

## 六、面板自检与常见排查

管理面板提供三处脱敏状态核对入口（全程绝不暴露令牌完整原文）：

1. **全局对接总览（「配置 → 上游与高级」）**：顶部「外部设备令牌（`X-Device-Token`）对接状态」卡片实时展示对接是否就绪、当前生效模式、脱敏前缀与字节长度、覆盖账号数、最近更新时间与 TTL 到期时间，支持「立即检查」、清空内存推送、一键复制占位推送 `curl`，并可在同页「出站请求 → 外部设备令牌路径」直接保存热生效的 `upstream.device_token_file` 路径。
2. **单账号命中核对（「账号池 → 点击账号详情」）**：详情抽屉新增「外部设备令牌」一节（对应接口 `GET /panel/api/accounts/{uid}/device_token`），按网关真实解析优先级展示该账号当前是否命中、命中的具体来源（按号推送 / 按号目录 / 单文件 / 全局推送 / 账号凭证缓存 / 静态配置）与脱敏指纹，支持立即检查、复制该账号专属的按号推送 `curl` 与清除该号内存推送。
3. **国内版登录前自检（「账号池 → 添加账号 / 重新登录」）**：添加新账号时顶部展示全局脱敏就绪横幅；原账号「重新登录」时按目标账号 `uid` 核对并展示该号实际命中的令牌状态（按号目录/按号推送缺号时会明确提示未命中），支持手动刷新。

| 现象 | 常见原因 | 排查方法 |
|---|---|---|
| `ready: false` / 面板提示文件异常 | 文件不存在、权限不可读、内容为空、超过 64 KiB、或包含多余换行/控制字符 | 检查容器内路径是否存在、文件权限是否可读、确认 `wc -c` ≤ 65536 且只有一行纯文本 |
| 宿主机更新了文件，但网关 `updated_at` 不变 | Docker 使用了单文件 bind mount，宿主机 `mv` 换了 inode | 改为挂载父目录（`-v ./device-tokens:/app/device-tokens:ro`）并重启容器 |
| 面板提示「令牌已超过 5 分钟未更新或签发超时」（`stale: true`） | 动态文件/推送距上次更新超过 5 分钟，或重拷/重推的 `v3:` 令牌其明文签发时刻（`issued_at`）本身已超 5 分钟 | 检查外部供票端是否真正重新采票（而非重复写入旧票），确认后点击「立即检查」核对 `issued_at` 与 `updated_at` |
| 面板提示「已超期停发」（`expired: true`） | 开启了 `upstream.device_token_max_age`（如 `5m`），且当前令牌的 `issued_at` 或文件 `mtime` / 推送时间已超过该阈值 | 检查供票端是否正常刷新，刷新后点「立即检查」即可恢复就绪；如仅希望提示而不停发可将 `device_token_max_age` 改回 `0` |
| 面板提示「离线降级态」（`downgraded: true`） | `v3:` 令牌外层首字节为 `0x01`，说明外部供票端采票时未能连上图灵服务而吐出离线降级票 | 检查供票机出站网络与代理连通性，恢复后重新采票并刷新状态 |
| 按号目录模式下某个新号未带上令牌 | 目录下缺少该账号的 `<uid>.txt`（目录模式严格不回退） | 核对账号完整 `uid` 与文件名 `<uid>.txt` 是否完全一致 |
| 调用推送 API 返回 `400` 或 `401` | `401` 为 `Authorization: Bearer <api_key>` 缺失或误用客户端密钥；`400` 为 JSON 格式错误、令牌含控制字符/超长、UID 非法或 `ttl_seconds` 超出 `0..86400` | 检查 `api_key` 是否为管理员密钥，核对响应体 `error` 字段具体提示 |
