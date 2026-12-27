# 导出 WorkBuddy 账号到 Cockpit

管理员在账号详情里点「导出凭证」，或在账号列表勾选有权导出的账号后点「导出凭证」。选择「Cockpit（WorkBuddy）」并确认导出，再在 Cockpit 的 WorkBuddy 账号页导入下载的 JSON 文件。取消不会请求凭证。

- 默认「网关备份」保持原格式：单号是嵌套对象，多号是嵌套对象数组。恢复网关配置请选这一项，文件可能含代理密码。
- Cockpit 格式只下载一个 `workbuddy-cockpit-日期-时间-数量.json`，单号也用数组。每项包含 `uid`、`access_token`，按已有值写入 `nickname`、`enterprise_id`、`refresh_token`、`domain` 和 `expires_at`（Unix 毫秒）。缺 UID 或访问令牌时整批不下载。
- 两种格式共用原面板鉴权和所选 UID 的导出接口。格式转换在浏览器中进行，Cockpit 文件不带代理配置、设备凭证或原始文档，不能替代完整备份。两种文件都含明文登录凭证，请勿转发，用完后妥善清理。

兼容依据：`cockpit-tools` 的 `be24ce61`，`src-tauri/src/modules/workbuddy_account.rs` 和 `crates/cockpit-core/src/modules/workbuddy_account.rs` 中的 `payload_from_import_value`。使用合成数据核对格式，未验证真实账号登录。
