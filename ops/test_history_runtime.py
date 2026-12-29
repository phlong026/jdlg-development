"""Match the fixed bug-history census against Go JSON, Node TAP and unittest logs.

Run via unittest for parser tests, or as a CLI to print a per-commit TSV.
This measures observed historical *names*, never assertion or behaviour coverage.
"""
import argparse
import csv
import json
import sys
import unittest
from collections import Counter, defaultdict
from pathlib import Path

from audit_bug_history import KEYWORDS, LEDGER, added_names, git, history, is_test, module, test_name as declaration

TIP = "6aa9bd9d3b91b9961a76e15173b8845384685a25"
NODE = {"miniprogram": "mini", "background": "admin", "service": "web"}
PYTHON = {"service/designproposalpdf": "pdf", "ops": "ops",
          "ops/content-capture": "capture", "ops/phase3-release": "release",
          "ops/storage-audit": "storage", "service/reportpdf": "report"}
STATES = ("pass", "fail", "skip", "missing", "ambiguous", "unseen")


def key(path, name):
    file = Path(path)
    if file.suffix == ".go":
        return str(file.parent), name
    if file.suffix == ".py":
        return PYTHON.get(str(file.parent), "unsupported") + "/" + file.stem, name
    if file.suffix in {".js", ".mjs"}:
        return NODE.get(file.parts[0], "unsupported"), name
    return "unsupported", name


def tap(lines, suite):
    completed = False
    for line in lines:
        if line.startswith("# duration_ms "):
            completed = True
        if not line.startswith(("ok ", "not ok ")):  # only top-level tests
            continue
        head, sep, title = line.partition(" - ")
        if sep and head.split()[-1].isdigit():
            status = "pass" if line.startswith("ok ") else "fail"
            for marker in (" # SKIP", " # TODO"):
                if marker in title:
                    title, status = title.partition(marker)[0], "skip"
            yield (suite, title.replace(r"\#", "#")), status
    if not completed:
        raise ValueError("TAP 日志未结束 " + suite)


def go(lines):
    pending = set()
    for line in lines:
        if not line.startswith("{"):
            continue
        event = json.loads(line)
        name = event.get("Test")
        if event["Action"] == "start":
            pending.add(event["Package"])
        if not name and event["Action"] in ("pass", "fail", "skip"):
            pending.discard(event["Package"])
        if name and "/" not in name and event["Action"] in ("pass", "fail", "skip"):
            yield (event["Package"], name), event["Action"]
    if pending:
        raise ValueError("Go 日志未结束 " + str(sorted(pending)))


def python(lines, suite):
    completed = False
    tests = []
    failed = set()
    for line in lines:
        if line == "OK" or line.startswith(("OK (", "FAILED (")):
            completed = True
        # With a failed subTest, unittest -v can leave the parent result
        # blank, print the next test on the same line and report the failure
        # only in the traceback header. Count the parent once in either case.
        if line.startswith(("ERROR: test_", "FAIL: test_")):
            name, _, detail = line.partition(": ")[2].partition(" (")
            failed.add((detail.partition(")")[0], name))
        parts = line.split(" ... ")
        for declaration, result in zip(parts, parts[1:]):
            name, _, klass = declaration.partition(" (")
            if not name.startswith("test_") or not klass.endswith(")"):
                continue
            tests.append((klass[:-1], name, result))
    if not completed:
        raise ValueError("unittest 日志未结束 " + suite)
    for klass, name, result in tests:
        if (klass, name) in failed or result in {"ERROR", "FAIL", "unexpected success"}:
            status = "fail"
        elif result.startswith(("skipped", "expected failure")):
            status = "skip"
        elif result == "ok":
            status = "pass"
        else:
            continue
        yield (suite + "/" + klass.partition(".")[0], name), status


def runtime(base, node_only=False):
    events = defaultdict(list)
    suites = NODE.values() if node_only else ["go", *NODE.values(), *PYTHON.values()]
    for suite in suites:
        log = Path(str(base) + "-" + suite + ".log")
        with log.open(encoding="utf-8") as stream:
            lines = (line.rstrip("\r\n") for line in stream)
            if suite == "go":
                rows = go(lines)
            elif suite in NODE.values():
                rows = tap(lines, suite)
            else:
                rows = python(lines, suite)
            before = len(events)
            for ident, state in rows:
                events[ident].append(state)
            if before == len(events):
                raise ValueError("未读到测试结果 " + log.name)
    return events


def sections(files):
    if not files:
        return
    # All tracked test paths in this snapshot are ASCII, without spaces.
    raw = git("log", "--full-history", "--no-merges", "--no-renames", "--no-ext-diff",
              "--no-textconv", "-U0", "--format=%x00%H%x00", TIP, "--", *sorted(files))
    fields = raw.split("\0")[1:]
    for sha, patch in zip(fields[::2], fields[1::2]):
        for section in patch.split("\ndiff --git ")[1:]:
            path = section.partition("\n")[0].partition(" b/")[2]
            yield sha, path, section


