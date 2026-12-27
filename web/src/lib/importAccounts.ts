// SPDX-FileCopyrightText: 2026 yreidev 与贡献者（见 NOTICE）
// SPDX-License-Identifier: AGPL-3.0-only
// 复制或改写本文件须保留以上声明，并按 NOTICE 的署名条款注明出处：https://github.com/yreidev/workbuddy2api-panel

/** 按选择顺序重复提交 file，文件名用序号代替，避免携带账号标识。 */
export function accountImportForm(files: File[], pool: string): FormData {
  if (files.length > 1000 || files.reduce((sum, file) => sum + file.size, 0) > 32 * 1024 * 1024) {
    throw new RangeError('每批最多 1000 个文件，合计不超过 32 MiB，请分批导入')
  }
  const form = new FormData()
  files.forEach((file, i) => form.append('file', file, `${i + 1}.json`))
  form.append('proxy_pool', pool)
  return form
}

/** 在浏览器本地把服务端返回的「文件 N」对应标注回原文件名，便于定位具体出错文件且不向服务端上传原文件名。 */
export function annotateImportMessage(msg: string, fileNames: readonly string[]): string {
  if (!fileNames.length) return msg
  return msg.replace(/文件 (\d+)/g, (match, raw) => {
    const name = fileNames[Number(raw) - 1]
    return name ? `${match}（${name}）` : match
  })
}
