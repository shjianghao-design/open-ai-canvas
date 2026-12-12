/**
 * 生成代码签名证书链（自建 CA）。
 *
 * 为什么需要这段脚本：Windows 上要给 exe 签名必须有「带 codeSigning EKU 的证书」。
 * 商业证书（OV/EV）走 CA 审核，周期数天到数周；Azure Trusted Signing 需要
 * Azure 订阅与身份验证。本地开发与内测阶段先用自建 CA 打通全链路：
 * 签名、时间戳、验证、卸载/重装都能真跑，将来换成商业证书只替换 PFX 即可。
 *
 * 产物（signing/ 目录）：
 *   yingce-ca.key / yingce-ca.crt        根 CA，只用于签发，必须离线保管
 *   yingce-codesign.key/.csr/.crt        叶证书，实际用于签名
 *   yingce-codesign.pfx                  含私钥的 PKCS#12，交给 signtool 用
 *   yingce-ca.cer                        可分发给他人的根证书（DER）
 *
 * ⚠️ 根 CA 私钥泄露等于别人可以伪造你的更新包，生产环境应放 HSM 或离线机器。
 */

import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");
const outDir = join(root, "signing");
const cnf = join(outDir, "codesign.cnf");

const FORCE = process.argv.includes("--force");
const PFX_PASS = process.env.YINGCE_PFX_PASSWORD ?? "yingce-local-dev";
// CA 私钥口令。openssl 若未显式给出 -passout 会在终端交互式询问，
// 在脚本里表现为「卡住」或 UI_process 报错，必须一律显式传。
const CA_KEY_PASS = process.env.YINGCE_CA_KEY_PASSWORD ?? "yingce-ca-local";

/** openssl 可执行文件。Windows 上优先用 PATH 里的；没装则报明确错误。 */
function opensslPath() {
	const candidates = [
		process.env.OPENSSL_BIN,
		"C:/Users/71210/AppData/Local/Programs/WorkBuddy/versions/5.12.3/resources/vendor/PortableGit/usr/bin/openssl.exe",
		"openssl",
	].filter(Boolean);
	for (const candidate of candidates) {
		try {
			execFileSync(candidate, ["version"], { stdio: "pipe" });
			return candidate;
		} catch {
			/* 试下一个 */
		}
	}
	throw new Error("找不到 openssl，请安装 OpenSSL 或设置 OPENSSL_BIN");
}

const openssl = opensslPath();

function run(args) {
	// -batch 只有 req 子命令支持（用于禁止交互式提问口令）。
	// 缺了它 openssl 会停下等输入，而 execFileSync 没有 stdin，
	// 表现为 UI_process / PEM_def_callback 一类难以理解的错误。
	// x509 / pkcs12 一律用 -passin / -passout 显式给口令，不能加 -batch。
	const [command, ...rest] = args;
	const withBatch = command === "req" ? [command, "-batch", ...rest] : [command, ...rest];
	execFileSync(openssl, withBatch, {
		stdio: ["ignore", "pipe", "pipe"],
		cwd: outDir,
		env: { ...process.env, RANDFILE: join(outDir, ".rnd") },
	});
}

function exists(name) {
	return existsSync(join(outDir, name));
}

if (!existsSync(cnf)) {
	console.error(`[sign] 缺少配置 ${cnf}`);
	process.exit(1);
}
mkdirSync(outDir, { recursive: true });

if (FORCE) {
	for (const name of [
		"yingce-ca.key",
		"yingce-ca.crt",
		"yingce-ca.cer",
		"yingce-ca.srl",
		"yingce-codesign.key",
		"yingce-codesign.csr",
		"yingce-codesign.crt",
		"yingce-codesign.pfx",
	]) {
		rmSync(join(outDir, name), { force: true });
	}
	console.log("[sign] 已清除旧证书（--force）");
}

// ---------------------------------------------------------------------------
// ① 根 CA
// ---------------------------------------------------------------------------

