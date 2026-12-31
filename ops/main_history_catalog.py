"""Preserve the original 364 rows and name each main-branch substitution."""
from collections import Counter

import p2_history_coverage as coverage
from p2_history_coverage import require
import replay_legacy_history as replay
import test_history_runtime as runtime

IMAGES = {
    '106': 'TestLaoZhangWebUsesPreviousVIPAsFirstFallback',
    '107': 'TestImageAttemptsDoNotReplayUnknownOutcome',
    '108': 'TestImageFallbackDoesNotReplayUncertainOrCompletedSlot',
}
# The 8.0.146 conversation shows the current drawing before the PDF.
# Keep both independent tests and the original, digest-locked catalogue.
AGENT_DELIVERY = {
    'completed architectural PDFs take priority, previous files open in history and the selected drawing is accessible':
        'completed architectural PDFs follow the latest drawing, previous files open in history',
    'completed architectural PDFs are visible above large renderings and older versions stay below':
        'completed architectural PDFs follow selected drawings and older versions stay in history',
}
REFUND = 'TestReleaseVirtualPayRefundRestoresOnceAndRejectsStaleReceipt'
FULL = 'TestFullBatchMySQLFourFloorReplay'
COMPARISON = 'TestComparisonReplayFourFloors'
EXTERNAL = coverage.SIGNATURE | {FULL, COMPARISON}
HEADER = ['旧名核对行', '无标记提交', '线索', '原路径', '原标题', '声明锚点', '主线路径', '主线完整标题',
          '基准普通', '基准竞态', '基准专项', '当前普通', '当前竞态', '当前专项', '当前全量扩展 Go']


def agent_title(path, title, base):
    if base or path != 'miniprogram/tests/agent-pages.test.js':
        return title
    return AGENT_DELIVERY.get(title, title)


def bindings(base=False):
    _, rows = coverage.catalog(replay.ROOT / 'docs')
    require(coverage.binding_digest(rows) == coverage.CATALOG_DIGEST, '历史 364 项绑定漂移')
    out = []
    for row in rows:
        number, _, _, path, title, _ = row
        if title == REFUND:
            # Main has a single frozen refund number, no released-attempt handoff.
            path = 'service/route/virtualpay_refund_history_mysql_test.go'
            title = 'TestRechargeRefundUnknownKeepsSingleDebitUntilVerifiedMySQL'
        out.append(row + [path, agent_title(path, IMAGES.get(number, title), base)])
    require(len(set(tuple(r[-2:]) for r in out)) == len(rows), '主线映射丢失独立用例')
    return out


def declarations(root, rows, base):
    sources, selected, missing = {}, set(), []
    for *_, anchor, path, title in rows:
        if path not in sources:
            p = root / path
            sources[path] = p.read_text().splitlines() if p.is_file() else []
        lines = sources[path]
        if anchor == '专项' and not path.endswith('.py'):
            count = int(bool(lines))
        else:
            count = sum(runtime.declaration(line, path) == title if anchor in ('静态', '专项') else line.count(anchor)
                        for line in lines)
        if count == 1:
            selected.add((path, title))
        elif count or not base:
            missing.append((path, title, count))
    require(not missing, f'主线历史声明缺失或重复 {missing}')
    require(len(selected) == (279 if base else 364), f'历史声明数量漂移 {len(selected)}')
    return selected


def sql_checks(visit, lead, expected):
    require(visit == ['1'] * 12 + ['checks_passed', '16'], '访问索引验收未达到原 16 项断言')
    require(lead == expected and len(expected) == 17, '线索维护验收缺少原 17 条输出或存在重复')
    return True


def full_replay(lines):
    names = [line.split()[2] for line in lines if line.strip().startswith('--- PASS: ')]
    require(Counter(names) == Counter([FULL, FULL + '/continuous', FULL + '/resume'])
            and [s.split()[1] for s in lines if s.startswith('ok ')] == ['service/agent']
            and not any('--- SKIP:' in s or '--- FAIL:' in s for s in lines), '基准四层回放不完整')
    return True


