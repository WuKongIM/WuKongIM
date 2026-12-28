#!/usr/bin/env python3
"""Fail-closed publisher from a verified full-qualification Evidence Bundle into docs-site.

Enforces every docs-site publication invariant before modifying any file:
  1. audit-check.json exists and has passed == true (never allows preview override).
  2. env-fingerprint.json exists with profile == "full-qualification".
  3. measured_release_tag is a strict SemVer tag (vX.Y.Z[...]), never "dev" or "unreleased".
  4. All 8 bilingual templates ({index,methodology,results,reproduce}.{mdx,en.mdx}.tmpl) exist
     with exact placeholder parity and valid Fumadocs MDX syntax (no HTML comments, no raw
     GitHub alerts, no unsupported $$ KaTeX blocks, balanced <Callout> tags).
  5. Strict rendering produces zero unresolved {{VAR}} tokens and zero blank bundle values.
  6. Atomically stages and publishes all 8 bilingual MDX pages into
     <docs-site>/content/docs/server/benchmarks/, and optionally registers the bilingual
     benchmarks group idempotently in <docs-site>/lib/navigation.ts (--write-navigation).
"""

from __future__ import annotations

import argparse
import json
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Any

SCRIPT_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPT_DIR.parent.parent
PAGES = ("index", "methodology", "results", "reproduce")
PLACEHOLDER_RE = re.compile(r"\{\{([A-Z0-9_]+)\}\}")
SEMVER_TAG_RE = re.compile(
    r"^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$"
)

NAV_ANCHOR = "      publishedGroup(\n        'architecture',"
BENCHMARKS_NAV_BLOCK = """      publishedGroup(
        'benchmarks',
        '性能基准',
        'Benchmarks',
        '查看公开可复现的多节点云集群性能实测、容量测算公式与 30 分钟复现指南。',
        'Review reproducible multi-node cloud benchmarks, capacity sizing formulas, and 30-minute reproduction steps.',
        [
          publishedPage(
            'methodology',
            '测试方法与零作弊清单',
            'Methodology & No-Cheat Checklist',
            '公开硬件裸测底线、刷盘与多数派约束、开环施压口径及内核双端对账规则。',
            'Discloses bare hardware baselines, durability and quorum rules, open-loop accounting, and kernel cross-verification.',
          ),
          publishedPage(
            'results',
            '分场景实测与拐点分析',
            'Scenario Results & Inflection Analysis',
            '查阅阶梯过载拐点、长连接斜率、十万人群隔离度、AI 流式与节点暴毙恢复（RTO）实测数据。',
            'Inspects overload inflection curves, connection RSS slopes, 100k-group isolation, AI streaming, and hard SIGKILL failover RTO.',
          ),
          publishedPage(
            'reproduce',
            '30 分钟自行复现指南',
            'Reproduce in 30 Minutes',
            '用 4 台云主机在 30 分钟内独立复现官方基准套件并生成防伪对账报告。',
            'Reproduces the official benchmark suite and anti-cheat audit bundle in 30 minutes on 4 cloud hosts.',
          ),
        ],
      ),
"""


def load_json(path: Path) -> dict[str, Any]:
    return json.loads(path.read_text(encoding="utf-8"))


def fail(msg: str, code: int = 3) -> int:
    sys.stderr.write(f"publish-to-docs-site failed: {msg}\n")
    return code


def validate_mdx_document(name: str, text: str, allow_placeholders: bool = False) -> list[str]:
    errs: list[str] = []
    if not text.startswith("---\ntitle:") or "\ndescription:" not in text[:600]:
        errs.append(f"{name}: missing required frontmatter title/description")
    if "<!--" in text:
        errs.append(f"{name}: contains HTML comment <!-- (invalid in Fumadocs MDX)")
    if "> [!" in text:
        errs.append(f"{name}: contains raw GitHub alert syntax (use Fumadocs <Callout>)")
    if "$$" in text:
        errs.append(f"{name}: contains $$ LaTeX math block (unsupported by docs-site remark config)")
    if text.count("<Callout ") != text.count("</Callout>"):
        errs.append(f"{name}: unbalanced <Callout> tags")
    if not allow_placeholders:
        leftover = PLACEHOLDER_RE.findall(text)
        if leftover:
            errs.append(f"{name}: unresolved placeholders {sorted(set(leftover))}")
    return errs