if (exists("yingce-ca.crt")) {
	console.log("[sign] 根 CA 已存在，复用（如需重建加 --force）");
} else {
	console.log("[sign] 生成根 CA（4096-bit RSA，10 年）...");
	run([
		"req", "-x509", "-new", "-sha256",
		"-keyout", "yingce-ca.key",
		"-out", "yingce-ca.crt",
		"-days", "3650",
		"-config", cnf,
		"-extensions", "v3_ca",
		"-passout", `pass:${CA_KEY_PASS}`,
	]);
	// DER 格式便于通过「导入证书」向导安装到受信任根。
	run(["x509", "-in", "yingce-ca.crt", "-outform", "der", "-out", "yingce-ca.cer"]);
	console.log("[sign] 根 CA 完成");
}

// ---------------------------------------------------------------------------
// ② 代码签名叶证书
// ---------------------------------------------------------------------------

if (exists("yingce-codesign.crt")) {
	console.log("[sign] 代码签名证书已存在，复用");
} else {
	console.log("[sign] 生成代码签名叶证书（3 年）...");
	run([
		"req", "-new", "-sha256",
		"-keyout", "yingce-codesign.key",
		"-out", "yingce-codesign.csr",
		"-config", cnf,
		"-passout", `pass:${CA_KEY_PASS}`,
	]);
	run([
		"x509", "-req", "-sha256",
		"-in", "yingce-codesign.csr",
		"-CA", "yingce-ca.crt",
		"-CAkey", "yingce-ca.key",
		"-CAcreateserial",
		"-out", "yingce-codesign.crt",
		"-days", "1095",
		"-extfile", cnf,
		"-extensions", "codesign",
		"-passin", `pass:${CA_KEY_PASS}`,
	]);
	console.log("[sign] 叶证书完成");
}

// ---------------------------------------------------------------------------
// ③ 导出 PFX（signtool 唯一能直接吃的格式）
// ---------------------------------------------------------------------------

if (exists("yingce-codesign.pfx") && !FORCE) {
	console.log("[sign] PFX 已存在，复用");
} else {
	console.log("[sign] 导出 PFX...");
	run([
		"pkcs12", "-export",
		"-inkey", "yingce-codesign.key",
		"-in", "yingce-codesign.crt",
		"-certfile", "yingce-ca.crt",
		"-out", "yingce-codesign.pfx",
		"-passout", `pass:${PFX_PASS}`,
		"-passin", `pass:${CA_KEY_PASS}`,
		"-name", "Yingce Code Signing",
	]);
	console.log("[sign] PFX 完成");
}

// ---------------------------------------------------------------------------
// ④ 自检：证书必须真的具备代码签名能力
// ---------------------------------------------------------------------------

const certInfo = execFileSync(
	openssl,
	["x509", "-in", "yingce-codesign.crt", "-noout", "-subject", "-dates", "-ext", "extendedKeyUsage"],
	{ cwd: outDir, encoding: "utf8" },
);

const hasCodeSigning = /Code Signing/i.test(certInfo);
const expiryMatch = /notAfter=(.+)/.exec(certInfo);
const expiry = expiryMatch ? new Date(expiryMatch[1]) : null;
const daysLeft = expiry ? Math.floor((expiry.getTime() - Date.now()) / 86_400_000) : -1;

console.log("");
console.log("[sign] ---- 证书信息 ----");
console.log(certInfo.trim());
console.log("");
console.log(`[sign] 代码签名 EKU : ${hasCodeSigning ? "OK" : "缺失（签名会失败）"}`);
console.log(`[sign] 有效天数     : ${daysLeft} 天`);
console.log(`[sign] PFX 口令     : ${PFX_PASS}${process.env.YINGCE_PFX_PASSWORD ? "（来自环境变量）" : "（默认值）"}`);

if (!hasCodeSigning) process.exit(1);
if (daysLeft < 30) {
	console.warn(`[sign] 警告：证书 ${daysLeft} 天后过期，请尽快续签`);
}

// 供其他脚本读取，避免重复解析 openssl 输出。
writeFileSync(
	join(outDir, "signing-meta.json"),
	JSON.stringify(
		{
			subject: certInfo.split("\n")[0].replace("subject=", "").trim(),
			expiresAt: expiry?.toISOString() ?? null,
			daysLeft,
			hasCodeSigningEku: hasCodeSigning,
			pfx: "yingce-codesign.pfx",
			caCert: "yingce-ca.cer",
			generatedAt: new Date().toISOString(),
		},
		null,
		2,
	),
);

console.log("[sign] 元数据写入 signing-meta.json");
