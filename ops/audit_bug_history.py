#!/usr/bin/env python3
"""Read fixed Git trees and verify the named regression examples. No network or writes."""
import argparse
import csv
import os
import subprocess
import sys
from collections import Counter, defaultdict
from functools import lru_cache
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
LEDGER = ROOT / "docs/历史缺陷回归台账-20261226.md"
BASE = "f0eeda778a66ce73adfeba3fb59eed0b0e62cd24"
OTHER = "8407e67c3765d7b088bf71f4723657d0fd407c58"
KEYWORDS = {
    "修复": "修复 修正 修补 修掉 修好 修整 纠偏 纠正 修漏 fix: fix( fixup! hotfix bugfix revert".split(),
    "防错": "避免 防止 不再 拦截 拦住 阻止 杜绝 防重 防误 防漏 防串 防丢 防回退 防御".split(),
    "症状": "异常 错误 误判 错位 错配 错乱 失效 失败 无法 不能 缺失 丢失 丢标签 串人 重复 超时 崩溃 闪退 白屏 黑屏 卡死 中断 断线 泄露 越权 回滚 回退 重试 漏掉 拿不到".split(),
}


def git(*args):
    return subprocess.run(
        ["git", "--no-replace-objects", "--literal-pathspecs", *args],
        cwd=ROOT, check=True, stdout=subprocess.PIPE, env={**os.environ, "GIT_NO_LAZY_FETCH": "1"},
    ).stdout.decode("utf-8", errors="replace")


def history(revs):
    # An extra NUL marks each commit header. Paths (including newlines) are never printed.
    raw = git("log", "--no-merges", "--no-renames", "--no-ext-diff", "--no-textconv",
              "--name-status", "-z", "--format=%x00%H%x00%cs%x00%s", revs, "--")
    parts = iter(raw.split("\0")[:-1])
    commits = {}
    for part in parts:
        if not part:
            sha, day, subject = next(parts), next(parts), next(parts).casefold()
            files = {}
            commits[sha] = (day, subject, files)
        else:
            files[next(parts)] = part.strip()
    if len(commits) != int(git("rev-list", "--no-merges", "--count", revs)):
        raise ValueError("提交数与 git rev-list 不一致")
    return commits


def module(path):
    top, _, tail = path.partition("/")
    if top == "service":
        sub = tail.partition("/")[0]
        if sub in {"agent", "route", "model", "tracking", "designproposalpdf", "contentimport"}:
            return "service/" + sub
    if top in {"service", "background", "miniprogram", "customer-management", "ops", "docs", ".github"}:
        return top
    return "other"


def is_test(path):
    name = path.rsplit("/", 1)[-1]
    return (name.endswith(("_test.go", "Test.java", "Tests.java", ".test.js", ".test.ts",
                           ".test.mjs", ".test.cjs", ".spec.js", ".spec.ts"))
            or name.startswith("test_") and name.endswith(".py")
            or name.startswith("test-") and name.endswith(".sh"))


def test_name(line, path):
    """Conservative marker for simple, static declarations, never executable source."""
    line = line.strip()
    prefix, sep, args = line.partition("(")
    if not sep:
        return None
    if path.endswith(".go") and prefix.startswith("func Test") and "*testing.T)" in args:
        return prefix[5:].strip()
    if path.endswith(".py") and prefix.startswith("def test_"):
        return prefix[4:].strip()
    if path.endswith(".java") and prefix.startswith(("public void ", "void ")) and args.startswith(")"):
        return prefix.split()[-1]
    if path.endswith((".js", ".mjs", ".cjs", ".ts")) and prefix in {"test", "it"}:
        args = args.strip()
        if args.startswith(("'", '"')):
            name, _, tail = args[1:].partition(args[0])
            if name and tail.lstrip().startswith((",", ")")):
                return name
    return None


def added_names(patch, path):
    changes = {"+": set(), "-": set()}
    for line in patch.splitlines():
        if line[:1] in changes:
            name = test_name(line[1:], path)
            if name:
                changes[line[0]].add(name)
    return changes["+"] - changes["-"]


@lru_cache(maxsize=None)
def tip_names(tip, path):
    lines = git("show", tip + ":" + path).splitlines()
    return {test_name(line, path) for line in lines} - {None}