def validate_templates(templates_dir: Path) -> list[str]:
    errs: list[str] = []
    for page in PAGES:
        zh_path = templates_dir / f"{page}.mdx.tmpl"
        en_path = templates_dir / f"{page}.en.mdx.tmpl"
        if not zh_path.is_file():
            errs.append(f"missing template {zh_path.name}")
            continue
        if not en_path.is_file():
            errs.append(f"missing template {en_path.name}")
            continue
        zh_text = zh_path.read_text(encoding="utf-8")
        en_text = en_path.read_text(encoding="utf-8")
        errs.extend(validate_mdx_document(zh_path.name, zh_text, allow_placeholders=True))
        errs.extend(validate_mdx_document(en_path.name, en_text, allow_placeholders=True))
        zh_vars = set(PLACEHOLDER_RE.findall(zh_text))
        en_vars = set(PLACEHOLDER_RE.findall(en_text))
        if zh_vars != en_vars:
            missing_in_en = sorted(zh_vars - en_vars)
            extra_in_en = sorted(en_vars - zh_vars)
            errs.append(f"{page}: zh/en placeholder mismatch missing_in_en={missing_in_en} extra_in_en={extra_in_en}")
        if zh_text.count("```mermaid") != en_text.count("```mermaid"):
            errs.append(f"{page}: Mermaid diagram count mismatch between zh and en templates")
    return errs


