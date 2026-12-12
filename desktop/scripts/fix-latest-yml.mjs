/**
 * 重写 latest.yml 的校验信息。
 *
 * 为什么必须做：electron-updater 下载安装包后会用 latest.yml 里的 sha512 和 size
 * 校验文件完整性，不符即拒绝安装。而 electron-builder 是在**签名之前**算出这两个值，
 * signtool 签名会往 PE 尾部追加证书与时间戳，文件字节与体积都会改变 ——
 * 于是产出的 yml 从诞生那一刻起就是错的，所有客户端更新都会在最后一步失败。
 *
 * 这个错误极其隐蔽：更新能下载、进度条能走完，然后在安装前一刻报
 * "sha512 checksum mismatch"，且只在发包之后才暴露。
 *
 * 因此签名完成后必须重新计算并回写 yml。
 */

import { createHash } from "node:crypto";
import { existsSync, readFileSync, readdirSync, statSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");
const outDir = process.argv[2] ?? join(root, "release");

const ymlPath = join(outDir, "latest.yml");
if (!existsSync(ymlPath)) {
	console.error(`[fix-yml] 找不到 ${ymlPath}`);
	process.exit(1);
}

function sha512Base64(file) {
	return createHash("sha512").update(readFileSync(file)).digest("base64");
}

const original = readFileSync(ymlPath, "utf8");
const artifactMatch = /url:\s*(.+\.exe)\s*$/m.exec(original);
if (!artifactMatch) {
	console.error("[fix-yml] latest.yml 中未找到 exe 条目");
	process.exit(1);
}

const fileName = artifactMatch[1].trim();
const artifactPath = join(outDir, fileName);
if (!existsSync(artifactPath)) {
	console.error(`[fix-yml] 找不到安装包 ${artifactPath}`);
	process.exit(1);
}

const realSha512 = sha512Base64(artifactPath);
const realSize = statSync(artifactPath).size;

const oldSha512 = /^sha512:\s*(\S+)\s*$/m.exec(original)?.[1];
const oldSize = /size:\s*(\d+)/.exec(original)?.[1];

// 逐行替换，保留原有结构与字段顺序（electron-updater 对格式敏感，
// 重新序列化容易丢掉 channel、releaseDate 之类的字段）。
const updated = original
	.replace(/(\n\s+-\s+url:\s*.+\n)(\s+sha512:\s*)\S+/m, (_, head, key) => `${head}${key}${realSha512}`)
	.replace(/(\n\s+-\s+url:\s*.+\n\s+sha512:\s*.+\n)(\s+size:\s*)\d+/m, (_, head, key) => `${head}${key}${realSize}`)
	.replace(/(\nsha512:\s*)\S+/m, (_, key) => `${key}${realSha512}`);

writeFileSync(ymlPath, updated, "utf8");

// 校验：回读确认与实际文件一致，避免正则没匹配上却静默"成功"。
const verify = readFileSync(ymlPath, "utf8");
const checkSha = /^sha512:\s*(\S+)\s*$/m.exec(verify)?.[1];
const checkSize = /size:\s*(\d+)/.exec(verify)?.[1];

const ok = checkSha === realSha512 && checkSize === String(realSize);
console.log(`[fix-yml] ${fileName}`);
console.log(`[fix-yml]   size   : ${oldSize ?? "?"} → ${realSize}`);
console.log(`[fix-yml]   sha512 : ${(oldSha512 ?? "?").slice(0, 16)}… → ${realSha512.slice(0, 16)}…`);
console.log(`[fix-yml] 校验一致性：${ok ? "OK" : "失败"}`);

if (!ok) {
	console.error("[fix-yml] 回读校验失败，yml 与实际文件不一致");
	process.exit(1);
}

// blockmap 也参与差分更新，签名后同样失效，一并提示（不重建：需专用工具，
// 且首次发布不依赖差分；正式启用增量更新前必须重建）。
const blockmap = join(outDir, `${fileName}.blockmap`);
if (existsSync(blockmap)) {
	const stale = statSync(blockmap).mtimeMs < statSync(artifactPath).mtimeMs;
	console.log(
		`[fix-yml] blockmap ${stale ? "早于安装包，差分更新不可用（当前为全量下载，无影响）" : "时间戳正常"}`,
	);
}

// 列出目录里的其他产物，便于人工核对发布清单。
const others = readdirSync(outDir).filter(
	name => name !== fileName && !name.startsWith(".") && !name.endsWith(".yml"),
);
if (others.length > 0) {
	console.log(`[fix-yml] 同目录其他文件：${others.join(", ")}`);
}