def census(include_all=False):
    if git("rev-parse", "--is-shallow-repository").strip() != "false":
        raise ValueError("需要完整 Git 历史")
    commits = history(TIP)
    manual = {row.split("|")[2].strip(" `") for row in LEDGER.read_text().splitlines() if row.startswith("| H")}
    candidates, files = {}, set()
    for sha, (day, subject, paths) in commits.items():
        flag = "标题" if any(w in subject for words in KEYWORDS.values() for w in words) else "未命中"
        if flag == "未命中" and sha[:8] in manual:
            flag = "既有抽查"
        if flag == "未命中" and not include_all:
            continue
        tests = {p for p, change in paths.items() if is_test(p) and change in {"A", "M"}}
        files.update(tests)
        candidates[sha] = day, ",".join(sorted({module(p) for p in paths})), tests, flag

    # One Git invocation for all historical test changes. Check every expected
    # file against the earlier name-status pass, including files with no marker.
    names, found = defaultdict(set), defaultdict(set)
    for sha, path, section in sections(files):
        if sha in candidates and path in candidates[sha][2]:
            found[sha].add(path)
            names[sha].update((path, n) for n in added_names(section, path))
    for sha, (_, _, expected, _) in candidates.items():
        if expected != found[sha]:
            raise ValueError("历史文件不完整 " + sha)
    return candidates, names


def definitions():
    paths = sorted(p for p in git("ls-tree", "-r", "-z", "--name-only", TIP).split("\0") if is_test(p))
    raw = git("grep", "-z", "-I", "-F", "-e", "test", "-e", "Test", "-e", "it(", "-e", "void ", TIP, "--", *paths)
    seen = set()
    identities = Counter()
    for row in raw.split("\n"):
        file, sep, line = row.partition("\0")
        path = file.partition(":")[2]
        name = declaration(line, path) if sep else None
        if name:
            seen.add((path, name))
            identities[key(path, name)] += 1
    return seen, identities


def state(marker, declarations, events):
    seen, counts = declarations
    if marker not in seen:
        return "missing"
    ident = key(*marker)
    results = events.get(ident, [])
    if counts[ident] != 1 or len(results) > 1:
        return "ambiguous"
    return results[0] if results else "unseen"


def removal_hints(writer, names, seen):
    """An adjacent declaration is a lead for a human, never a coverage match."""
    origins = defaultdict(set)
    for sha, entries in names.items():
        for marker in entries - seen:
            origins[marker].add(sha[:8])
    changes = defaultdict(list)
    affected = {p for p, _ in origins}
    for sha, path, section in sections(affected):
        for hunk in section.split("\n@@ ")[1:]:
            delta = {k: {declaration(line[1:], path) for line in hunk.splitlines()
                         if line.startswith(k)} - {None} for k in ("+", "-")}
            removed = delta["-"] - delta["+"]
            added = delta["+"] - delta["-"]
            for n in removed:
                if (path, n) in origins:
                    adjacent = next(iter(added)) if len(removed) == len(added) == 1 else ""
                    changes[path, n].append((sha[:8], adjacent))

    writer.writerow(["涉及提交", "测试文件", "未定位的旧名", "删除线索", "同段一对一且仍在的名称"])
    for marker in sorted(origins):
        items = changes[marker]
        other = items[0][1] if len(items) == 1 else ""
        if (marker[0], other) not in seen:
            other = ""
        commits = ",".join(sorted(s for s, _ in items))
        writer.writerow([",".join(sorted(origins[marker])), *marker, commits or "—", other or "—"])


def report(args):
    candidates, names = census(args.all)
    declarations = definitions()
    writer = csv.writer(sys.stdout, delimiter="\t", lineterminator="\n")
    if args.gaps:
        return removal_hints(writer, names, declarations[0])
    if args.node:
        for sha in names:
            names[sha] = {m for m in names[sha] if key(*m)[0] in NODE.values()}
    runs = [runtime(path, args.node) for path in args.logs]
    labels = [path.name for path in args.logs]
    markers = set().union(*names.values())
    results = {m: [state(m, declarations, log) for log in runs] for m in markers}
    if args.detail:
        writer.writerow(["提交", "测试文件", "历史静态标记", *labels])
    else:
        writer.writerow(["提交", "日期", "模块", "线索", "新增或修改测试文件数", "新增静态标记",
                         *(label + "_" + s for label in labels for s in STATES)])
    for sha, (day, modules, files, flag) in sorted(candidates.items(), key=lambda it: (it[1][0], it[0]), reverse=True):
        items = sorted(names[sha])
        if args.detail:
            for marker in items:
                writer.writerow([sha[:12], *marker, *results[marker]])
        else:
            counts = [Counter(results[m][i] for m in items) for i in range(len(runs))]
            writer.writerow([sha[:12], day, modules, flag, len(files), len(items),
                             *(c[s] for c in counts for s in STATES)])
    print(f"{len(candidates)} 个提交，{sum(map(len, names.values()))} 条标记，去重后 {len(markers)} 条", file=sys.stderr)
    for i, label in enumerate(labels):
        print(label, dict(Counter(row[i] for row in results.values())), file=sys.stderr)
    if args.check and any(row[-1] == "fail" or (row[0] == "pass" and row[-1] != "pass") for row in results.values()):
        raise SystemExit("末轮有匹配失败，或首轮通过的标记在末轮未通过")


