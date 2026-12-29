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
import hashlib
import io
import json
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path
from typing import Any

SCRIPT_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPT_DIR.parent.parent
PAGES = ("index", "methodology", "results", "reproduce")
PLACEHOLDER_RE = re.compile(r"\{\{([A-Z0-9_]+)\}\}")
HEX64_RE = re.compile(r"^[0-9a-f]{64}$")
ARCHIVE_ROW_RE = re.compile(r"^\|\s*\*\*`(v[^`]+)`\*\*\s*\|")
SEMVER_TAG_RE = re.compile(
    r"^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$"
)

NAV_ANCHOR = "      publishedGroup(\n        'architecture',"
BENCHMARKS_NAV_BLOCK = """      publishedGroup(
        'benchmarks',
        '性能基准',
        'Benchmarks',
        '查看阿里云真实集群百万长连接与高吞吐实测、按日活服务器采购清单及 30 分钟复现指南。',
        'Review live Alibaba Cloud 1M-connection & throughput benchmarks, DAU server sizing, and 30-minute reproduction steps.',
        [
          publishedPage(
            'methodology',
            '测试方法与防伪规则',
            'Methodology & Anti-Cheat Rules',
            '一页看清物理隔离云压测拓扑、云盘裸测底线与 6 项机器防作弊硬门禁。',
            'One-page overview of physically isolated cloud topology, fio bare-hardware baselines, and 6 automated anti-cheat gates.',
          ),
          publishedPage(
            'results',
            '分场景实测图表与截图',
            'Scenario Charts & Live Screenshots',
            '直观查阅 3 副本落盘吞吐曲线、百万长连接内存实测、十万人大群隔离度、AI 流式与 kill -9 故障自愈截图。',
            'Visual throughput-latency curves, 1M-connection RAM bars, 100k-member group isolation, AI streaming, and kill -9 failover screenshots.',
          ),
          publishedPage(
            'reproduce',
            '30 分钟自行复现指南',
            'Reproduce in 30 Minutes',
            '用 4 台按量云服务器在 30 分钟内一键复现官方性能报告，或下载历次版本原始防伪证据包。',
            'Reproduce the official cloud benchmark in 30 minutes on 4 pay-as-you-go VMs, or download archived raw Evidence Bundles.',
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


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def verify_published_archive(docs_site_dir: Path, tag: str, bundle_audit_sha256: str) -> str | None:
    archive_name = f"public-bench-{tag}.tar.zst"
    archive_path = docs_site_dir / "public" / "benchmarks" / archive_name
    sidecar_path = docs_site_dir / "public" / "benchmarks" / f"{archive_name}.sha256"
    if not archive_path.is_file():
        return f"missing published archive {archive_path}"
    if not sidecar_path.is_file():
        return f"missing archive checksum sidecar {sidecar_path}"

    sidecar_fields = sidecar_path.read_text(encoding="utf-8").strip().split()
    if len(sidecar_fields) < 2:
        return f"malformed archive checksum sidecar {sidecar_path}"
    want_sha = sidecar_fields[0].lower()
    if not HEX64_RE.match(want_sha):
        return f"invalid sha256 in {sidecar_path}: {want_sha!r}"
    if Path(sidecar_fields[1]).name != archive_name:
        return f"sidecar {sidecar_path} references {sidecar_fields[1]!r}, want {archive_name!r}"

    got_sha = sha256_file(archive_path)
    if got_sha != want_sha:
        return f"archive checksum mismatch for {archive_name}: got {got_sha}, sidecar wants {want_sha}"

    zstd_bin = shutil.which("zstd")
    if not zstd_bin:
        return "cannot inspect .tar.zst archive: zstd executable not found in PATH"
    proc = subprocess.run([zstd_bin, "-dc", str(archive_path)], capture_output=True, check=False)
    if proc.returncode != 0:
        return f"zstd decompress failed for {archive_name}: {proc.stderr.decode('utf-8', errors='replace').strip()}"

    archived_audit_sha: str | None = None
    try:
        with tarfile.open(fileobj=io.BytesIO(proc.stdout), mode="r:") as tf:
            for member in tf.getmembers():
                if not member.isfile():
                    continue
                norm = Path(member.name).as_posix().lstrip("./")
                if norm == "audit-check.json" or norm.endswith("/audit-check.json"):
                    extracted = tf.extractfile(member)
                    if extracted is not None:
                        archived_audit_sha = sha256_bytes(extracted.read())
                        break
    except tarfile.TarError as exc:
        return f"invalid tar stream inside {archive_name}: {exc}"

    if not archived_audit_sha:
        return f"archive {archive_name} does not contain audit-check.json"
    if archived_audit_sha != bundle_audit_sha256:
        return (
            f"archive {archive_name} audit-check.json sha256 ({archived_audit_sha}) "
            f"mismatches bundle audit-check.json ({bundle_audit_sha256})"
        )
    return None


def extract_section4_archive_rows(text: str, exclude_tag: str) -> list[str]:
    lines = text.splitlines()
    in_sec4 = False
    rows: list[str] = []
    seen_tags: set[str] = set()
    for line in lines:
        if line.startswith("## 4."):
            in_sec4 = True
            continue
        if in_sec4 and line.startswith("## "):
            break
        if not in_sec4:
            continue
        m = ARCHIVE_ROW_RE.match(line)
        if m:
            row_tag = m.group(1)
            if row_tag != exclude_tag and row_tag not in seen_tags:
                rows.append(line)
                seen_tags.add(row_tag)
    return rows


def merge_preserved_archive_rows(rendered_text: str, current_tag: str, preserved_rows: list[str]) -> str:
    if not preserved_rows:
        return rendered_text
    lines = rendered_text.splitlines()
    out: list[str] = []
    in_sec4 = False
    inserted = False
    for line in lines:
        if line.startswith("## 4."):
            in_sec4 = True
        elif in_sec4 and line.startswith("## "):
            in_sec4 = False
        out.append(line)
        if in_sec4 and not inserted:
            m = ARCHIVE_ROW_RE.match(line)
            if m and m.group(1) == current_tag:
                out.extend(preserved_rows)
                inserted = True
    trailing = "\n" if rendered_text.endswith("\n") else ""
    return "\n".join(out) + trailing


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
    parser.add_argument("--expected-release-tag", default="", help="Fail closed unless bundle measured_release_tag equals this exact tag")
    parser.add_argument("--expected-binary-sha256", default="", help="Fail closed unless every service node binary_sha256 equals this exact 64-hex digest")
    parser.add_argument("--verify-archive", action="store_true", help="Fail closed unless public/benchmarks/public-bench-<tag>.tar.zst and .sha256 match bundle")
    parser.add_argument("--preserve-archive-history", action="store_true", help="Preserve prior version rows in Section 4 of existing reproduce.{mdx,en.mdx}")
    parser.add_argument("--release-notes-zh", default="", help="Single-line Chinese release notes for Section 4 archive table")
    parser.add_argument("--release-notes-en", default="", help="Single-line English release notes for Section 4 archive table")
    parser.add_argument("--check-only", action="store_true", help="Validate bundle and rendered MDX without writing to docs-site")
    args = parser.parse_args(argv)

    bundle_dir = Path(args.bundle_dir)
    docs_site_dir = Path(args.docs_site_dir)
    templates_dir = Path(args.templates_dir)

    for label, note in (("--release-notes-zh", args.release_notes_zh), ("--release-notes-en", args.release_notes_en)):
        if "\n" in note or "\r" in note or "|" in note:
            return fail(f"{label} must be a single line without '|' characters")

    # 1. Fail-closed audit verification.
    audit_path = bundle_dir / "audit-check.json"
    if not audit_path.is_file():
        return fail("missing audit-check.json (run audit-bundle.py first)")
    audit = load_json(audit_path)
    if audit.get("passed") is not True:
        return fail(f"audit-check.json did not pass (verdict={audit.get('verdict')}, failures={audit.get('failures')})")

    # 2. Fail-closed profile, literal SemVer tag, and release-identity checks.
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

    exp_tag = args.expected_release_tag.strip()
    if exp_tag and tag != exp_tag:
        return fail(f"expected_release_tag mismatch: bundle has {tag!r}, expected {exp_tag!r}")

    exp_bin = args.expected_binary_sha256.strip().lower()
    if exp_bin:
        if not HEX64_RE.match(exp_bin):
            return fail(f"invalid expected_binary_sha256 {exp_bin!r}")
        service_nodes = env.get("service_nodes") or []
        got_bins = {str(n.get("binary_sha256", "")).strip().lower() for n in service_nodes}
        if not service_nodes or got_bins != {exp_bin}:
            return fail(f"expected_binary_sha256 mismatch: bundle nodes have {sorted(got_bins)}, expected {exp_bin}")

    if args.verify_archive:
        archive_err = verify_published_archive(docs_site_dir, tag, sha256_file(audit_path))
        if archive_err:
            return fail(archive_err)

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
        if args.release_notes_zh.strip():
            render_cmd.extend(["--release-notes-zh", args.release_notes_zh.strip()])
        if args.release_notes_en.strip():
            render_cmd.extend(["--release-notes-en", args.release_notes_en.strip()])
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

        target_dir = docs_site_dir / "content" / "docs" / "server" / "benchmarks"
        if args.preserve_archive_history:
            for repro_name in ("reproduce.mdx", "reproduce.en.mdx"):
                existing_repro = target_dir / repro_name
                staged_repro = stage_docs / repro_name
                if existing_repro.is_file() and staged_repro.is_file():
                    preserved = extract_section4_archive_rows(existing_repro.read_text(encoding="utf-8"), exclude_tag=tag)
                    if preserved:
                        merged = merge_preserved_archive_rows(staged_repro.read_text(encoding="utf-8"), tag, preserved)
                        staged_repro.write_text(merged, encoding="utf-8")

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
