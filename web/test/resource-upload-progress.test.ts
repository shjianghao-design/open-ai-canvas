import { expect, test } from "bun:test";
import type { AxiosProgressEvent } from "axios";
import { apiClient } from "../src/services/api/request";
import { uploadResourceFile } from "../src/services/api/resources";

// 上传链路按体积二选一（与上游 1.8.7.2 一致）：
//   ≤50MB（含 0 字节）→ 一次性 multipart POST /resources；
//   >50MB → 分片会话（POST /resources/uploads → 逐片 PUT → complete）。
// 两条路径都用 apiClient 的 adapter 打桩，验证上报口径而不是真实网络。

test("普通 multipart 将传输进度换算为文件字节，总量未知不伪造百分比", async () => {
    const adapter = apiClient.defaults.adapter;
    const progress: number[][] = [];
    try {
        apiClient.defaults.adapter = async (config) => {
            config.onUploadProgress?.({ loaded: 100, total: undefined } as AxiosProgressEvent);
            config.onUploadProgress?.({ loaded: 250, total: 1000 } as AxiosProgressEvent);
            config.onUploadProgress?.({ loaded: 1000, total: 1000 } as AxiosProgressEvent);
            return {
                config,
                status: 200,
                statusText: "OK",
                headers: {},
                data: { code: 0, data: { resource: { id: "upload-test" } } },
            };
        };
        await uploadResourceFile(new Blob([new Uint8Array(400)]), "file", undefined, (loaded, total) => progress.push([loaded, total]));
        // 总量未知的那一次不上报，避免伪造百分比；后两次按 文件体积 × loaded/total 换算。
        expect(progress).toEqual([
            [100, 400],
            [400, 400],
        ]);
    } finally {
        apiClient.defaults.adapter = adapter;
    }
});

test("分片上传按已完成分片累加字节，合并响应返回前不发 100%", async () => {
    const adapter = apiClient.defaults.adapter;
    const chunkSize = 20 * 1024 * 1024;
    // 必须超过 multipart 阈值（50MB）才会走分片链路。
    const size = 51 * 1024 * 1024;
    const progress: number[][] = [];
    let merged = false;
    try {
        apiClient.defaults.adapter = async (config) => {
            let data: unknown;
            if (config.url === "/resources/uploads") {
                data = { uploadId: "session", chunkSize, chunkCount: Math.ceil(size / chunkSize) };
            } else if (config.url?.endsWith("/complete")) {
                expect(progress.at(-1)).toEqual([size, size]);
                merged = true;
                data = { resource: { id: "chunk-test" } };
            } else {
                data = { index: Number(config.url?.split("/").at(-1)) };
            }
            return { config, status: 200, statusText: "OK", headers: {}, data: { code: 0, data } };
        };
        await uploadResourceFile(new Blob([new Uint8Array(size)]), "video", undefined, (loaded, total) => progress.push([loaded, total]));
        // 每片完成才累加一次：20MB、40MB、末片补齐到 51MB。
        expect(progress).toEqual([
            [chunkSize, size],
            [chunkSize * 2, size],
            [size, size],
        ]);
        expect(merged).toBe(true);
    } finally {
        apiClient.defaults.adapter = adapter;
    }
});

test("传输结束不吞掉服务端保存错误", async () => {
    const adapter = apiClient.defaults.adapter;
    try {
        apiClient.defaults.adapter = async (config) => {
            config.onUploadProgress?.({ loaded: 100, total: 100 } as AxiosProgressEvent);
            return { config, status: 200, statusText: "OK", headers: {}, data: { code: 9, msg: "保存失败" } };
        };
        await expect(uploadResourceFile(new Blob(["text"]), "file", undefined, () => {})).rejects.toThrow("保存失败");
    } finally {
        apiClient.defaults.adapter = adapter;
    }
});