class HistoryRuntimeTests(unittest.TestCase):
    def test_tap_ignores_nested_results_and_separates_skip(self):
        lines = ["    ok 1 - child", r"ok 2 - a - b \#ID", "not ok 3 - failure", "ok 4 - waiting # SKIP reason",
                 "not ok 5 - later # TODO", "# ok 6 - diagnostic", "# duration_ms 123"]
        self.assertEqual(list(tap(lines, "mini")), [
            (("mini", "a - b #ID"), "pass"), (("mini", "failure"), "fail"),
            (("mini", "waiting"), "skip"), (("mini", "later"), "skip")])

    def test_go_distinguishes_packages_and_ignores_children(self):
        rows = [json.dumps(dict(Package=p, Test=n, Action=a)) for p, n, a in [
            ("service/a", "TestX/child", "pass"), ("service/a", "TestX", "fail"),
            ("service/b", "TestX", "skip"), ("service/a", "", "fail")]]
        self.assertEqual(list(go(rows)), [(("service/a", "TestX"), "fail"), (("service/b", "TestX"), "skip")])

    def test_unittest_preserves_module_and_status(self):
        rows = ["test_a (test_foo.Model) ... ok", "test_b (test_foo.Model) ... skipped 'fixture'",
                "test_c (test_bar.Model) ... ERROR", "test_d (test_bar.Model) ... pending", "FAILED (errors=1)"]
        self.assertEqual(list(python(rows, "pdf")), [
            (("pdf/test_foo", "test_a"), "pass"), (("pdf/test_foo", "test_b"), "skip"),
            (("pdf/test_bar", "test_c"), "fail")])

    def test_subtest_error_does_not_hide_parent_or_following_success(self):
        rows = ["test_cover (test_quality.Book) ... test_rooms (test_quality.Book) ... ok",
                "test_plain (test_quality.Book) ... FAIL",
                "ERROR: test_cover (test_quality.Book) (title='second')",
                "ERROR: test_cover (test_quality.Book) (title='third')",
                "FAIL: test_plain (test_quality.Book)", "Ran 3 tests in 2.100s",
                "FAILED (failures=1, errors=2)"]
        self.assertEqual(list(python(rows, "pdf")), [
            (("pdf/test_quality", "test_cover"), "fail"),
            (("pdf/test_quality", "test_rooms"), "pass"),
            (("pdf/test_quality", "test_plain"), "fail")])

    def test_truncated_logs_cannot_pass(self):
        for rows in (tap(["ok 1 - t"], "mini"), go(['{"Package":"service","Action":"start"}']),
                     python(["test_case (test_abc.Model) ... ok"], "pdf")):
            with self.assertRaises(ValueError):
                list(rows)

    def test_ambiguous_or_absent_names_do_not_count_as_passing(self):
        marker = ("miniprogram/tests/old.test.js", "same")
        ident = key(*marker)
        for seen, count, results, expected in [
            (False, 1, ["pass"], "missing"), (True, 1, [], "unseen"),
            (True, 2, ["pass"], "ambiguous"), (True, 1, ["fail", "pass"], "ambiguous"),
            (True, 1, ["pass"], "pass"),
        ]:
            self.assertEqual(state(marker, ({marker} if seen else set(), {ident: count}), {ident: results}), expected)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("logs", type=Path, nargs="*", help="日志前缀，例如 /tmp/run/A /tmp/run/C")
    parser.add_argument("--all", action="store_true", help="另列标题和旧台账均未命中的提交")
    parser.add_argument("--node", action="store_true", help="仅汇总 mini、admin、web 三套 TAP 日志")
    output = parser.add_mutually_exclusive_group()
    output.add_argument("--gaps", action="store_true", help="仅列静态缺口和同段改名线索，无需日志")
    output.add_argument("--detail", action="store_true", help="逐条显示测试名和状态")
    parser.add_argument("--check", action="store_true", help="末轮匹配失败或首轮通过的标记退化时退出 1")
    args = parser.parse_args()
    if (args.gaps and (args.logs or args.check or args.node)) or (not args.gaps and not args.logs):
        parser.error("静态缺口只需 --gaps，核验执行状态必须提供日志前缀")
    report(args)
