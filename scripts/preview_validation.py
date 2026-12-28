"""Recompute local validation from raw, pinned preview records. Never run the submitted program."""
from __future__ import annotations

import argparse
from hashlib import sha256
from html import escape
import json
from pathlib import Path
import re
import runpy
from types import SimpleNamespace

ROOT = Path(__file__).resolve().parents[1]
DRILLS = runpy.run_path(str(ROOT / "eval/guestcheck/review.py"))
KIT = DRILLS["KIT"]
LAB = runpy.run_path(str(ROOT / "eval/capacity/summarize-acceptance.py"))
read = KIT["local"]
check = KIT["require"]
WINDOWS = "windows/amd64"
TARGETS = (WINDOWS, "linux/amd64", "linux/arm64")
PHASES = ("steady", "burst", "after_burst")
TITLES = {"managed": "三角色整站恢复", "split": "双节点重新接入", "cold": "双节点冷恢复"}


def digest(raw):
    return sha256(raw).hexdigest()


def write_json(value):
    return (json.dumps(value, sort_keys=True, indent=2, allow_nan=False) + "\n").encode("ascii")


def clean_file(path, limit):
    meta = path.lstat()
    check(not path.is_symlink() and not getattr(meta, "st_file_attributes", 0) & 1024 and meta.st_nlink == 1)
    return read(path.parent, path.name, limit)


def recovery(kit, records, pin, manifest, seconds):
    result = DRILLS["review"](kit, pin, records, "all", seconds)
    check(result["source_sha256"] == manifest["source_sha256"] and
          result["control_schema"] == manifest["control_schema"] and
          result["checksums_sha256"] == pin and result["outage_seconds"] == seconds and
          result["all_packaged_targets"] is True and result["validated_drill_reports"] == 9 and
          result["production_approved"] is False and result["signed"] is False)
    platforms = {item["target"]: item for item in result["platforms"]}
    check(len(result["platforms"]) == len(TARGETS) and platforms.keys() == set(TARGETS))
    for name, item in platforms.items():
        check(item["binary_sha256"] == manifest["targets"][name]["sha256"] and
              len(item["drills"]) == len(TITLES) and {r["mode"] for r in item["drills"]} == TITLES.keys())
        for drill in item["drills"]:
            check(drill["report"]["passed"] is True and drill["report"]["binary_sha256"] == item["binary_sha256"])
    return result


def check_same_build(short, long):
    for target in TARGETS:
        before, after = (next(p for p in r["platforms"] if p["target"] == target) for r in (short, long))
        check(before["binary_sha256"] == after["binary_sha256"])
        if target != WINDOWS:
            check(before["matrix"] == after["matrix"])
        # Short and timed attempts must have their own transcripts and results.
        for key in ("report_sha256", "log_sha256"):
            check(len({d[key] for p in (before, after) for d in p["drills"]}) == 6)


def capacity(records, binary, lab, lab_pin, manifest):
    pin = manifest["targets"][WINDOWS]["sha256"]
    check(KIT["HEX"].fullmatch(lab_pin) and digest(clean_file(binary, KIT["MAX_ARCHIVE"])) == pin)
    check(digest(clean_file(lab, KIT["MAX_ARCHIVE"])) == lab_pin)
    runs = [records / "capacity" / str(i) for i in (1, 2, 3)]
    for folder in runs:
        check(clean_file(folder / "shell-exit", 32).strip() == b"0")
        status = KIT["strict_json"](clean_file(folder / "status.json", 64 << 10))
        check(status["latency_scope"] == "all_phases" and status["replica_fault_mode"] == "private_acl_check_failed")
    result = LAB["summarize"](SimpleNamespace(
        all_phases=True, binary=binary, capacity=lab, runs=runs))
    check(result["passed"] is True and result["binary_sha256"] == pin and result["capacity_sha256"] == lab_pin and
          result["run_count"] == 3 and result["latency_scope"] == "all_phases" and
          result["p99_budget_ms"] == 500 and result["replica_fault_mode"] == "private_acl_check_failed")
    return result


def regression(stage, records, manifest, race):
    suite = runpy.run_path(str(ROOT / "eval/clientcheck/suite.py"))["suite"]
    root = records / "windows-amd64" / ("race" if race else "full")
    check(clean_file(root / "exit.txt", 32).strip() == b"0")
    report = suite(stage, manifest["source_sha256"], WINDOWS, root / "test.jsonl", 0, race)
    client = report["clients"]
    check(report["verified"] is True and report["race"] is race and
          client["verified"] is True and client["target"] == WINDOWS and client["scope"] == "all" and
          client["source_sha256"] == manifest["source_sha256"] and client["go_version"] == manifest["go"])
    return report


