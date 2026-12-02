#!/usr/bin/env python3
"""Build a .yingce-plugin package from its source directory.

Mirrors the official catalogue convention:
  documentation == trim(README.md) + "\n\n---\n\n" + trim(docs/interface.md)
and the docs must embed a manifest contract JSON block that is byte-equivalent
to manifest.json (with `documentation` replaced by the placeholder).
"""

import json
import os
import sys
import zipfile

PLACEHOLDER = (
    "<当前插件的完整 documentation，由 README.md 与 docs/interface.md 拼接而成；"
    "为避免 JSON 递归，此处不重复展开正文。>"
)
START = "<!-- YINGCE_MANIFEST_CONTRACT_START -->"
END = "<!-- YINGCE_MANIFEST_CONTRACT_END -->"


def build(src_dir: str, out_path: str) -> None:
    readme_path = os.path.join(src_dir, "README.md")
    docs_path = os.path.join(src_dir, "docs", "interface.md")
    manifest_path = os.path.join(src_dir, "manifest.json")

    readme = open(readme_path, encoding="utf-8").read().strip()
    docs = open(docs_path, encoding="utf-8").read()
    manifest = json.load(open(manifest_path, encoding="utf-8"))

    contract = dict(manifest)
    contract["documentation"] = PLACEHOLDER
    contract_json = json.dumps(contract, ensure_ascii=False, indent=2)

    start = docs.find(START)
    end = docs.find(END)
    if start < 0 or end < start:
        sys.exit("interface.md is missing the manifest contract markers")
    head = docs[: docs.find("```json\n", start) + len("```json\n")]
    tail = docs[docs.find("\n```", len(head)) :]
    docs = head + contract_json + tail

    documentation = readme + "\n\n---\n\n" + docs.strip()
    manifest["documentation"] = documentation
    manifest_bytes = json.dumps(manifest, ensure_ascii=False, indent=2).encode("utf-8")

    with zipfile.ZipFile(out_path, "w", zipfile.ZIP_DEFLATED) as z:
        z.writestr("manifest.json", manifest_bytes)
        z.writestr("README.md", readme.encode("utf-8"))
        z.writestr("docs/interface.md", docs.strip().encode("utf-8"))

    print(f"built {out_path} ({os.path.getsize(out_path)} bytes)")


if __name__ == "__main__":
    src = sys.argv[1] if len(sys.argv) > 1 else "."
    out = sys.argv[2] if len(sys.argv) > 2 else "plugin.yingce-plugin"
    build(src, out)