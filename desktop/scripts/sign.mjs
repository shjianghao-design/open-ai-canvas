/**
 * 给 exe 打代码签名。
 *
 * 三个必须做对的点：
 *
 * 1. 必须加 RFC3161 时间戳。
 *    不加时间戳的签名只在证书有效期内成立，证书一过期，已发布的安装包就变成
 *    「签名无效」，用户重装会被 SmartScreen 拦死。加时间戳后签名长期有效。
 *
 * 2. 签名顺序必须在 patch-exe 之后。
 *    rcedit 会重写 PE 资源段，签名是对最终字节的哈希；先签再改会让签名立即失效。
 *
 * 3. 双签（SHA-1 + SHA-256）。
 *    Windows 7 / 部分老 Server 只认 SHA-1。目标环境若已确认全部 Win10+，
 *    可用 --single 跳过，省一半时间。默认双签。
 */

import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");

/** signtool 在 SDK 下的固定位置；不存在时回落到 PATH。 */
function findSigntool() {
	const candidates = [
		"C:/Program Files (x86)/Windows Kits/10/bin/10.0.26100.0/x64/signtool.exe",
		"C:/Program Files (x86)/Windows Kits/10/bin/10.0.22621.0/x64/signtool.exe",
		"C:/Program Files (x86)/Windows Kits/10/bin/10.0.19041.0/x64/signtool.exe",
		"signtool",
	];
	for (const candidate of candidates) {
		try {
			execFileSync(candidate, ["/?"], { stdio: "ignore" });
			return candidate;
		} catch {
			// signtool /? 在无参数时返回非 0，但能执行就说明存在；继续用 execSync 探测文件
			if (candidate !== "signtool" && existsSync(candidate)) return candidate;
		}
	}
	throw new Error("找不到 signtool.exe，请安装 Windows SDK");
}

const signtool = findSigntool();
const pfx = join(root, "signing", "yingce-codesign.pfx");
const pass = process.env.YINGCE_PFX_PASSWORD ?? "yingce-local-dev";

/** 时间戳服务器按顺序尝试，任一成功即可。国内可达性差异大，必须多个备选。 */
const TIMESTAMP_SERVERS = [
	"http://timestamp.digicert.com",
	"http://timestamp.sectigo.com",
	"http://time.certum.pl",
];

const single = process.argv.includes("--single");
const targets = process.argv.slice(2).filter(arg => !arg.startsWith("--"));

if (targets.length === 0) {
	console.error("[sign] 用法：node scripts/sign.mjs <exe> [更多 exe] [--single]");
	process.exit(1);
}
if (!existsSync(pfx)) {
	console.error(`[sign] 缺少 PFX：${pfx}\n  请先运行 npm run cert:make`);
	process.exit(1);
}
for (const target of targets) {
	if (!existsSync(target)) {
		console.error(`[sign] 找不到文件：${target}`);
		process.exit(1);
	}
}

function signOne(file, hashAlg, server) {
	const args = [
		"sign",
		"/fd", hashAlg,
		"/f", pfx,
		"/p", pass,
		"/tr", server,
		"/td", hashAlg,
		"/d", "影策 AI 画布",
		file,
	];
	execFileSync(signtool, args, { stdio: "pipe", env: signtoolEnv });
}

/**
 * Git Bash 下 signtool 的参数会被 MSYS 改写路径。
 *
 * 典型症状：`/pa` 被当成盘符路径，报
 * "File not found: .../PortableGit/pa"，而 /f、/p 这类参数一旦被改写，
 * 签名会静默失败或签错文件。因此所有调用都必须带上禁用转换的环境变量。
 */
const signtoolEnv = { ...process.env, MSYS_NO_PATHCONV: "1", MSYS2_ARG_CONV_EXCL: "*" };

for (const file of targets) {
	const algorithms = single ? ["sha256"] : ["sha1", "sha256"];
	for (const algorithm of algorithms) {
		let signed = false;
		let lastError = "";
		for (const server of TIMESTAMP_SERVERS) {
			try {
				signOne(file, algorithm, server);
				console.log(`[sign] ${algorithm.toUpperCase()} 签名成功（时间戳 ${server}）  ${file}`);
				signed = true;
				break;
			} catch (error) {
				lastError = (error.stderr?.toString() ?? error.message).slice(0, 200);
			}
		}
		if (!signed) {
			console.error(`[sign] ${algorithm.toUpperCase()} 签名失败：${file}`);
			console.error(lastError.trim());
			process.exit(1);
		}
	}
}

// ---------------------------------------------------------------------------
// 验签：不能只看退出码，要确认签名真的落在文件里
// ---------------------------------------------------------------------------

console.log("");
	for (const file of targets) {
		try {
			const output = execFileSync(
				signtool,
				["verify", "/pa", "/all", file],
				{ stdio: "pipe", encoding: "utf8", env: signtoolEnv },
			);
			const ok = /Successfully verified/i.test(output);
			console.log(`[sign] 验签 ${ok ? "通过" : "可疑"}  ${file}`);
			if (!ok) console.log(output.trim());
		} catch (error) {
			const text = (error.stdout?.toString() ?? "") + (error.stderr?.toString() ?? "");
			console.error(`[sign] 验签失败  ${file}`);
			console.error(text.trim());
			// 0x800B010A = CERT_E_CHAINING，根 CA 未受信任。
			// 这是自建 CA 的预期状态，给出可执行指引而不是让流水线莫名失败。
			if (/0x800B010A|not trusted by the trust provider/i.test(text)) {
				console.error("");
				console.error("[sign] 原因：自建根 CA 尚未安装到受信任根存储。");
				console.error("[sign] 处理：在 PowerShell 里执行");
				console.error(`[sign]   ${join(root, "signing", "install-ca.ps1")}`);
				console.error("[sign] 或改用商业证书（OV/EV / Azure Trusted Signing）。");
			}
			process.exit(1);
		}
	}

// 记录签名指纹，便于发布时核对是否为同一证书签出。
try {
	const details = execFileSync(signtool, ["verify", "/pa", "/v", targets[0]], {
		stdio: "pipe",
		encoding: "utf8",
		env: signtoolEnv,
	});
	const thumb = /Thumbprint:\s*([0-9a-fA-F]+)/i.exec(details) ?? /SHA1 hash:\s*([0-9a-fA-F]+)/i.exec(details);
	console.log("");
	console.log(`[sign] 证书指纹：${thumb ? thumb[1] : "（未能解析）"}`);
	const meta = JSON.parse(readFileSync(join(root, "signing", "signing-meta.json"), "utf8"));
	console.log(`[sign] 证书主体：${meta.subject}`);
	console.log(`[sign] 到期时间：${meta.expiresAt}（剩 ${meta.daysLeft} 天）`);
} catch {
	/* 指纹解析失败不影响签名结果 */
}
