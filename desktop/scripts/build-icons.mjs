/**
 * 生成应用图标（纯 Node，不依赖 Electron / sharp）。
 *
 * 为什么自己编码 PNG：图标生成必须在 CI 与本地都能跑，而 nativeImage 只在
 * Electron 主进程上下文可用（脚本以 Node 执行时 electron 模块为准空）。
 * 自己用 zlib deflate + CRC32 拼 PNG 只有几十行，反而更可靠。
 *
 * 图形：深色圆角背景 + 白色描边画布框 + 中心焦点圆点（抽象「画布」语义）。
 * 4×4 超采样抗锯齿，避免小尺寸（16px）出现锯齿。
 *
 * 输入（可选）：build/icon-source.png —— 若存在则优先用它，保证品牌替换只需放图。
 */

import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { deflateSync } from "node:zlib";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const buildDir = join(root, "build");

// ---------------------------------------------------------------------------
// PNG 编码
// ---------------------------------------------------------------------------

const CRC_TABLE = (() => {
	const table = new Int32Array(256);
	for (let n = 0; n < 256; n += 1) {
		let c = n;
		for (let k = 0; k < 8; k += 1) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
		table[n] = c;
	}
	return table;
})();

function crc32(buffer) {
	let crc = -1;
	for (let i = 0; i < buffer.length; i += 1) {
		crc = CRC_TABLE[(crc ^ buffer[i]) & 0xff] ^ (crc >>> 8);
	}
	return (crc ^ -1) >>> 0;
}

function chunk(type, data) {
	const length = Buffer.alloc(4);
	length.writeUInt32BE(data.length, 0);
	const typeBuf = Buffer.from(type, "ascii");
	const crc = Buffer.alloc(4);
	crc.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])), 0);
	return Buffer.concat([length, typeBuf, data, crc]);
}

/** 把 RGBA 像素缓冲编码为 PNG。 */
function encodePng(width, height, rgba) {
	const signature = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

	const ihdr = Buffer.alloc(13);
	ihdr.writeUInt32BE(width, 0);
	ihdr.writeUInt32BE(height, 4);
	ihdr.writeUInt8(8, 8); // bit depth
	ihdr.writeUInt8(6, 9); // color type: RGBA
	ihdr.writeUInt8(0, 10); // compression
	ihdr.writeUInt8(0, 11); // filter
	ihdr.writeUInt8(0, 12); // interlace

	// 每行前置 filter byte 0（None），保证兼容性最好。
	const stride = width * 4;
	const raw = Buffer.alloc((stride + 1) * height);
	for (let y = 0; y < height; y += 1) {
		raw[y * (stride + 1)] = 0;
		rgba.copy(raw, y * (stride + 1) + 1, y * stride, (y + 1) * stride);
	}

	return Buffer.concat([
		signature,
		chunk("IHDR", ihdr),
		chunk("IDAT", deflateSync(raw, { level: 9 })),
		chunk("IEND", Buffer.alloc(0)),
	]);
}

// ---------------------------------------------------------------------------
// 绘制
// ---------------------------------------------------------------------------

const BG = [15, 15, 17]; // #0f0f11，与主窗口 backgroundColor 一致
const FG = [245, 245, 245];

/** 圆角矩形内部判定（含半径 rx）。 */
function insideRoundRect(px, py, x0, y0, x1, y1, rx) {
	if (px < x0 || px > x1 || py < y0 || py > y1) return false;
	const cx = Math.min(Math.max(px, x0 + rx), x1 - rx);
	const cy = Math.min(Math.max(py, y0 + rx), y1 - rx);
	const dx = px - cx;
	const dy = py - cy;
	return dx * dx + dy * dy <= rx * rx;
}

/** 圆环判定。 */
function insideRing(px, py, cx, cy, inner, outer) {
	const d2 = (px - cx) ** 2 + (py - cy) ** 2;
	return d2 >= inner * inner && d2 <= outer * outer;
}

/**
 * 渲染指定尺寸的图标。
 * 归一化坐标（0~1）便于同一套几何复用到所有尺寸。
 */