def summarize(args):
    raw = clean_file(args.directory / "PREVIEW.json", 16 << 10)
    manifest = KIT["strict_json"](raw)
    KIT["verify_manifest"](manifest)
    binding = KIT["verify"](args.directory, args.checksums_sha256)
    check(binding["source_sha256"] == manifest["source_sha256"] and
          raw == clean_file(args.directory / "PREVIEW.json", 16 << 10))
    capture = KIT["strict_json"](clean_file(args.stage / "capture.json", 4096))
    check(all(capture[k] == manifest[k] for k in ("base_commit", "source_sha256", "files")))
    tests = [regression(args.stage, args.records, manifest, race) for race in (False, True)]
    check(tests[0]["clients"]["log_sha256"] != tests[1]["clients"]["log_sha256"])
    check(tests[0]["historical_binaries"] == tests[1]["historical_binaries"])
    short, long = (recovery(args.directory, args.records, args.checksums_sha256, manifest, s) for s in (40, 1800))
    check_same_build(short, long)
    load = capacity(args.records, args.binary, args.capacity, args.capacity_sha256, manifest)
    return {
        "format": "sahara-local-preview-validation-v1", "signed": False, "production_approved": False,
        "scope": "synthetic_loopback", "checksums_sha256": args.checksums_sha256,
        "manifest": manifest, "go": tests, "rehearsal": short, "long": long, "capacity": load,
    }

def table(caption, headings, values, numeric=()):
    titles = "".join(f'<th scope="col">{escape(h)}</th>' for h in headings)
    rows = []
    for row in values:
        cols = []
        for i, (name, value) in enumerate(zip(headings, row, strict=True)):
            cls = ' class="num"' if i in numeric else ""
            cols.append(f'<td data-label="{escape(name)}"{cls}>{escape(str(value))}</td>')
        rows.append("<tr>" + "".join(cols) + "</tr>")
    return (f"<table><caption>{escape(caption)}</caption><thead><tr>{titles}</tr></thead>"
            f"<tbody>{''.join(rows)}</tbody></table>")


def drill_rows(inputs):
    for target in TARGETS:
        record = next(r for r in inputs["platforms"] if r["target"] == target)
        for mode, name in TITLES.items():
            report = next(d["report"] for d in record["drills"] if d["mode"] == mode)
            if mode == "managed":
                count = report["durable_before_restore"]
                offline, rto = report["outage_before_recovery_ms"], report["restore_start_to_reconciled_ms"]
                missing, duplicates = report["missing_durable"], report["duplicate_events"]
            else:
                count = sum(row["persisted_ids"] for row in report["nodes"])
                offline, rto = report["center_offline_ms"], report["restart_to_new_events_verified_ms"]
                missing, duplicates = report["rpo_missing_persisted_ids"], report["duplicate_rows"]
            yield target, name, count, offline, rto, missing, duplicates


def drill_table(data):
    return table(f"{data['outage_seconds']} 秒目标中断 · 计时单位为秒，积压和差异单位为条",
                 ("平台", "恢复方式", "积压", "实际中断", "恢复用时", "缺失", "重复"),
                 [(p, mode, n, f"{held/1000:.3f}", f"{rto/1000:.3f}", missing, dup)
                  for p, mode, n, held, rto, missing, dup in drill_rows(data)], range(2, 7))


