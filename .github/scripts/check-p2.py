"""Run the hosted P2 cases, rejecting missing, skipped and repeated results."""
import argparse
from collections import Counter, defaultdict
import json
import os
from pathlib import Path
import subprocess
import sys
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "ops"))
import main_history
from p2_history_coverage import java_results, require


def cases():
    groups = defaultdict(set)
    for line in Path(__file__).with_name("p2-cases.txt").read_text().splitlines():
        group, name = line.split()
        require(name not in groups[group], f"Duplicate case {line}")
        groups[group].add(name)
    sizes = {group: len(names) for group, names in groups.items()}
    require(sizes == {
        "crm": 6, "ops": 41, "ops/template-images": 12,
        "service/agent": 1, "service/contentimport": 14, "service/contentstorage": 1,
        "service/documentpreview": 9, "service/model": 2, "service/route": 71,
        "service/tracking": 31,
    }, f"Review changed P2 case inventory {sizes}")
    return groups


def check_go(lines, groups):
    logs = defaultdict(list)
    runs, passed = Counter(), Counter()
    for line in lines:
        event = json.loads(line)
        package, name, action = event.get("Package"), event.get("Test"), event["Action"]
        require(action not in ("fail", "skip", "build-fail"), f"{action} {package} {name}")
        if package:
            require(package in groups, f"Unexpected Go package {package}")
            logs[package].append(line)
        if name and action in ("run", "pass"):
            (runs if action == "run" else passed)[package, name] += 1
    require(runs == passed, f"Incomplete Go cases {runs - passed}, extra passes {passed - runs}")
    for package, names in groups.items():
        roots = [n for n in names if "/" not in n]
        main_history.go_passes(logs[package], package, roots)
        for name in sorted(names):
            require(passed[package, name] == 1, f"Missing or repeated {package} {name}")
            print("PASS", package, name)


def go(groups):
    for key in ("JDLG_TEMPLATE_VIEWS_MYSQL_TEST_DSN", "JDLG_TEST_MYSQL_DSN", "JDLG_OPEN_MYSQL_DSN", "JDLG_TEMPLATE_TEST_MYSQL_DSN",
                "TEMPLATE_BUDGET_MYSQL_TEST_DSN", "JDLG_WALLET_TEST_MYSQL_DSN", "JDLG_PAYMENT_TEST_MYSQL_DSN"):
        require(os.environ.get(key), f"Missing disposable fixture {key}")
    groups = {k: v for k, v in groups.items() if k.startswith("service/")}
    names = sorted(name for group in groups.values() for name in group if "/" not in name)
    require(all(name.startswith("Test") and name.isalnum() for name in names), "Invalid Go test name")
    # The four-floor replay uses private ZIPs and stays in the separate local replay.
    cmd = ["go", "test", "-mod=readonly", "-race", "-count=1", "-timeout=6m", "-json",
           "-run", "^(" + "|".join(names) + ")$", *groups]
    result = subprocess.run(cmd, cwd=ROOT / "service", stdout=subprocess.PIPE, text=True, timeout=600)
    if result.returncode:
        sys.stderr.write(result.stdout)
        result.check_returncode()
    check_go(result.stdout.splitlines(), groups)


class PassedCases(unittest.TextTestResult):
    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        self.passed = Counter()

    def addSuccess(self, test):
        self.passed[test.id()] += 1
        super().addSuccess(test)


def python(groups):
    for folder in ("ops", "ops/template-images"):
        sys.path.insert(0, str(ROOT / folder))
        modules = sorted({test.split(".")[0] for test in groups[folder]})
        suite = unittest.defaultTestLoader.loadTestsFromNames(modules)
        result = unittest.TextTestRunner(verbosity=2, resultclass=PassedCases).run(suite)
        require(result.wasSuccessful() and not result.skipped and not result.expectedFailures,
                f"Failed or skipped Python cases in {folder}")
        require(result.testsRun == len(result.passed), f"Unfinished or duplicate cases in {folder}")
        for test in groups[folder]:
            require(result.passed[test] == 1, f"Missing Python pass {test}")


def crm(groups, log):
    dashboard = "cn.iyque.phase1.DashboardQueryTest"
    reports = ROOT / "customer-management/phase1/target/surefire-reports"
    results = java_results(reports, log.read_text().splitlines(), [dashboard])
    passed = Counter(name for (_, name), status in results if status == "pass")
    require(passed == Counter(groups["crm"]), "CRM dashboard case mismatch")
    for case in sorted(passed):
        print("PASS", dashboard, case)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="suite", required=True)
    commands.add_parser("go")
    commands.add_parser("python")
    commands.add_parser("crm").add_argument("log", type=Path)
    args = parser.parse_args()
    if args.suite == "crm":
        crm(cases(), args.log)
    elif args.suite == "go":
        go(cases())
    else:
        python(cases())
