"""对照合入前 main 和当前树，逐项核验 118 条旧标记的承接。保留旧分支的独立核验器。"""
import argparse
from collections import defaultdict
from contextlib import contextmanager
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory

import legacy_history as legacy
import main_history_catalog as catalog
import p2_history_coverage as coverage
from p2_history_coverage import read, require, write_rows
import replay_legacy_history as replay
import test_history_runtime as runtime

BASE = '191e823f3ae9d61787e98f3039167b541c3eccba'
IMAGES = catalog.IMAGES
RETAINED = {'8', '11'}
EXPECTED_CHILDREN = {
    'TestImageAttemptsDoNotReplayUnknownOutcome': {
        'capacity', 'truncated', 'disconnected', 'upstream_timeout', 'ambiguous_503', 'empty_success'},
}
HEADER = ['旧名行', '路径', '旧线承接标题', '声明锚点', '主线承接标题', '基准', '基准竞态', '合入后', '合入后竞态']


def bindings(originals, base=False):
    # Keep the original fixed digests, row order, and many-to-one associations.
    return [[n, p, title, anchor, catalog.agent_title(p, IMAGES.get(n, title), base)]
            for n, p, title, anchor, _ in legacy.bindings(legacy.DOCS, originals)]


def declarations(root, originals, links, base):
    files = {}
    def hits(path, title, anchor):
        if path not in files:
            file = root / path
            files[path] = file.read_text().splitlines() if file.is_file() else []
        return sum(runtime.declaration(line, path) == title if anchor == '静态' else line.count(anchor)
                   for line in files[path])

    selected = set()
    for _, path, _, anchor, title in links:
        count = hits(path, title, anchor)
        require(count == 1 or base and not count, f'现行声明缺失或重复 {path} {title}')
        if count:
            selected.add((path, title))
    # Retained cases need their own run, even when the page order changed.
    for _, number, _, path, title, *_ in originals:
        current = catalog.agent_title(path, title, base)
        if current != title:
            require(not hits(path, title, '静态'), f'已替换用例仍有重复声明 {title}')
        count = hits(path, current, '静态')
        require(count == int(number in RETAINED), f'旧名的处置有变 {number} {path} {title}')
        if count:
            selected.add((path, current))
    require(len(selected) == (130 if base else 189), '主线承接用例数量漂移')
    return selected


def status(results):
    require(results == ['pass'], f'缺失、跳过、重复或失败 {results}')
    return 'pass'


def app_passes(lines):
    passed = [s.strip() for s in lines if s.lstrip().startswith('ok ')]
    roots = list(runtime.tap(lines, 'app'))
    names = [key[1] for key, state in roots if state == 'pass']
    require(names and len(names) == len(roots) == len(set(names)), 'TAP 顶层用例缺失、重复或失败')
    require(not any(s.lstrip().startswith('not ok ') for s in lines), 'TAP 失败')
    require(not any(' # SKIP' in s or ' # TODO' in s for s in passed), 'TAP 跳过')
    require([s for s in lines if s.startswith('1..')] == [f'1..{len(names)}'], 'TAP 数目漂移')
    for field in ('tests', 'pass', 'fail', 'cancelled', 'skipped', 'todo'):
        expected = len(passed) if field in ('tests', 'pass') else 0
        require([s for s in lines if s.startswith('# ' + field + ' ')] == [f'# {field} {expected}'],
                'TAP 汇总错误或重复 ' + field)
    return names


def go_passes(lines, package, selected):
    names = replay.go_passes(lines, package, list(selected))
    for parent in selected:
        expected = coverage.CHILDREN.get(parent, set()) | EXPECTED_CHILDREN.get(parent, set())
        require(all(parent + '/' + child in names for child in expected), '缺少 Go 子项 ' + parent)
    return [name for name in names if '/' not in name]