def render(data, fingerprint):
    import base64
    layout = (ROOT / "scripts/preview-validation.html").read_text(encoding="utf-8")
    manifest = data["manifest"]
    style, = re.findall(r"<style>(.*?)</style>", layout, re.DOTALL)
    short, long = data["rehearsal"], data["long"]
    drills = list(drill_rows(long))
    backlog, missing, duplicate = (sum(r[i] for r in drills) for i in (2, 5, 6))
    load, tests = data["capacity"], data["go"]
    high = max(load["worst"][k + "_p99_ms"] for k in PHASES)
    clients = tests[0]["clients"]
    cards = [
        ("30 分钟中断", f"{len(drills)} 次", "3 个平台分别执行 3 个场景"),
        ("中断期间持久接纳", f"{backlog:,} 条", f"对账缺失 {missing} 条，重复 {duplicate} 条"),
        ("三轮中最高的阶段 P99", f"{high:.2f} ms", "含高峰和前后两个常态阶段"),
    ]
    capacity_rows, phases = [], []
    for item in load["runs"]:
        metrics = item["metrics"]
        label = f'第 {item["index"]} 轮'
        stats = []
        for phase, title in zip(PHASES, ("常态", "高峰", "回落"), strict=True):
            value = metrics[phase + "_p99_ms"]
            stats.append(f'<div class="stat"><span>{title}</span><strong>{value:.2f} ms</strong>'
                         f'<meter aria-label="{label}{title} P99 毫秒" min="0" max="500" value="{value}"></meter></div>')
        phases.append(f'<div class="measure"><h3>{label}</h3>{"".join(stats)}</div>')
        capacity_rows.append((label, f'{metrics["burst_confirmed"]:,}', f'{metrics["burst_max_ms"]:.2f}',
                              f'{metrics["replayed"]:,}', f'{metrics["active_recovery_ms"]/1000:.3f}'))
    suite_rows = []
    for s in tests:
        counts = s["counts"]
        suite_rows.append(("竞态检查" if s["race"] else "普通回归", s["packages"],
                           counts["pass"], counts["skip"], counts["fail"], s["clients"]["counts"]["pass"]))
    skips = sorted({name for item in tests for name in item["skips"]})
    history = [("19 · 配对分支" if key == "19_alt" else "19 · 撤销分支" if key == "19" else key, digest)
               for key, digest in sorted(tests[0]["historical_binaries"].items())]
    matrix = []
    for platform in long["platforms"]:
        if "matrix" in platform:
            m = platform["matrix"]
            matrix.append(f'<div class="box"><h3>{escape(platform["target"])}</h3>'
                          f'{len(m["tests"])} 项系统测试通过<br><small>'
                          f'内核 {escape(m["environment"]["kernel"])} · 耗时 {m["elapsed_seconds"]:.1f} 秒<br>'
                          f'{escape(m["environment"]["kernel_options"])}</small></div>')
    checks = [(r["package"], r["test"], " · ".join(f"{k} {v}" for k, v in sorted(r["versions"].items())))
              for r in clients["checks"]]
    ids = [("总校验表 SHA-256", data["checksums_sha256"]),
           ("源清单 SHA-256", manifest["source_sha256"]),
           ("基线提交，另含本地改动", manifest["base_commit"])]
    ids += [(target + " · 程序 SHA-256", manifest["targets"][target]["sha256"]) for target in TARGETS]
    ids += [("验收数据 evidence.json · SHA-256", fingerprint)]
    fields = {
        "STYLE": base64.b64encode(sha256(style.encode("utf-8")).digest()).decode("ascii"),
        "VERSION": escape(manifest["version"]) + f' · 预览 {manifest["preview"]}',
        "SCHEMA": str(manifest["control_schema"]), "COMPILER": escape(manifest["go"]),
        "CARDS": "".join(f"<section><h3>{a}</h3><strong>{b}</strong><small>{c}</small></section>" for a,b,c in cards),
        "LONG": drill_table(long), "SHORT": drill_table(short), "PHASES": "".join(phases),
        "CAPACITY": table("同时核对高峰确认、长尾与恢复情况", ("轮次", "高峰确认数", "高峰最慢响应（毫秒）", "补传条数", "恢复到对账（秒）"),
                          capacity_rows, range(1, 5)),
        "SUITES": table("Windows amd64 · 与同一源清单匹配", ("回归", "包总数", "通过", "跳过", "失败", "其中客户端检查"),
                        suite_rows, range(1, 6)),
        "SKIPS": ("<details><summary>展开跳过项的名称</summary><ul>" +
                  "".join(f"<li><code>{escape(v)}</code></li>" for v in skips) + "</ul></details>") if skips else "",
        "MATRIX": "".join(matrix), "CLIENTS": table("普通构建的本机兼容记录", ("包", "测试", "客户端与版本"), checks),
        "HISTORY": table("两轮回归使用的历史程序", ("控制库", "程序 SHA-256"), history),
        "PINS": "".join(f"<dt>{escape(key)}</dt><dd><code>{escape(value)}</code></dd>" for key, value in ids),
    }
    check(set(re.findall("@@([A-Z_]+)@@", layout)) == set(fields))
    return re.sub("@@([A-Z_]+)@@", lambda m: fields[m[1]], layout).encode("utf-8")

def package(result):
    raw = write_json(result)
    artifacts = {"evidence.json": raw, "index.html": render(result, digest(raw))}
    artifacts["SHA256SUMS"] = "".join(
        f"{digest(data)}  {name}\n" for name, data in sorted(artifacts.items())).encode("ascii")
    return artifacts


def publish(where, artifacts, verify=False):
    if verify:
        check(not where.is_symlink() and {p.name for p in where.iterdir()} == artifacts.keys())
        for name, expected in artifacts.items():
            check(clean_file(where / name, len(expected)) == expected)
    else:
        where.mkdir(mode=0o700, exist_ok=False)
        for name, data in artifacts.items():
            with (where / name).open("xb") as output:
                output.write(data)
        publish(where, artifacts, True)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    for key in ("directory", "stage", "records", "binary", "capacity"):
        parser.add_argument("--" + key, type=Path, required=True)
    for key in ("checksums-sha256", "capacity-sha256"):
        parser.add_argument("--" + key, required=True)
    dest = parser.add_mutually_exclusive_group(required=True)
    dest.add_argument("--output", type=Path)
    dest.add_argument("--verify-report", type=Path)
    args = parser.parse_args()
    try:
        folder = args.output or args.verify_report
        for inputs in (args.directory, args.stage, args.records):
            check(not folder.resolve().is_relative_to(inputs.resolve()))
        records = summarize(args)
        files = package(records)
        publish(folder, files, args.verify_report is not None)
        print(json.dumps({"scope": records["scope"], "report_checksums_sha256": digest(files["SHA256SUMS"]),
                          "matched": True, "production_approved": False}))
    except Exception:
        parser.exit(1, "No verified report. Check the pinned kit, frozen stage, both Go logs, all drill records, "
                       "three load runs and the report directory. See docs/local-preview.zh-CN.md.\n")


if __name__ == "__main__":
    main()