def census(sha, files, tip, paths):
    total = retained = 0
    for path, status in files.items():
        if not is_test(path) or status not in {"A", "M"}:
            continue
        patch = git("show", "--no-ext-diff", "--no-textconv", "--no-renames",
                    "--format=", "-U0", sha, "--", path)
        names = added_names(patch, path)
        total += len(names)
        if names and path in paths:
            retained += len(names & tip_names(tip, path))
    return total, retained


def declared(line, marker, path):
    line = line.strip()
    if path.endswith(".go"):
        return line.startswith("func " + marker + "(")
    if path.endswith(".py"):
        return line.startswith("def " + marker + "(")
    if path.endswith(".java"):
        return "void " + marker + "(" in line
    return line.startswith("test(") and marker in line


def verify_cases(commits, prefix, tip):
    cases = defaultdict(list)
    seen = set()
    for row in LEDGER.read_text(encoding="utf-8").splitlines():
        if not row.startswith("| " + prefix):
            continue
        code, rev, _, path, marker, expected = (v.strip().strip("`") for v in row.split("|")[1:-1])
        if code in seen or not code[1:].isdigit():
            raise ValueError("重复或非法案例号 " + code)
        seen.add(code)
        sha, = (key for key in commits if key.startswith(rev))
        if not is_test(path) or commits[sha][2].get(path) not in {"A", "M"}:
            raise ValueError(code + " 原提交未新增或修改指定测试文件")
        patch = git("show", "--no-ext-diff", "--no-textconv", "--no-renames",
                    "--format=", "-U0", sha, "--", path)
        if not any(line.startswith("+") and declared(line[1:], marker, path) for line in patch.splitlines()):
            raise ValueError(code + " 原提交没有新增该测试定义")
        lines = git("show", tip + ":" + path).splitlines()
        hits = [i for i, line in enumerate(lines, 1) if declared(line, marker, path)]
        status = "现存" if len(hits) == 1 else "未匹配"
        if len(hits) > 1 or expected != status:
            raise ValueError(code + " 测试定义不唯一或与台账不符")
        cases[sha].append(code + ("@" + str(hits[0]) if hits else "@未匹配"))
    if not seen:
        raise ValueError("缺少案例 " + prefix)
    return cases


def emit(writer, tip, revs, prefix, show_all):
    commits = history(revs)
    cases = verify_cases(commits, prefix, tip)
    paths = set(git("ls-tree", "-r", "--name-only", "-z", tip).split("\0"))
    counts = Counter()
    for sha, (day, subject, files) in sorted(commits.items(), key=lambda v: (v[1][0], v[0]), reverse=True):
        rules = [key for key, words in KEYWORDS.items() if any(w in subject for w in words)]
        tests = Counter(status for path, status in files.items() if is_test(path))
        mapped = cases.get(sha, [])
        if rules or mapped:
            counts["候选"] += 1
            counts["关键词"] += bool(rules)
            counts["测试新增或修改"] += bool(tests["A"] + tests["M"])
            counts["含测试文件变更"] += bool(tests)
            counts["已抽查提交"] += bool(mapped)
            counts["案例"] += len(mapped)
            counts["现存"] += sum(not x.endswith("未匹配") for x in mapped)
        elif not show_all:
            continue
        if mapped:
            rules.append("人工")
        added, retained = census(sha, files, tip, paths)
        writer.writerow([tip[:8], sha[:12], day, "+".join(rules) or "未命中",
                         ",".join(sorted({module(path) for path in files})),
                         tests["A"], tests["M"], tests["D"], sum(tests.values()) - tests["A"] - tests["M"] - tests["D"],
                         ",".join(mapped) or "待核", added, retained])
    scope = "可达非合并" if tip == BASE else "独有非合并"
    print(tip[:8], scope, len(commits), dict(counts), file=sys.stderr)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--all", action="store_true", help="主基线也列出未命中的提交")
    parser.add_argument("--include-other", action="store_true", help="另列 8407e67c 独有的全部非合并提交")
    args = parser.parse_args()
    if git("rev-parse", "--is-shallow-repository").strip() != "false":
        parser.error("需要完整 Git 历史")
    writer = csv.writer(sys.stdout, delimiter="\t", lineterminator="\n")
    writer.writerow(["基线", "提交", "提交日", "线索", "模块", "测试增", "测试改", "测试删", "测试其他", "案例@基线行", "新增静态标记", "基线同路径同名"])
    emit(writer, BASE, BASE, "H", args.all)
    if args.include_other:
        emit(writer, OTHER, BASE + ".." + OTHER, "X", True)


if __name__ == "__main__":
    main()