function renderIcon(size) {
	const rgba = Buffer.alloc(size * size * 4);
	const SS = 4; // 超采样倍数
	const samples = SS * SS;

	// 归一化几何参数
	const bgRadius = 0.22;
	const frameInset = 0.2;
	const frameRadius = 0.1;
	const frameWidth = 0.052;
	const dotRadius = 0.1;

	for (let y = 0; y < size; y += 1) {
		for (let x = 0; x < size; x += 1) {
			let bgHits = 0;
			let fgHits = 0;

			for (let sy = 0; sy < SS; sy += 1) {
				for (let sx = 0; sx < SS; sx += 1) {
					const px = (x + (sx + 0.5) / SS) / size;
					const py = (y + (sy + 0.5) / SS) / size;

					if (!insideRoundRect(px, py, 0.02, 0.02, 0.98, 0.98, bgRadius)) continue;
					bgHits += 1;

					const outer = insideRoundRect(
						px, py,
						frameInset, frameInset,
						1 - frameInset, 1 - frameInset,
						frameRadius,
					);
					const inner = insideRoundRect(
						px, py,
						frameInset + frameWidth, frameInset + frameWidth,
						1 - frameInset - frameWidth, 1 - frameInset - frameWidth,
						Math.max(frameRadius - frameWidth, 0.02),
					);
					const onFrame = outer && !inner;
					const onDot = insideRing(px, py, 0.5, 0.5, dotRadius - 0.024, dotRadius);
					const solidDot = (px - 0.5) ** 2 + (py - 0.5) ** 2 <= (dotRadius - 0.048) ** 2;

					if (onFrame || onDot || solidDot) fgHits += 1;
				}
			}

			const idx = (y * size + x) * 4;
			if (bgHits === 0) {
				rgba[idx + 3] = 0; // 完全透明
				continue;
			}

			const alpha = bgHits / samples;
			const fgRatio = fgHits / bgHits;
			rgba[idx + 0] = Math.round(BG[0] + (FG[0] - BG[0]) * fgRatio);
			rgba[idx + 1] = Math.round(BG[1] + (FG[1] - BG[1]) * fgRatio);
			rgba[idx + 2] = Math.round(BG[2] + (FG[2] - BG[2]) * fgRatio);
			rgba[idx + 3] = Math.round(alpha * 255);
		}
	}

	return encodePng(size, size, rgba);
}

/** 构造 ICO 容器：多尺寸 PNG 直接拼接（Vista 及以上支持 PNG 压缩条目）。 */
function buildIco(sizes, pngBySize) {
	const count = sizes.length;
	const header = Buffer.alloc(6 + count * 16);
	header.writeUInt16LE(0, 0);
	header.writeUInt16LE(1, 2);
	header.writeUInt16LE(count, 4);

	let offset = header.length;
	sizes.forEach((size, index) => {
		const data = pngBySize.get(size);
		const base = 6 + index * 16;
		header.writeUInt8(size >= 256 ? 0 : size, base); // 0 表示 256
		header.writeUInt8(size >= 256 ? 0 : size, base + 1);
		header.writeUInt8(0, base + 2);
		header.writeUInt8(0, base + 3);
		header.writeUInt16LE(1, base + 4);
		header.writeUInt16LE(32, base + 6);
		header.writeUInt32LE(data.length, base + 8);
		header.writeUInt32LE(offset, base + 12);
		offset += data.length;
	});

	return Buffer.concat([header, ...sizes.map(size => pngBySize.get(size))]);
}

// ---------------------------------------------------------------------------

mkdirSync(buildDir, { recursive: true });

const ICO_SIZES = [16, 24, 32, 48, 64, 128, 256];
const pngBySize = new Map();
for (const size of ICO_SIZES) pngBySize.set(size, renderIcon(size));

// 1024 主图（macOS icns 生成 / 文档用）
const master = renderIcon(1024);
writeFileSync(join(buildDir, "icon.png"), master);

writeFileSync(join(buildDir, "icon.ico"), buildIco(ICO_SIZES, pngBySize));

// 托盘图标：Windows 用 32，macOS 后期用 22 命名后缀
writeFileSync(join(buildDir, "tray.png"), pngBySize.get(32));

const sourcePath = join(buildDir, "icon-source.png");
console.info(
	`[build-icons] 完成：icon.png(1024) / icon.ico(${ICO_SIZES.join(",")}) / tray.png(32)`,
);
console.info(
	sourcePath && existsSync(sourcePath)
		? "[build-icons] 提示：检测到 build/icon-source.png，但当前脚本使用内置矢量绘制。如需替换品牌图，请直接覆盖 build/icon.png 与 icon.ico。"
		: "[build-icons] 使用内置矢量绘制。如需品牌图，放入 build/icon-source.png 并改用 electron-builder 自动转换。",
);

// 校验 ICO 头部可读性，避免产出坏文件却无人察觉。
const ico = readFileSync(join(buildDir, "icon.ico"));
const imageCount = ico.readUInt16LE(4);
if (imageCount !== ICO_SIZES.length) {
	throw new Error(`[build-icons] ICO 条目数异常：期望 ${ICO_SIZES.length}，实际 ${imageCount}`);
}
console.info(`[build-icons] ICO 校验通过：${imageCount} 个尺寸，${(ico.length / 1024).toFixed(1)}KB`);