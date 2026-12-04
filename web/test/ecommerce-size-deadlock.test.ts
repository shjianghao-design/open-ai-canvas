import { describe, expect, test } from "bun:test";
import { projectImageParameters } from "@/lib/image-parameters";
import { defaultImageCapabilityConfig } from "@/lib/model-capabilities";
import { assertCommerceImageSelection, commerceImageParameters } from "@/pages/ecommerce/workflow";

/** 线上 channel_models.capability_config_json 里 gpt-image-2.6-pro / 2.6-flare 的真实形态。 */
const livePixelPresets = [
    { tier: "1k", ratio: "1:1", size: "1024x1024" },
    { tier: "1k", ratio: "16:9", size: "1824x1024" },
    { tier: "1k", ratio: "4:3", size: "1360x1024" },
    { tier: "1k", ratio: "3:4", size: "1024x1360" },
    { tier: "2k", ratio: "1:1", size: "2048x2048" },
    { tier: "2k", ratio: "3:4", size: "1728x2304" },
    { tier: "4k", ratio: "1:1", size: "2880x2880" },
];

function liveProfile() {
    const base = defaultImageCapabilityConfig("openai-image", "gpt-image-2.6-pro");
    // size 字段只有 binding/encoding，没有 values —— 这正是线上配置的真实写法。
    return projectImageParameters({ ...base, size: { ...base.size, presets: livePixelPresets, default: "auto", values: [] } }, [
        { name: "size", label: "画幅 / 尺寸", type: "string", binding: "aspectRatio", encoding: "pixels" },
        { name: "imageResolution", label: "分辨率", type: "string", values: ["auto", "1k", "2k", "4k"], default: "1k" },
    ]);
}

describe("电商画幅死锁", () => {
    test("size 只声明 binding 时，候选值来自 presets 而不是空数组", () => {
        const profile = liveProfile();
        expect(profile.size.values.length).toBeGreaterThan(0);
        expect(profile.size.values).toContain("1024x1024");
        expect(profile.size.allowCustom).toBe(false);
    });

    test("默认画幅落在候选值内，不会退化成不可提交的自动值", () => {
        const profile = liveProfile();
        expect(profile.size.values).toContain(profile.size.default);
    });

    test("自动画幅按平台建议解析后可以通过校验", () => {
        const profile = liveProfile();
        expect(() => assertCommerceImageSelection(profile, "auto", "1k")).not.toThrow();
        // 提交的仍是比例值，像素换算与档位由后端按 presets 完成。
        expect(commerceImageParameters(profile, "auto", "1k").size).toBe("auto");
    });

    test("真实画幅与分辨率组合可以通过校验", () => {
        const profile = liveProfile();
        expect(() => assertCommerceImageSelection(profile, "3:4", "1k")).not.toThrow();
        expect(() => assertCommerceImageSelection(profile, "1024x1360", "1k")).not.toThrow();
    });

    test("超出声明范围的分辨率仍然被拦住", () => {
        const profile = liveProfile();
        expect(() => assertCommerceImageSelection(profile, "1:1", "8k")).toThrow();
    });

    test("自定义尺寸模型不因枚举为空而误报", () => {
        const base = defaultImageCapabilityConfig("openai-image", "gpt-image-2.6-pro");
        const profile = projectImageParameters({ ...base, size: { ...base.size, presets: [], default: "auto", values: [] } }, [{ name: "size", label: "画幅 / 尺寸", type: "string", binding: "aspectRatio", encoding: "pixels" }]);
        expect(profile.size.allowCustom).toBe(true);
        expect(() => assertCommerceImageSelection(profile, "3:4", "1k")).not.toThrow();
    });
});