def ensure_navigation_registered(nav_path: Path) -> bool:
    if not nav_path.is_file():
        raise RuntimeError(f"navigation file not found: {nav_path}")
    text = nav_path.read_text(encoding="utf-8")
    if "publishedGroup(\n        'benchmarks'," in text:
        return False
    if NAV_ANCHOR not in text:
        raise RuntimeError(f"could not locate server domain anchor in {nav_path}")
    updated = text.replace(NAV_ANCHOR, BENCHMARKS_NAV_BLOCK + NAV_ANCHOR, 1)
    tmp = nav_path.with_suffix(nav_path.suffix + ".tmp")
    tmp.write_text(updated, encoding="utf-8")
    tmp.replace(nav_path)
    return True


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Publish verified full-qualification benchmark bundle to docs-site.")
    parser.add_argument("--bundle-dir", required=True, help="Verified public benchmark Evidence Bundle directory")
    parser.add_argument("--docs-site-dir", default=str(REPO_ROOT / "docs-site"), help="Target docs-site directory")
    parser.add_argument(
        "--templates-dir",
        default=str(REPO_ROOT / "configs" / "wkbench" / "public-suite" / "templates"),
        help="Directory holding the 8 bilingual .tmpl files",
    )
    parser.add_argument("--write-navigation", action="store_true", help="Idempotently register benchmarks group in docs-site/lib/navigation.ts")
    parser.add_argument("--allow-missing-optional-na", action="store_true", help="Allow omitted optional interference cells to render explicitly as N/A")
    parser.add_argument("--check-only", action="store_true", help="Validate bundle and rendered MDX without writing to docs-site")
    args = parser.parse_args(argv)

    bundle_dir = Path(args.bundle_dir)
    docs_site_dir = Path(args.docs_site_dir)
    templates_dir = Path(args.templates_dir)

    # 1. Fail-closed audit verification.
    audit_path = bundle_dir / "audit-check.json"
    if not audit_path.is_file():
        return fail("missing audit-check.json (run audit-bundle.py first)")
    audit = load_json(audit_path)
    if audit.get("passed") is not True:
        return fail(f"audit-check.json did not pass (verdict={audit.get('verdict')}, failures={audit.get('failures')})")

    # 2. Fail-closed profile & literal SemVer release tag checks.
    env_path = bundle_dir / "env-fingerprint.json"
    if not env_path.is_file():
        return fail("missing env-fingerprint.json")
    env = load_json(env_path)
    profile = str(env.get("profile", "")).strip()
    if profile != "full-qualification":
        return fail(f"refusing to publish profile {profile!r}; docs-site requires 'full-qualification'")
    tag = str(env.get("measured_release_tag", "")).strip()
    if not SEMVER_TAG_RE.match(tag):
        return fail(f"measured_release_tag {tag!r} is not a strict SemVer release tag (expected vX.Y.Z)")

    # 3. Validate all 8 bilingual templates upfront.
    tmpl_errs = validate_templates(templates_dir)
    if tmpl_errs:
        return fail("template contract violations:\n  - " + "\n  - ".join(tmpl_errs))

    # 4. Strictly render all 8 files into an isolated staging directory first.
    stage_root = Path(tempfile.mkdtemp(prefix="wk-docs-publish-"))
    try:
        stage_docs = stage_root / "benchmarks"
        render_cmd = [
            "python3",
            str(SCRIPT_DIR / "render-public-report.py"),
            "--bundle-dir",
            str(bundle_dir),
            "--templates-dir",
            str(templates_dir),
            "--render-docs-dir",
            str(stage_docs),
            "--strict-placeholders",
        ]
        if args.allow_missing_optional_na:
            render_cmd.append("--allow-missing-optional-na")
        proc = subprocess.run(render_cmd, capture_output=True, text=True, check=False)
        if proc.returncode != 0:
            return fail(f"strict rendering failed (exit={proc.returncode}): {proc.stderr.strip() or proc.stdout.strip()}")

        bv_path = bundle_dir / "bundle-values.json"
        if not bv_path.is_file():
            return fail("missing bundle-values.json after rendering")
        bvals = load_json(bv_path)
        blank_keys = sorted(k for k, v in bvals.items() if not str(v).strip())
        if blank_keys:
            return fail(f"blank values in bundle-values.json: {blank_keys}")

        expected_files = [f"{p}.{ext}" for p in PAGES for ext in ("mdx", "en.mdx")]
        render_errs: list[str] = []
        for fname in expected_files:
            fpath = stage_docs / fname
            if not fpath.is_file():
                render_errs.append(f"missing rendered file {fname}")
                continue
            render_errs.extend(validate_mdx_document(fname, fpath.read_text(encoding="utf-8"), allow_placeholders=False))
        if render_errs:
            return fail("rendered MDX contract violations:\n  - " + "\n  - ".join(render_errs))

        if args.check_only:
            print(f"publish check passed: {len(expected_files)} bilingual MDX files verified for {tag}")
            return 0

        # 5. Atomically write verified files into docs-site/content/docs/server/benchmarks/.
        target_dir = docs_site_dir / "content" / "docs" / "server" / "benchmarks"
        target_dir.mkdir(parents=True, exist_ok=True)
        for fname in expected_files:
            src = stage_docs / fname
            dst = target_dir / fname
            tmp_dst = dst.with_suffix(dst.suffix + ".tmp")
            shutil.copyfile(src, tmp_dst)
            tmp_dst.replace(dst)

        nav_changed = False
        if args.write_navigation:
            nav_changed = ensure_navigation_registered(docs_site_dir / "lib" / "navigation.ts")

        print(
            f"published {len(expected_files)} verified bilingual MDX pages for {tag} into {target_dir}"
            + (" (updated lib/navigation.ts; run `cd docs-site && bun run navigation:write && bun run verify`)" if nav_changed else "")
        )
        return 0
    except Exception as exc:
        return fail(str(exc))
    finally:
        shutil.rmtree(stage_root, ignore_errors=True)


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