def extended(lines, selected):
    # A regular package pass may contain skipped private tests. Require the real
    # expanded run as well as the independently generated historical drawings.
    groups = defaultdict(dict)
    for path, name in selected:
        if path.endswith('.go') and name not in coverage.SIGNATURE:
            package = str(Path(path).parent)
            require(name not in groups[package], '扩展测试重名 ' + name)
            groups[package][name] = path
    events = defaultdict(list)
    for line in lines:
        event = json.loads(line)
        require(event['Action'] not in ('fail', 'build-fail'), '扩展 Go 全量有失败')
        package = event.get('Package')
        title = event.get('Test', '').partition('/')[0]
        if package in groups and (not title or title in groups[package]):
            events[package].append(line)
    return {(tests[name], name) for package, tests in groups.items()
            for name in go_passes(events[package], package, tests)}


def python_passes(lines):
    cases = list(runtime.python(lines, 'history'))
    names = [key[1] for key, state in cases if state == 'pass']
    totals = [int(line.split()[1]) for line in lines if line.startswith('Ran ')]
    require(names and len(names) == len(cases) == len(set(names)) and totals == [len(names)]
            and lines.count('OK') == 1, 'unittest 日志缺失、重复或失败')
    return names


def run(root, selected):
    results = defaultdict(list)
    for folder in ('miniprogram', 'background'):
        directory = root / folder
        if folder == 'miniprogram':
            command = ['npm', 'test']
        else:
            replay.execute(['npm', 'run', 'check'], cwd=directory, timeout=600)
            files = sorted(str(p.relative_to(directory)) for p in (directory/'scripts').glob('*.test.mjs'))
            require(files, '缺少后台测试')
            command = ['node', '--test', '--test-reporter=tap', *files]
        lines = replay.execute(command, cwd=directory, timeout=900).decode().splitlines()
        names = app_passes(lines)
        print(root.name, folder, len(names), '个顶层测试通过', flush=True)
        for path, title in sorted(selected):
            if path.startswith(folder + '/'):
                require(names.count(title) == 1, f'TAP 标题缺失或重复 {path} {title}')
                results[path, title].append('pass')

    single_files = sorted({path for path, _ in selected
                           if path.endswith('.py') or path.startswith('service/') and path.endswith('.js')})
    for path in single_files:
        file = root/path
        python = path.endswith('.py')
        if python:
            command = ['python3', '-B', '-m', 'unittest', '-v', file.stem]
        else:
            command = ['node', '--test', '--test-reporter=tap', file.name]
        lines = replay.execute(command, cwd=file.parent, timeout=600).decode().splitlines()
        names = python_passes(lines) if python else app_passes(lines)
        print(root.name, path, len(names), '个测试通过', flush=True)
        for p, title in sorted(selected):
            if p == path:
                require(names.count(title) == 1, f'专项标题缺失或重复 {path} {title}')
                results[path, title].append('pass')

    groups = defaultdict(dict)
    for path, name in sorted(selected):
        if path.endswith('.go'):
            package = str(Path(path).parent)
            require(name.isascii() and name.isidentifier() and name not in groups[package], 'Go 名称错误 ' + name)
            groups[package][name] = path
    for race in (False, True):
        for package, tests in sorted(groups.items()):
            cmd = ['go', 'test', '-mod=readonly', '-count=1', '-timeout=14m', '-json']
            if race:
                cmd.append('-race')
            cmd.extend(['-run', '^(' + '|'.join(tests) + ')$', './' + str(Path(package).relative_to('service'))])
            print(root.name, package, '竞态' if race else '普通', len(tests), flush=True)
            lines = replay.execute(cmd, cwd=root/'service', timeout=900).decode().splitlines()
            for name in go_passes(lines, package, tests):
                results[tests[name], name, race].append('pass')
        print(root.name, '竞态' if race else '普通', sum(map(len, groups.values())), '个 Go 用例通过', flush=True)
    return results


def verified(selected, results, path, title):
    if (path, title) not in selected:
        return ['未引入', '未引入' if path.endswith('.go') else '—']
    if path.endswith('.go'):
        return [status(results.get((path, title, race), [])) for race in (False, True)]
    return [status(results.get((path, title), [])), '—']