def checked_log(folder, name):
    require((folder/(name + '.exit')).read_text().strip() == '0', '专项退出码错误 ' + name)
    return folder/(name + '.log')


def fixture_identity(label, lines):
    previous = 'ef09c98d567384e3070664eda50ada2044688059c84b303ca5a34728c77c8b6c'
    expected = {
        'geometry': 'f90b2b4f3ba192d5bbd8a4687e02de45bc96a0a7ee00300025e974f4da7f59d0',
        'room-geometry': 'b8e5039333ef6ead28ab6c6c2888729bd8bfd2f48d0d8f88bc1f1d9a6bf2bc2a',
    }
    require([s for s in lines if s.startswith('fixture-sha256 ')] ==
            [f'fixture-sha256 {previous} {expected[label]}'], '几何验收输入不符 ' + label)


def special(root, folder, base):
    # The parser checks the actual signer parent/child set in both Go processes.
    result = coverage.signer_results(folder)
    contract = checked_log(folder, 'template-contract')
    geometry = checked_log(folder, 'geometry-go')
    if base:
        files = ['model/template_update_test.go', 'route/template_update_handler_test.go']
        declared = Counter(name for file in files for s in coverage.contents(root/'service'/file)
                           if (name := runtime.declaration(s, file)))
        lines = list(coverage.contents(contract))
        require(len(declared) == 27 and Counter(s.split()[2] for s in lines if s.startswith('--- PASS: ')) == declared
                and sorted(s.split()[1] for s in lines if s.startswith('ok ')) == ['service/model', 'service/route']
                and not any('--- SKIP:' in s or '--- FAIL:' in s for s in lines), '模板基准不匹配')
        full_replay(list(coverage.contents(geometry)))
    else:
        require(coverage.template_contract(runtime, contract) == 'pass', '模板测试与完整声明不符')
        coverage.check_geometry_replay(geometry)
        result[COMPARISON] = 'pass'
        expected_geometry = {
            'test_continuous_and_resumed_exports_match', 'test_one_changed_ink_sample_is_rejected',
            'test_undrawn_old_image_in_pdf_index_is_rejected', 'test_review_label_cannot_cross_fixture_versions',
            'test_expanded_room_list_requires_both_known_manifests'}
        for label in ('geometry', 'room-geometry'):
            lines = list(coverage.contents(checked_log(folder, label)))
            fixture_identity(label, lines)
            cases = list(runtime.python(lines, 'geometry'))
            require(len(cases) == 5 and {key[1] for key, _ in cases} == expected_geometry
                    and lines.count('OK') == 1 and sum(s.startswith('Ran 5 tests in ') for s in lines) == 1
                    and all(s == 'pass' for _, s in cases),
                    '几何验收不完整 ' + label)
            for (_, name), state in cases:
                result[name] = state
        expected = ['PASS previews, consent eligibility, masked output, CRM warning']
        expected.extend('PASS ' + s.split("'")[1] for s in coverage.contents(root/'service/scripts/check-lead-maintenance.sh')
                        if s.startswith("assert_sql '"))
        sql_checks(list(coverage.contents(checked_log(folder, 'visit-idx'))),
                   list(coverage.contents(checked_log(folder, 'lead-verified'))), expected)
        result.update({'visit-index': 'pass', 'lead-maintenance': 'pass'})

    result.update({'template-contract': 'pass', FULL: 'pass'})
    for key, script in [('mini-typecheck', 'typecheck'), ('mini-check:tracking', 'check:tracking')]:
        replay.execute(['npm', 'run', script], cwd=root/'miniprogram', timeout=600)
        result[key] = 'pass'
    return result


def prove(rows, selected, verified, special):
    evidence = []
    for *_, anchor, path, title in rows:
        if (path, title) not in selected:
            evidence.append(['未引入', '—', '—'])
        elif anchor == '专项' or title in EXTERNAL:
            require(special.get(title) == 'pass', '缺少专项 ' + title)
            evidence.append(['—', '—', 'pass'])
        else:
            evidence.append([*verified(path, title), '—'])
    return evidence
