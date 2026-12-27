# 部署与运维

本篇覆盖五种部署方式、添加账号、升级与备份，以及随仓库附带的工具脚本。只想先跑起来的话，看 README 的[快速开始](../README.md#快速开始)就够了。

- [部署方式一览](#部署方式一览)
- [Docker 镜像（推荐）](#docker-镜像推荐)
- [Docker Compose](#docker-compose)
- [Linux 一键安装（systemd）](#linux-一键安装systemd)
- [单文件二进制](#单文件二进制)
- [从源码构建](#从源码构建)
- [添加账号](#添加账号)
- [升级、备份与停机](#升级备份与停机)
- [工具脚本](#工具脚本)
- [探测模型真实输出上限](#探测模型真实输出上限)

## 部署方式一览

| 方式 | 适合 | 需要 |
|---|---|---|
| Docker 镜像 | 服务器、NAS，免克隆免构建 | Docker；支持 `linux/amd64`、`linux/arm64` |
| Docker Compose | 想改源码再部署、或习惯 compose 管理 | Docker + Compose，需要克隆仓库 |
| Linux 一键安装（systemd） | Linux 服务器常驻运行、不想装 Docker | `curl`、`tar`、`sha256sum`、`systemd`（`linux/amd64` / `linux/arm64`） |
| 单文件二进制 | Windows / macOS / Linux，不想装 Docker | 无；面板前端已打进二进制 |
| 从源码构建 | 开发调试 | Go 1.26+、Node.js 22+ |

常规数据使用两个可写目录：`auths/`（账号凭证）和 `data/`（池状态、用量、请求记录与运行日志的留存）。Qoder 自动设备初始化另需 glibc（Alpine 使用 `gcompat`）及 `libstdc++`，经代理初始化／刷新还需 `proxychains-ng` 的 `proxychains4`，镜像已包含；独立二进制部署还需保留运行用户的 SDK 状态，详见[Qoder 设备身份](qoder-device-identity.md)。

## Docker 镜像（推荐）

镜像由 CI 发布在 GHCR：`ghcr.io/yreidev/workbuddy2api-panel`。

```bash
mkdir -p workbuddy2api/auths workbuddy2api/data && cd workbuddy2api

docker run -d --name workbuddy2api --restart unless-stopped \
  --user "$(id -u):$(id -g)" \
  -p 7863:7863 -e TZ=Asia/Shanghai \
  -v "$PWD/auths:/app/auths" -v "$PWD/data:/app/data" \
  ghcr.io/yreidev/workbuddy2api-panel:latest
```

几点说明：

- **配置文件在 `data/config.json`**：镜像默认读取 `/app/data/config.json`，也就是挂载的 `data/` 目录。首次启动时文件不存在，程序会自动生成一份推荐配置，并用随机值填好 `api_key`；面板「配置」页的修改也会写回这里，重建容器不丢。想放到别处，在镜像名后面加 `-config <容器内路径>`。
- **查看生成的密钥**：`grep api_key data/config.json`，或 `docker logs workbuddy2api 2>&1 | grep api_key`。
- **`--user "$(id -u):$(id -g)"`**：让容器以你自己的身份运行，刚建的 `auths/`、`data/` 就是你的，不会遇到写入权限问题。不加这一项时容器默认以 uid 10001 运行，见[常见问题](faq.md#docker-部署登录后报写入-auths-失败-permission-denied)。
- 账号为空时 `/healthz` 返回 503，容器状态会显示 `unhealthy`，添加账号后自动恢复。

镜像标签：`latest`（同 `main`）跟随 `main` 分支最近的正式构建；每个正式版本有 `x.y.z`、`x.y`、`x` 三个标签（如 `1.0.0`、`1.0`、`1`），想固定版本或只跟随某个主版本就用它们；正式构建另有一个 `sha-xxxxxxx` 标签。预发布镜像只使用完整候选版本号，例如 `1.14.0-rc.1`。各版本的变更见[更新日志](CHANGELOG.md)。

镜像同时发布 `linux/amd64` 与 `linux/arm64` 两种架构。WorkBuddy、Trae 以及导入设备身份的 Qoder 账号均为纯静态 Go 程序运行；当前多架构 `Dockerfile` 已实测通过 `linux/amd64` 完整构建、服务启动 `/readyz` 及容器内直连／`proxychains4`（国内／国际）Qoder 自动 UMID，并已验证 `linux/arm64` Go 交叉编译阶段（`EM_AARCH64` + 双架构缓存共享）及 Alpine 3.20 `aarch64` 运行依赖包与 `gcompat` ABI 符号对称性。Qoder **自动 UMID 初始化**在 Alpine 3.20 `linux/arm64` 实际运行及原生 ARM64 物理机上**尚未实测（未确认）**，若遇不兼容可改为导入官方设备身份，详见[Qoder 设备身份](qoder-device-identity.md)。

## Docker Compose

```bash
git clone https://github.com/yreidev/workbuddy2api-panel.git
cd workbuddy2api-panel

# compose 挂载的是 config.json 这个文件，宿主机上必须先有它，
# 否则 Docker 会把挂载点建成目录，容器起不来
cp config.example.json config.json
# 把 config.json 里的 api_key 改成你自己的随机字符串

PUID=$(id -u) PGID=$(id -g) docker compose up -d --build
```

首次构建约 1–2 分钟。`PUID` / `PGID` 也可以写进 `.env` 长期生效（`.env` 已被 `.gitignore` 忽略）。常用命令：

```bash
docker compose logs -f      # 跟踪日志
docker compose restart      # 重启
docker compose down         # 停止并移除容器，./auths 与 ./data 不受影响
```

## Linux 一键安装（systemd）

适合在 Linux 服务器（`linux/amd64`、`linux/arm64`）上直接运行预编译二进制并托管给 `systemd`，免装 Docker。脚本会自动识别架构、从 GitHub Releases 下载包并强制校验 `checksums.txt`（SHA-256），保留 `LICENSE`/`NOTICE`，创建专用系统用户与 `auths/`、`data/`、`data/qoder-umid/sdk`（`0700`）目录，并在安装目录下建立 `.config -> data/qoder-umid/sdk` 软链以持久化 Qoder UMID SDK 状态。

```bash
# 安装最新正式构建并配置 systemd 服务（默认装到 /opt/workbuddy2api）
curl -fsSL https://raw.githubusercontent.com/yreidev/workbuddy2api-panel/main/scripts/install-linux.sh | sudo bash

# 安装指定版本、监听本机端口并通过代理下载与出站
curl -fsSL https://raw.githubusercontent.com/yreidev/workbuddy2api-panel/main/scripts/install-linux.sh \
  | sudo bash -s -- --version 1.14.0 --listen 127.0.0.1:7863 --proxy http://127.0.0.1:7890

# 仅预览计划与 systemd 单元内容（不联网、不改文件）
bash scripts/install-linux.sh --dry-run
```

常用参数：

| 参数 | 默认值 | 说明 |
|---|---|---|
| `--version <ver>` | `latest` | 指定版本（如 `1.14.0`、`v1.14.0`、`1.14.0-rc.1`）；`latest` 对应 Releases 滚动构建 |
| `--dir <path>` | `/opt/workbuddy2api` | 安装目录（绝对路径；若位于 `/home` 或 `/root` 下会自动把 systemd `ProtectHome` 设为 `false`） |
| `--user <name>` | `wb2api` | systemd 运行用户，不存在时自动建系统用户 |
| `--service <name>` | `workbuddy2api` | systemd 服务名 |
| `--listen <addr>` | — | 写入 systemd 环境变量 `WB2A_LISTEN`（不传则走 `config.json` 默认 `:7863`） |
| `--proxy <url>` | — | 下载代理，同时写入 systemd 的 `HTTPS_PROXY` / `HTTP_PROXY` / `ALL_PROXY` |
| `--no-systemd` | 关 | 仅下载校验并解包布置目录，不写 systemd 单元也不启动服务 |
| `--uninstall` | 关 | 停止并移除服务与主程序，**默认保留 `auths/` 与 `data/`** |
| `--purge` | 关 | 必须与 `--uninstall` 联用，连同 `auths/` 与 `data/` 一并删除 |
| `--dry-run` | 关 | 只打印安装/卸载计划和预计生成的单元文件，不做任何改动 |

几点说明：

- **查看生成的管理员密钥**：脚本不会把 `api_key` 明文打印到终端或日志，首次启动后执行 `sudo grep api_key /opt/workbuddy2api/data/config.json` 查看。
- **重复运行即安全升级**：再次执行脚本会先停服替换主程序，不触碰 `auths/` 与 `data/`；主程序启动时如检测到比旧版面板一键更新（`data/bin/`）更新的版本，会自动以主程序为准并清理旧缓存。
- **systemd 单元与一键更新 / Qoder UMID 兼容**：仓库同时提供参考模板 [`deploy/systemd/workbuddy2api.service`](../deploy/systemd/workbuddy2api.service)，不启用 `MemoryDenyWriteExecute` 也不对 `data/` 设 `NoExecPaths`，以兼容面板一键更新原地 `execve` 与 Qoder UMID helper 执行。
- **Qoder 自动 UMID 运行依赖**：独立二进制需宿主机具备 glibc 与 `libstdc++`（经代理初始化/刷新还需 `proxychains4`）；原生 ARM64 硬件尚未实测（未确认），见[Qoder 设备身份](qoder-device-identity.md)。

## 单文件二进制

二进制自带面板前端，拷到任意机器即可运行，只要当前目录下的 `auths/`、`data/` 可写。

从 [Releases 的「最新构建」](https://github.com/yreidev/workbuddy2api-panel/releases/tag/latest)下载对应平台的包。它随 `main` 分支的正式构建自动更新，与 Docker 的 `latest` 镜像同步；文件名不带版本号，下面的链接一直有效：

| 平台 | 文件 |
|---|---|
| Windows x64 | [`wb2api-panel-windows-amd64.zip`](https://github.com/yreidev/workbuddy2api-panel/releases/download/latest/wb2api-panel-windows-amd64.zip) |
| Linux x64 | [`wb2api-panel-linux-amd64.tar.gz`](https://github.com/yreidev/workbuddy2api-panel/releases/download/latest/wb2api-panel-linux-amd64.tar.gz) |
| Linux ARM64 | [`wb2api-panel-linux-arm64.tar.gz`](https://github.com/yreidev/workbuddy2api-panel/releases/download/latest/wb2api-panel-linux-arm64.tar.gz) |
| macOS Intel | [`wb2api-panel-darwin-amd64.tar.gz`](https://github.com/yreidev/workbuddy2api-panel/releases/download/latest/wb2api-panel-darwin-amd64.tar.gz) |
| macOS Apple 芯片 | [`wb2api-panel-darwin-arm64.tar.gz`](https://github.com/yreidev/workbuddy2api-panel/releases/download/latest/wb2api-panel-darwin-arm64.tar.gz) |

```bash
# 以 Linux x64 为例
curl -fLO https://github.com/yreidev/workbuddy2api-panel/releases/download/latest/wb2api-panel-linux-amd64.tar.gz
tar xzf wb2api-panel-linux-amd64.tar.gz
./wb2api                 # Windows：解压后运行 .\wb2api.exe
# 首次启动在当前目录生成 config.json（含随机 api_key，日志里打印一次）
# 浏览器打开 http://127.0.0.1:7863/panel/
```

想固定版本，到 [Releases](https://github.com/yreidev/workbuddy2api-panel/releases) 下载带版本号的包（如 `wb2api-panel-v1.0.0-linux-amd64.tar.gz`），每个版本的变更写在它的 Release 说明里。

每个包里是 `wb2api`、`config.example.json`、`README.md` 和许可证 `LICENSE`、`NOTICE`；同一个 Release 里的 `checksums.txt` 可用 `sha256sum -c --ignore-missing checksums.txt` 校验。二进制没有签名，在 macOS 上用浏览器下载后运行可能被系统拦截，执行 `xattr -d com.apple.quarantine wb2api` 解除即可（用上面的 `curl` 下载不会被标记）。

## 从源码构建

```bash
# 1. 构建面板前端（Node.js 22+）：类型检查 + ESLint + 单元测试 + 打包到 internal/panel/dist
(cd web && npm ci && npm run build)

# 2. 检查并运行网关（Go 1.26+）：格式、静态检查、测试，CI 跑的也是这几条
git ls-files -z '*.go' | xargs -0 gofmt -l   # 没有输出才算通过，有输出就 gofmt -w 这些文件
go vet ./...
golangci-lint run   # v2.14.0，只开 vet、staticcheck、unused、ineffassign，配置见 .golangci.yml
go test ./...
go run ./cmd/server -config config.json
```

Go 测试不连外网、不碰真实账号：上游、Redis（用 miniredis）、自更新下载都是测试里起的本机假服务。

CI 用的是 `go.mod` 里写的 Go 1.26.0，不是最新版。新旧版本的 `gofmt` 偶尔排得不一样（比如一组行尾注释里有一行特别长时怎么对齐），本地用新版检查通过、CI 仍可能报格式错误。用 `GOTOOLCHAIN=go1.26.0 go fmt ./...` 按 CI 的版本排一遍；两个版本排法冲突时，把那条长注释挪到上一行。

前端产物 `internal/panel/dist` 不进版本库，`go build` 时经 `go:embed` 打进二进制。没构建前端也能编译通过，只是打开面板会看到「前端还没有构建」的提示，网关和 `/panel/api/*` 不受影响。

前端开发时用 `npm run dev`，它会把 `/panel/api` 转发到本机 `:7863` 的网关。

日常只需要主程序 `wb2api`。另外三个是 `signin.sh`、`login.sh`、`credit.sh` 调用的辅助程序（脚本首次运行时会自动编译，Docker 镜像里已预编译），需要手动构建时：

```bash
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o wb2api     ./cmd/server
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o signin_bin ./cmd/signin
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o login      ./cmd/login
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o credit     ./cmd/credit
```

## 添加账号

**方式 A：面板（推荐，各平台通用）**

打开 `http://<主机>:7863/panel/`，点右上角「添加账号」：

1. 选择国内版或国际版，面板显示授权链接；
2. 在浏览器里打开链接并登录；
3. 面板自动检测到登录完成，凭证写入 `auths/workbuddy-<uid>.json`，账号**热加载进池，不用重启**，并顺带完成首次签到。

用了[代理池](proxy.md)时，第 1 步还可以选池：登录请求本身就走池里分到的代理，新号绑在这个代理上。

也可以在同一个对话框里导入 JSON，失败项会逐条列出：账号池「导出凭证」得到的文件（企业版、国际版等信息原样保留，适合备份或迁到另一台网关；需要导出给 Cockpit 使用时也可在导出弹窗切为 Cockpit 格式，见[导出到 Cockpit](cockpit-export.md)），或 cockpit tools 导出的账号（没有企业 ID，按域名判断国内版 / 国际版）。

在 WorkBuddy「导入 JSON」里，macOS 可按住 ⌘ 点选或用 Shift 连选，也可从 Finder 一次拖入多个文件。选择后立即上传；扩展名或文件类型不符的文件会提示并忽略。每批最多 1000 个文件、合计 32 MiB，最多 50000 项，数组最多嵌套 32 层。接口仍用 `POST /panel/api/import`，每个文件各传一个同名 `file` 字段，共用一次代理池选择。

- 每个文件可放单个账号对象、普通数组、嵌套数组，或紧接着写多个数组（例如 `[{…}][[{…}]]`，这里的 `…` 代表账号字段）。数组间可有空白或 UTF-8 BOM，不能用逗号拼接。对象内部的数组不会拆分。
- 文件序号从 1 开始，按实际上传顺序计。`文件 2 · 数组 1[2][1]` 表示第 2 个文件、第 1 段数组下第 2 项里的第 1 项。语法损坏的文件整份不写入，其他文件继续；格式合法但缺字段的账号只跳过该项。全部文件均无法解析或没有账号时返回 400。
- 同批相同 UID 取首次成功保存的凭证，其余计为重复；以前已在池中的账号仍按原规则更新。结果分开列出成功、失败、跳过重复及坏文件数。接口 `skipped` 包含 `duplicates`，不含 `failed_files`，`total` 只统计可拆分的项。

**方式 B：命令行（Linux / macOS，依赖 bash 与 python3）**

```bash
./login.sh
# 按提示在浏览器打开授权链接 → 回到终端确认 → 凭证落盘 auths/workbuddy-<uid>.json
./login.sh --realm=global  # 登录国际版
./login.sh --pool=国内
# 用了代理池时：登录请求走池「国内」里分到的代理，新号绑在它上面（不写 --pool = 这个域的默认池，--pool=- = 不绑）
```

脚本把登录域写入凭证，再按该域签到。企业号跳过签到，已绑代理的号交给网关定时签到。签到失败不影响登录结果。

账号池启动时会和 `auths/` 目录对齐，新增的凭证文件会被自动发现。多台机器之间迁移账号，复制 `auths/workbuddy-<uid>.json` 即可。

## 升级、备份与停机

> 升级前请检查代理池与环境变量。旧版 `socks5://` 由代理解析域名，升级后改为本地 DNS。需要代理解析时改用 `socks5h://`，见[代理池升级提示](proxy.md)。

**升级**

```bash
docker pull ghcr.io/yreidev/workbuddy2api-panel:latest
docker rm -f workbuddy2api
# 再执行一次上面的 docker run
```

Compose 部署：`git pull && docker compose up -d --build`。

二进制部署：下载新版本的包，替换 `wb2api` 后重启；`config.json`、`auths/`、`data/` 原样保留。

有新版本时面板会弹窗提醒（见[更新提醒](panel.md#更新提醒)），各版本的变更见[更新日志](CHANGELOG.md)。在 Linux 和 macOS 上还可以直接在弹窗里[一键更新](panel.md#一键更新)：新程序放在 `data/bin/`，重建容器也保留；以后拉了更新的镜像，会自动以镜像里的版本为准。

> [!NOTE]
> 旧版镜像默认读取镜像里自带的样例配置（`api_key` 为公开的 `test_key`）。如果你以前用 `docker run` 部署时没加 `-config`，升级后会在 `data/config.json` 生成新配置和新密钥，客户端里的密钥要换成新的；以前在面板里改过的配置也要重新设置一次。

**备份**

| 内容 | 位置 |
|---|---|
| 账号凭证（明文 token，务必妥善保管） | `auths/` |
| 池状态（积分、冷却、计数、暂停标记） | `data/state.json` |
| 用量统计与日志留存 | `data/usage.json`、`data/request-logs/`（请求记录）、`data/runtime-logs/`（任务日志、系统日志） |
| 客户端密钥（含密钥原文和各自的用量） | `data/api_keys.json` |
| 代理池（代理地址含密码、池、设置、检测结果；号绑哪个代理记在各自的凭证文件里） | `data/proxies.json` |
| 会话记录（客户端没给会话 id 时网关定的会话 id、每段对话用过的号） | `data/sessions.json` |
| 配置 | `config.json`（或 `data/config.json`） |

配置了 Upstash Redis 后，池状态、会话绑定和会话记录还会异步镜像到 Redis（7 天 TTL）；重启时池状态和会话记录取较新的一份。

**优雅停机**

收到停止信号后，网关先让 `/readyz` 返回 503、把状态落盘，再停止接新连接并等在途请求（含流式对话）结束，超时才强制退出。等待上限只能用环境变量 `WB2A_SHUTDOWN_TIMEOUT` 设置，默认 `5s`。

在 k3s / Kubernetes 上滚动更新时，建议：

- `WB2A_SHUTDOWN_TIMEOUT=570s`；
- `preStop` 先 `sleep 10`，让负载均衡摘掉这个实例；
- `terminationGracePeriodSeconds` 不小于 600；
- 就绪探针用 `/readyz`，不要用 `/healthz`（后者在账号全忙时也是 503）。

## 工具脚本

| 脚本 | 用途 |
|---|---|
| `./login.sh` | OAuth 登录 → 凭证落盘 → 重启容器 |
| `./signin.sh [auths_dir]` | 批量签到（国内与国际个人号，企业号跳过，token 临近过期先刷新） |
| `./credit.sh` / `./credit.sh -json` | 积分日报（美化输出 / 原始 JSON） |
| `python3 scripts/probe_active.py` | 活跃上报诊断与补跑：probe 只读，report / unlock 为写操作，默认 dry-run，加 `--yes` 才执行 |
| `python3 scripts/probe_max_tokens.py` | 探测各模型真实输出上限，结果可直接给面板展示（见下节） |

脚本首次使用时会自动 `go build` 对应的 `cmd/*`；Docker 镜像里已经预编译好。用了代理池时，签到、积分日报、登录这几个工具读网关的 `data/proxies.json`，号照样走自己的代理，被代理拦着的号跳过，参数见[按号代理与代理池 · 命令行工具](proxy.md#命令行工具)。

## 探测模型真实输出上限

上游模型目录里的 `max_output_tokens` 是**声称值**，普遍虚高：很多模型请求更大的 `max_tokens` 也不报错，而是输出到某个真实上限就静默截断。探测脚本会逐个模型实测，并区分「被钳制截断」和「模型主动收尾」：

```bash
# 在网关所在机器上运行（会真实消耗积分；单模型预算默认 600s，并行 4）
python3 scripts/probe_max_tokens.py \
  --base http://127.0.0.1:7863/v1 --key <你的 api_key> \
  --panel-out data/output_probes.json

# 断点续测 / 只测指定模型 / 只看计划不执行
python3 scripts/probe_max_tokens.py ... --resume
python3 scripts/probe_max_tokens.py ... --models cn:glm-5.2
python3 scripts/probe_max_tokens.py ... --dry-run
```

结果写到 state 文件同目录的 `output_probes.json`，面板「模型与档位」的最大输出列会叠加实测标注，下次查询即生效，不用重启：

| 标注 | 含义 |
|---|---|
| `32K ⚠ 钳制 12×` | 实测在 32K 处被截断，只有声称值的 1/12 |
| `48K ✓` / `64K ↑` | 实测与声称一致 / 实际比声称更大 |
| `≥40K` / `?` | 满额未触顶（只是下界）/ 模型主动收尾，未测出 |

判据的设计细节见脚本头部注释。