@contextmanager
def baseline():
    with TemporaryDirectory(prefix='main-history-') as work:
        tree = Path(work)/'base'
        tree.mkdir()
        archive = Path(work)/'base.tar'
        replay.execute(['git', '--no-replace-objects', 'archive', '--output=' + str(archive), BASE],
                       cwd=replay.ROOT, timeout=120, env={**os.environ, 'GIT_NO_LAZY_FETCH': '1'})
        replay.execute(['tar', '-xf', str(archive), '-C', str(tree)], timeout=120)
        for app in ('background', 'miniprogram'):
            replay.execute(['npm', 'ci', '--offline', '--ignore-scripts', '--no-audit', '--no-fund'],
                           cwd=tree/app, timeout=180)
        yield tree


def measure(root, originals, links, catalog_rows, proof, base):
    source = declarations(root, originals, links, base)
    indexed = catalog.declarations(root, catalog_rows, base)
    direct = {(path, title) for *_, anchor, path, title in catalog_rows
              if anchor != '专项' and title not in catalog.EXTERNAL and (path, title) in indexed}
    direct.update(source)
    results = run(root, direct)
    special = catalog.special(root, proof, base)
    observed = catalog.prove(catalog_rows, indexed, lambda p, t: verified(direct, results, p, t), special)
    require(len(observed) == 364, '主线 364 项证据不足')
    if not base:
        full = extended(coverage.contents(proof/'full-go.json'), indexed | source)
        for row, evidence in zip(catalog_rows, observed):
            evidence.append('pass' if tuple(row[-2:]) in full else '—')
    return source, results, observed


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--replay', type=Path, required=True, help='原始回放.tsv')
    parser.add_argument('--proof', type=Path, required=True, help='本轮 base 与 final 专项原始日志目录')
    parser.add_argument('--output', type=Path, required=True, help='新的输出目录')
    args = parser.parse_args()
    originals = replay.origins()
    replay.verify(originals, read(args.replay))
    links = bindings(originals)
    catalog_rows = catalog.bindings()
    declarations(replay.ROOT, originals, links, False)
    catalog.declarations(replay.ROOT, catalog_rows, False)
    base_links = bindings(originals, base=True)
    with baseline() as tree:
        before, before_runs, base_rows = measure(tree, originals, base_links, catalog.bindings(base=True),
                                                 args.proof/'base', True)
    after, after_runs, final_rows = measure(replay.ROOT, originals, links, catalog_rows, args.proof/'final', False)

    def evidence(path, previous, current):
        return verified(before, before_runs, path, previous) + verified(after, after_runs, path, current)

    rows = [HEADER]
    by_number = defaultdict(list)
    require(len(base_links) == len(links), '主线与基准关联数量不符')
    for prior, row in zip(base_links, links):
        require(prior[:4] == row[:4], '主线与基准关联错位')
        entries = evidence(row[1], prior[4], row[4])
        require(entries[2] == 'pass', '当前测试未通过 ' + row[4])
        rows.append(row + entries)
        by_number[row[0]].append(str(len(rows)))
    index = [replay.HEADER + ['原版回放', '主线同名基准', '主线保留用例合入后', '主线承接结果行', '承接检查', '保留用例现行标题']]
    for row in originals:
        _, number, _, path, title, *_ = row
        current = catalog.agent_title(path, title, False) if number in RETAINED else ''
        old = evidence(path, title, current) if current else ['缺失'] * 4
        require(not current or old[2] == 'pass', '保留用例未通过 ' + current)
        require(by_number[number], '缺少承接 ' + number)
        index.append(row + ['pass', old[0], old[2], ','.join(by_number[number]), 'pass', current])
    args.output.mkdir(mode=0o700, parents=True, exist_ok=False)
    require(all('pass' in row and '未引入' not in row for row in final_rows), '当前清单有未通过项')
    write_rows(args.output/'主线364项.tsv', [catalog.HEADER, *[
        r + a + b for r, a, b in zip(catalog_rows, base_rows, final_rows)]])
    write_rows(args.output/'主线逐名结果.tsv', rows)
    write_rows(args.output/'主线原标记核验.tsv', index)
    print(f'{len(index)-1} 条原标记，{len(rows)-1} 条关联，基准 {len(before)} 项，当前 {len(after)} 项。')


if __name__ == '__main__':
    main()
