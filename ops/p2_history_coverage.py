"""核对 P2 固定历史清单。--logs 从原始运行目录提取脱敏结果，--verify 离线复核这些结果。

原始运行目录结构、专项边界及命令见 docs/P2历史回归说明-20261227.md。
传入 --catalog 指向两份 P2 索引，即可在无私有日志和 Git 历史的目录中执行 --verify。
本轮在两种模式均加 --baseline 21035907。旧结果仍使用原基线版本。--logs 另传 --java-base 和 --java-final 指向两套
Surefire 报告目录。主表仍为 364 行，另生成同目录的重点绑定和重点补充两张表，一并离线复核。
"""
import argparse
import csv
import hashlib
import json
from collections import Counter, defaultdict
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
STAGES = ('改前普通', '改前扩展', '改后普通', '改后扩展', '改前专项', '改后专项')
SIGNATURE = {
    'TestMiniprogramClientSignerDefaultsPassTokenAuthRequired',
    'TestMiniprogramClientSignerExplicitDefaultsPassTokenAuthRequired',
    'TestMiniprogramClientSignerStrictSM4Contract',
    'TestMiniprogramClientSignerStrictSM4Probe',
}
CHILDREN = {
    'TestFavoriteAndSearchPlanReuseMySQL': {'favorites', 'search'},
    'TestTA2FavoritePriceAndVisibilityChangesMySQL': {
        'free', 'repriced', 'no_derivative', 'preview_only', 'approved_preview'},
    'TestTA2LegacyFavoriteRequiresOwnGrantMySQL': {'large_page'},
    'TestTA2CertificationRefundWithPendingWithdrawalMySQL': {'SUCCESS', 'FAIL'},
    'TestFullBatchMySQLFourFloorReplay': {'continuous', 'resume'},
    'TestP2HistorySixteenImageGallery': {'provider-15', 'provider-16', 'provider-17'},
    'TestProjectFeedbackProtectsStateAndOldConfirmationRetry': {'package', 'share'},
    'TestConfirmedProjectOnlyConfirmerMayReopen': {
        'archive', 'archived-draft', 'archived-freeze', 'draft', 'freeze', 'initial', 'revising', 'video'},
    'TestCertificationRefundHoldMySQL': {'approved', 'approved_with_another_approval', 'pending_review'},
    'TestTemplateGenerateAtomicMySQL': {'ai_tasks', 'ai_tools', 'stone_records', 'templates', 'user_orders'},
    'TestTemplateUnlockAtomicWritesMySQL': {'credit', 'credit_record', 'debit', 'debit_record', 'entitlement', 'order'},
    'TestTemplateUnlockRulesMySQL': {
        'author_overflow', 'bad_price', 'detail_cannot_load', 'draft', 'free', 'homepage_only', 'insufficient',
        'legacy_charge_missing_grant', 'null_price', 'price_changed', 'zero'},
}


# 对应 P0/P1/P2 的实际修复文件以及本轮 PC 故障，原 364 项有交集时沿用原表。
FOCUS = {
    '收费及退款': {
        'service/route': '''template_unlock_mysql template_generate_mysql template_generate ai_draw_template_mysql
          ai_pricing_atomic_mysql certification_atomic_mysql certification_payment_edges_mysql certification_quote_mysql
          certification_recovery_mysql certification_refund_mysql certification_wechat_refund_mysql
          certification_xpay_history_mysql certification_designer_access_mysql withdrawal_mysql''',
        'service/model': 'ai_draw_recovery_mysql ai_pricing_cache certification_sync_mysql recharge_settlement_mysql wallet_transaction_mysql',
        'service/component/virtualpay': 'certification_refund_query',
        'miniprogram/tests': 'certification-payment withdrawal-replay template-detail-moments-share',
        'background/scripts': 'ui-order-refund-states ui-pricing-states',
    },
    '项目确认': {'service/tracking': 'project_status_policy project_notes_workflow project_feedback_accuracy accuracy'},
    'CRM 与线索': {
        'service/route': 'crm_access crm_bridge crm_sources_delivery crm_sources_intent share_tracking_lead share_tracking_consultation share_tracking_crm_target',
        'service/model': 'customer_lead_contact_method_mysql',
        'service/tracking': 'crm_target',
        'background/scripts': 'ui-crm-edit-boundaries ui-crm-workflow-safety',
    },
    '分享追踪': {
        'service/tracking': '''share_metrics share_destination share_handoff share_intent_scan my_share_self_visit
          p2_visit_context visit_open_index visit_deep_mysql my_visit_feed''',
        'service/route': 'share_tracking_visits',
        'miniprogram/tests': 'share-tracking',
    },
    '项目合集': {'service/tracking': 'project_collection_discovery project_collection_team_mysql'},
    '可见性与授权': {'service/route': 'p2_visibility_mysql p2_directory_square_mysql public_page_failure_mysql template_square_exact_mysql'},
    '外部结果与恢复': {
        'service/notification': 'cancellation_recovery_mysql delivery_recovery_mysql',
        'service/model': 'external_outcome_mysql ai_video_studio_worker_fault_mysql',
        'service/contentimport': 'result_recovery_mysql',
        'service/tracking': 'imported_draft_recovery_mysql',
    },
}
NEW_GO = {
    'service/route/j28_history_intent_test.go': '收费及退款',
    'service/route/j28_history_crm_test.go': 'CRM 与线索',
    'service/tracking/j28_history_confirmation_test.go': '项目确认',
    'service/route/designer_directory_preview_mysql_test.go': '可见性与授权',
    'service/route/template_tab_creators_mysql_test.go': '可见性与授权',
    'service/tracking/read_groups_mysql_test.go': '分享追踪',
}
DEEP_PAGE = {'TestVisitDeepPageMySQLReadBound', 'TestVisitDeepPageMySQLBenchmark'}
PC_TESTS = 'customer-management/frontEnd/pc/tests'
PC_EXPANSIONS = {
    'conversation-pages.test.mjs': (6, 6),
    'legacy-charts.test.mjs': (12,),
    'legacy-pc.test.mjs': (4, 2, 3, 2, 2, 2, 2, 4),
    'legacy-stream.test.mjs': (2, 2, 2, 2, 2, 4),
    'j28-components.test.mjs': (2, 2),
    'j28-conversation.test.mjs': (2,),
    'j28-forms.test.mjs': (3, 3, 2, 2, 2, 2, 2, 2),
}
JAVA_PACKAGE = 'cn.iyque.phase1.'
JAVA_CLASSES = [JAVA_PACKAGE + name for name in (
    'CustomerIntegrationTest', 'DashboardQueryTest', 'ManagementBridgeTest', 'SourceMigrationTest')]
EXTRA_HEADER = ['领域', '现行测试路径', '完整用例名', '声明定位']
CURRENT = '12275559'
RENEWAL = '21345be1'
SEVEN = '21035907'
SEVEN_PRIOR = '88d495c41b3f622e549962918833dc2d044023ce965dd7d914bb98b466a4cbe5'
SEVEN_FILES = {
    'miniprogram/tests/seven-history-share.test.js': '可见性与授权',
    'service/template_rank_migration_test.go': '模板读写',
    'service/route/seven_likes_mysql_test.go': '模板读写',
    'service/route/seven_pages_mysql_test.go': '模板读写',
    'service/tracking/seven_read_page_test.go': '访问明细',
}
SIX = '40857541'
SIX_PAGE = 'miniprogram/tests/six-history-public-pages.test.js'
# 40857541 固定的 364 条映射及 829 个重点用例。仅忽略表的行顺序。
CATALOG_DIGEST = '714053841f256470f0f1b457ce40647a385f62d62b95670d1556953a1b83dfbd'
FOCUS_DIGEST = '09785e132f588c6be5ffb43ab517b30f4cfe3ea3a0b96053750a5c58e8fc704e'
PC_BUILD_CHILDREN = (
    '编译不遗留弃用语法、无效资源、循环分包或重复加载',
    '每个脚本实际体积均在默认 500 kB 内',
    '深层样式保留原来的同节点、直接子元素和后代关系',
    '登录页不预载工作台、助手、活码、文件预览和报表',
)
RENEWAL_GO = {
    'service/route/ta2_history_favorites_test.go': '可见性与授权',
    'service/route/ta2_history_refund_test.go': '收费及退款',
    'service/route/favorite_search_plan_mysql_test.go': '可见性与授权',
}
RENEWAL_PC = PC_TESTS + '/production-assets.test.mjs'
RENEWAL_BASE = {
    '收费及退款': 266, 'CRM 与线索': 172, '旧 PC': 170, '分享追踪': 141,
    '外部结果与恢复': 24, '可见性与授权': 21, '项目确认': 20, '项目合集': 8,
}
SIGNER_CASES = {
    name: ('matching_default', 'wrong_SM4') if name.endswith('StrictSM4Contract')
    else ('profile_GET', 'GET_with_query', 'POST_JSON')
    for name in SIGNATURE
}
# 这些数量来自固定基线的独立声明，和候选文件本轮新增的名称分开核对。
BASE_COUNTS = {
    '收费及退款': 265, '项目确认': 19, 'CRM 与线索': 171, '分享追踪': 137, '项目合集': 8,
    '可见性与授权': 15, '外部结果与恢复': 24, '旧 PC': 91,
}
PC_ADDED = {'j28-components.test.mjs', 'j28-conversation.test.mjs', 'j28-forms.test.mjs', 'j28-config.test.mjs',
            'j28-svg.test.mjs', 'j28-utilities.test.mjs'}


def java_results(folder, maven, classes=JAVA_CLASSES):
    # Maven 的包级总数不能代替每个方法的 Surefire 回执。
    import xml.etree.ElementTree as xml

    log = list(maven)
    for klass in classes:
        report = xml.parse(folder / ('TEST-' + klass + '.xml')).getroot()
        cases = report.findall('testcase')
        names = {case.get('name') for case in cases}
        require(report.get('name') == klass and len(cases) == len(names) == int(report.get('tests')) > 0,
                'Java 报告缺失方法或重名 ' + klass)
        require(all(report.get(field) == '0' for field in ('skipped', 'failures', 'errors')), 'Java 组未通过 ' + klass)
        prefix = f'[INFO] Tests run: {len(cases)}, Failures: 0, Errors: 0, Skipped: 0, '
        matches = [line for line in log if line.endswith(' - in ' + klass)]
        require(len(matches) == 1 and matches[0].startswith(prefix), 'Maven 与方法报告数量不符 ' + klass)
        for case in cases:
            name = case.get('name')
            require(name and case.get('classname') == klass and not any(
                case.find(field) is not None for field in ('failure', 'error', 'skipped')), 'Java 方法未通过 ' + str(name))
            yield (klass, name), 'pass'


def pc_cases(runtime, filename, source, labels):
    # 固定每个循环的展开数量，用完整 TAP 名称定位，禁止少一个或多匹配一组。
    expected = list(PC_EXPANSIONS.get(filename, ()))
    for line in source:
        static = runtime.declaration(line, filename)
        if static:
            yield static, '静态'
        elif line.strip().startswith(('test(', 'it(')):
            anchor = max(line.split("'")[1::2], key=len, default='')
            names = [name for name in labels if anchor in name]
            require(anchor and expected and len(names) == expected.pop(0), 'PC 动态声明不完整 ' + filename + ' ' + anchor)
            for name in sorted(names):
                yield name, anchor
    require(not expected, 'PC 循环声明缺失 ' + filename)


def binding_digest(items):
    data = json.dumps(sorted(items), ensure_ascii=False, separators=(',', ':'))
    return hashlib.sha256(data.encode('utf-8')).hexdigest()


def check_pc_children(runtime, lines):
    # 全量 TAP 汇总只列顶层。额外要求真实生产包的四个内层用例逐个成功。
    nested = (line[4:] if line.startswith('    ') else line for line in lines
              if line.startswith(('    ', '# duration_ms ')))
    results = Counter((name, status) for (_, name), status in runtime.tap(nested, 'pc')
                      if name in PC_BUILD_CHILDREN)
    require(results == Counter((name, 'pass') for name in PC_BUILD_CHILDREN), '旧 PC 构建子例缺失、重复或未通过')


def focus_files(renewal=False, six=False, seven=False):
    if seven:
        for path, group in SEVEN_FILES.items():
            yield group, path
    if six:
        yield '可见性与授权', SIX_PAGE
    if renewal:
        for path, category in RENEWAL_GO.items():
            yield category, path
    for category, folders in FOCUS.items():
        for folder, stems in folders.items():
            suffix = {'service': '_test.go', 'miniprogram': '.test.js', 'background': '.test.mjs'}[folder.split('/')[0]]
            for stem in stems.split():
                yield category, folder + '/' + stem + suffix
    for path, category in NEW_GO.items():
        yield category, path
    for klass in JAVA_CLASSES:
        yield 'CRM 与线索', 'customer-management/phase1/src/test/java/' + klass.replace('.', '/') + '.java'


def focus_cases(runtime, items, stages, renewal=False, six=False, seven=False):
    original = {(row[3], row[4]) for row in items}
    for group, path in focus_files(renewal, six, seven):
        for line in contents(ROOT / path):
            if path.endswith('.java'):
                name = line.strip().split('(')[0].removeprefix('@Test void ') if line.strip().startswith('@Test void ') else None
            else:
                name = runtime.declaration(line, path)
            if name and (path, name) not in original:
                yield [group, path, name, '静态']
            if path.endswith('/share-tracking.test.js'):
                if 'test(`${name} actual list callbacks' in line:
                    suffix = line.split('}', 1)[1].partition('`')[0]
                    for page in ('utilitytools', 'distribution', 'template'):
                        if (path, page + suffix) not in original:
                            yield [group, path, page + suffix, suffix]
                if line.strip().startswith("test('collection navigation retains only verified current attribution before '"):
                    prefix = line.split("'")[1]
                    for boundary in ('withdrawal', 'account', 'idle'):
                        if (path, prefix + boundary) not in original:
                            yield [group, path, prefix + boundary, prefix]
    before, after = [{name for suite, name in stage if suite == 'pc'} for stage in stages[::2]]
    covered = set()
    for path in sorted((ROOT / PC_TESTS).glob('*.test.mjs')):
        for name, anchor in pc_cases(runtime, path.name, contents(path), after):
            require(name not in covered, 'PC 同名声明 ' + name)
            covered.add(name)
            yield ['旧 PC', path.relative_to(ROOT).as_posix(), name, anchor]
    baseline_count = 172 if six else 170 if renewal else 91
    require(len(before) == baseline_count and before <= after == covered, 'PC 不在逐项映射内或改前条目不完整')


def extra_rows(runtime, entries, stages):
    for group, path, name, anchor in entries:
        if path.endswith('.java'):
            key = JAVA_PACKAGE + Path(path).stem, name
        elif path.startswith(PC_TESTS + '/'):
            key = 'pc', name
        else:
            key = runtime.key(path, name)
        yield [group, path, name, anchor] + [
            single(stage.get(key, [])) if path.endswith('.go') or i % 2 == 0 else '—'
            for i, stage in enumerate(stages)]


def added(path, renewal=False, six=False, seven=False):
    if seven:
        return path in SEVEN_FILES
    if six:
        return path == SIX_PAGE
    if renewal:
        return path in RENEWAL_GO or path == RENEWAL_PC
    return path in NEW_GO or path.startswith(PC_TESTS + '/j28-')


def verify_extra(items, rows, renewal=False, six=False, seven=False):
    require([row[:4] for row in rows] == items and len({tuple(item[1:3]) for item in items}) == len(items),
            '重点补充表与索引不一致或重名')
    counts = defaultdict(Counter)
    for group, path, name, _, *results in rows:
        # 仅 Go 分普通、扩展两轮，其他套件只计一次实际执行。
        initial = 'unseen' if added(path, renewal, six, seven) else 'pass'
        expected = [initial, initial, 'pass', 'pass'] if path.endswith('.go') else [initial, '—', 'pass', '—']
        if path == 'service/tracking/visit_deep_mysql_test.go' and name in DEEP_PAGE:
            # 普通轮未配置百万事件夹具。两侧扩展轮必须实际执行，不允许跳过。
            expected = ['skip', 'pass', 'skip', 'pass']
            counts[group]['两版仅扩展执行'] += 1
        require(results == expected, f'重点用例结果不符 {group} {path} {name} {results}')
        counts[group]['改前已通过' if initial == 'pass' else '改前无该项'] += 1
        counts[group]['改后已通过'] += 1
    return counts


def write_rows(path, rows):
    with path.open('w', encoding='utf-8', newline='') as f:
        csv.writer(f, delimiter='\t', lineterminator='\n').writerows(rows)


def extra_evidence(path, original, extracted=None, renewal=False, six=False, seven=False):
    index_file = path.with_name(path.stem + '-重点绑定.tsv')
    table_file = path.with_name(path.stem + '-重点补充.tsv')
    if extracted is not None:
        entries = [row[:4] for row in extracted]
        write_rows(index_file, [EXTRA_HEADER, *entries])
        write_rows(table_file, [EXTRA_HEADER + list(STAGES[:4]), *extracted])
    head, *items = read(index_file)
    title, *rows = read(table_file)
    require(head == EXTRA_HEADER and title == EXTRA_HEADER + list(STAGES[:4]), '重点表头不符')
    require(len(items) >= 813, '重点补充表少于已核过的 813 项')
    expected = set(focus_files(renewal, six, seven))
    require({(group, name) for group, name, *_ in items if not name.startswith(PC_TESTS + '/')} == expected,
            '重点检查范围有遗漏')
    require(not ({tuple(row[3:5]) for row in original} & {tuple(row[1:3]) for row in items}), '重点表重复计入原表')
    prior = [row for row in items if not added(row[1], renewal, six, seven)]
    if seven:
        require(len(prior) == 832 and binding_digest(prior) == SEVEN_PRIOR, '改前 832 个重点用例缺失、改名或绑定漂移')
        require(len(items) - len(prior) == 15, '分享、模板读写、迁移和访问明细回归不完整')
    elif six:
        require(len(prior) == 829 and binding_digest(prior) == FOCUS_DIGEST, '改前 829 个重点用例缺失、改名或绑定漂移')
        require(len(items) - len(prior) == 3, '本轮名录与广场组合回归不完整')
    else:
        previous = Counter(row[0] for row in prior)
        require(previous == (RENEWAL_BASE if renewal else BASE_COUNTS), '重点补充表遗漏改前条目或分组漂移')
    pc = {Path(path).name for group, path, *_ in items if group == '旧 PC'}
    require(PC_ADDED <= pc, 'PC 新增回归文件范围缺失')
    if renewal:
        require(sum(row[1] == RENEWAL_PC for row in items) == 2, '旧 PC 构建回归不全')
        require(sum(row[1] in RENEWAL_GO for row in items) == 5, '收藏、检索及退款回归不全')
    return verify_extra(items, rows, renewal, six, seven)


def require(condition, message):
    if not condition:
        raise ValueError(message)


def read(path):
    with path.open(encoding='utf-8', newline='') as f:
        return list(csv.reader(f, delimiter='\t'))


def catalog(folder):
    head, *items = read(folder / 'P2历史回归索引-20261227.tsv')
    unmarked = read(folder / 'P2历史无标记界定-20261227.tsv')[1:]
    require(len(unmarked) == len({r[0] for r in unmarked}) == 87, '无标记提交范围不完整')
    scope = {r[0] for r in unmarked if r[3] not in ('文档', '维护')}
    require(len(scope) == 55, '无标记提交分类漂移')
    expected = [{str(i) for i in range(2, 119)}, scope,
                {'#' + str(i) for i in [*range(12256, 12261), *range(12270, 12277)]}]
    for n, total in enumerate((215, 113, 98)):
        refs = [key for row in items for key in row[n].split(',') if key]
        require(set(refs) == expected[n] and len(refs) == total, head[n] + ' 的逐项映射不完整')
    require(len(items) == len({tuple(row[3:5]) for row in items}) == 364, '检查项有缺失或重复')
    return head + list(STAGES), items


def contents(file):
    with file.open(encoding='utf-8') as f:
        for line in f:
            yield line.rstrip('\r\n')


def single(entries):
    return entries[0] if len(entries) == 1 else 'ambiguous' if entries else 'unseen'


def go_results(runtime, logs, tag):
    require((logs / (tag + '-go.exit')).read_text().strip() == '0', tag + ' Go 全量未成功')
    # A passing Go parent can contain skipped or missing subtests.
    children = defaultdict(dict)

    def scan():
        for line in contents(logs / (tag + '-go.log')):
            if line.startswith('{'):
                event = json.loads(line)
                parent, sep, sub = event.get('Test', '').partition('/')
                if sep and event['Action'] in ('pass', 'fail', 'skip'):
                    states = children[event['Package'], parent]
                    require(sub not in states, '重复的 Go 子例 ' + parent + '/' + sub)
                    states[sub] = event['Action']
            yield line

    for key, result in runtime.go(scan()):
        subtests = children[key]
        if key[1] in CHILDREN and not CHILDREN[key[1]] <= subtests.keys():
            result = 'missing-child'
        elif 'fail' in subtests.values():
            result = 'child-fail'
        elif result == 'pass' and 'skip' in subtests.values():
            result = 'child-skip'
        yield key, result


def run_results(runtime, logs, directory, tags, java=None):
    stages = []
    folder = logs / directory
    results = defaultdict(list)
    for line in contents(folder / 'results.tsv'):
        name, code, _ = line.split()
        results[name].append(code)
    checks = {name: 'pass' if states == ['0'] else 'fail' for name, states in results.items()}
    common = []
    for name, suite in [('mini', 'mini'), ('admin', 'admin'), ('web', 'web'),
                        ('python-ops', 'ops'), ('python-capture', 'capture')]:
        require(results[name] == ['0'], directory + '/' + name + ' 全量未成功或重复')
        lines = contents(folder / (name + '.log'))
        common.extend(runtime.tap(lines, suite) if suite in runtime.NODE.values() else runtime.python(lines, suite))
    if java is not None:
        for suite in ('pc', 'pc-build', 'pc-types', 'pc-tree', 'pc-combined', 'java'):
            require(results[suite] == ['0'], directory + '/' + suite + ' 未通过或重复')
        common.extend(runtime.tap(contents(folder / 'pc.log'), 'pc'))
        common.extend(java_results(java, contents(folder / 'java.log')))
    for tag in tags:
        events = defaultdict(list)
        for key, state in [*common, *go_results(runtime, logs, tag)]:
            events[key].append(state)
        stages.append(events)
    return checks, stages


def template_contract(runtime, path):
    template = list(contents(path))
    packages = [line.split()[1] for line in template if line.startswith('ok ')]
    passed = [line.split()[2] for line in template if line.startswith('--- PASS: ')]
    template_files = ['service/model/template_update_test.go', 'service/model/p2_history_template_test.go',
                      'service/route/template_update_handler_test.go']
    declared = Counter(name for path in template_files for line in contents(ROOT / path)
                       if (name := runtime.declaration(line, path)))
    return 'pass' if (
        sorted(packages) == ['service/model', 'service/route'] and Counter(passed) == declared and len(declared) >= 28
        and 'TestP2HistoryFavoriteTemplateQueryBindsEveryID' in passed
        and not any('--- FAIL:' in line or '--- SKIP:' in line for line in template)) else 'fail'


def check_geometry_replay(path):
    # 全量扩展使用空间约束版本。几何专项须单独重放原配套图纸，不复用旧版导出物。
    lines = list(contents(path))
    full = 'TestFullBatchMySQLFourFloorReplay'
    required = ['TestComparisonReplayFourFloors', full, full + '/continuous', full + '/resume']
    passed = [line.split()[2] for line in lines if line.strip().startswith('--- PASS: ')]
    packages = [line.split()[1] for line in lines if line.startswith('ok ')]
    require(Counter(passed) == Counter(required) and packages == ['service/agent']
            and not any('--- SKIP:' in line or '--- FAIL:' in line for line in lines),
            '四层几何独立回放缺少通过记录或存在跳过 ' + path.name)


def special_results(runtime, logs, old, new, current=False):
    extra = logs / 'history'
    if not current:
        original = (extra / 'template-contract.log').read_text()
        require(all('undefined: ' + name in original for name in ['sqlPlaceholders', 'int64SQLArgs']),
                '没有独立模板契约的原始编译失败证据')
        old['template-contract'] = 'fail'
    for prefix, result in [('before-', old), ('', new)]:
        if current or not prefix:
            contract = 'template-contract' if prefix else 'green-contract'
            drawing = 'geometry' if prefix else 'green-geometry'
            if current:
                for base, label in [(extra, contract), (extra, drawing), (extra, drawing + '-go'),
                                    (logs, prefix + 'lead-verified'), (logs, prefix + 'visit-idx')]:
                    require((base / (label + '.exit')).read_text().strip() == '0', label + ' 专项退出码异常')
                check_geometry_replay(extra / (drawing + '-go.log'))
            result['template-contract'] = template_contract(runtime, extra / (contract + '.log'))
            geometry = runtime.python(contents(extra / (drawing + '.log')), 'geometry')
            geometry_results = defaultdict(list)
            for (_, name), state in geometry:
                geometry_results[name].append(state)
            result.update({name: single(states) for name, states in geometry_results.items()})

    script = contents(ROOT / 'service/scripts/check-lead-maintenance.sh')
    expected = ['PASS previews, consent eligibility, masked output, CRM warning']
    expected.extend('PASS ' + line.split("'")[1] for line in script if line.startswith("assert_sql '"))
    for prefix, result in [('before-', old), ('', new)]:
        visit = list(contents(logs / (prefix + 'visit-idx.log')))
        result['visit-index'] = 'pass' if (
            visit == ['1'] * 12 + ['checks_passed', '16']) else 'fail'
        lead = list(contents(logs / (prefix + 'lead-verified.log')))
        result['lead-maintenance'] = 'pass' if len(expected) == 17 and expected == lead else 'fail'


def signer_results(folder):
    # The contract owns matching/wrong subtests. The matching probe is also
    # executed as a separate top-level test, in a second Go process.
    require((folder / 'signer-go.exit').read_text().strip() == '0', '签名专项未成功')
    seen = Counter()
    expected = Counter({'': 2})
    for parent, children in SIGNER_CASES.items():
        expected[parent] = 1
        expected.update(parent + '/' + name for name in children)
    for line in contents(folder / 'signer-go.log'):
        event = json.loads(line)
        require(event['Package'] == 'service/route', '签名测试包不符')
        if event['Action'] in ('pass', 'fail', 'skip', 'build-fail'):
            require(event['Action'] == 'pass', '签名专项有失败或跳过')
            seen[event.get('Test', '')] += 1
    require(seen == expected, '签名专项或其子例缺失、重复')
    return {name: 'pass' for name in SIGNATURE}


def collect(logs, items, extra=None, java_base=None, java_final=None, renewal=False, six=False, seven=False):
    # Keep the original runtime parsers for TAP, Go JSON and unittest.
    import test_history_runtime as runtime

    old, before = run_results(runtime, logs, 'Base', ('h', 'check'), java_base)
    new, after = run_results(runtime, logs, 'Final', ('f', 'g'), java_final)
    special_results(runtime, logs, old, new, current=extra is not None)
    stages = before + after
    if six:
        for folder in ('Base', 'Final'):
            check_pc_children(runtime, contents(logs / folder / 'pc.log'))
    if renewal:
        old.update(signer_results(logs / 'Base'))
        new.update(signer_results(logs / 'Final'))
    if extra is not None:
        extra.extend(extra_rows(runtime, focus_cases(runtime, items, stages, renewal, six, seven), stages))
    sources = {p: (ROOT / p).read_text() for p in {row[3] for row in items}}
    names = {p: Counter(runtime.declaration(line, p) for line in text.splitlines()) for p, text in sources.items()}
    for row in items:
        path, name, anchor = row[3:]
        if anchor == '专项':
            if path.endswith('.py'):
                require(names[path][name] == 1, '专项声明缺失或重名 ' + name)
            yield row + ['—'] * 4 + [old.get(name, '未采集'), new.get(name, 'unseen')]
        else:
            hits = names[path][name] if anchor == '静态' else sources[path].count(anchor)
            require(hits == 1, '当前声明缺失或重名 ' + path + ' ' + name)
            key = runtime.key(path, name)
            special = [old[name], new[name]] if renewal and name in SIGNATURE else ['—', '—']
            yield row + [single(stage[key]) for stage in stages] + special


def verify(header, items, evidence, current=False, renewal=False):
    require(evidence[0] == header and [r[:6] for r in evidence[1:]] == items, '结果表与索引不一致')
    totals = {stage: Counter() for stage in STAGES}
    for row in evidence[1:]:
        path, name, anchor = row[3:6]
        results = row[6:]
        require(len(results) == len(STAGES), '运行结果列数错误 ' + name)
        for i, state in enumerate(results):
            if anchor == '专项':
                baseline = {'mini-check:tracking': 'pass', 'mini-typecheck': 'pass', 'template-contract': 'fail',
                            'visit-index': 'pass', 'lead-maintenance': 'pass'}
                wanted = ['—'] * 4 + ['pass' if current else baseline.get(name, '未采集'), 'pass']
                allowed = {wanted[i]}
            elif i >= 4:
                allowed = {'pass'} if renewal and name in SIGNATURE else {'—'}
            elif not current and i < 2 and Path(path).name.startswith(('p2-history-', 'p2_history_')):
                allowed = {'unseen'}
            elif name in SIGNATURE:
                allowed = {'pass', 'skip'}
            elif i % 2 == 0 and name == 'TestFullBatchMySQLFourFloorReplay':
                allowed = {'pass', 'child-skip'}
            elif i % 2 == 0 and name == 'TestComparisonReplayFourFloors':
                allowed = {'pass', 'skip'}
            else:
                allowed = {'pass'}
            require(state in allowed, f'{STAGES[i]} {path} {name} {state}')
            if i in (2, 3) and results[i-2] == 'pass':
                require(state == 'pass', '原通过项退化 ' + name)
            if state != '—':
                totals[STAGES[i]][state] += 1
    return totals


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    modes = parser.add_mutually_exclusive_group(required=True)
    modes.add_argument('--logs', type=Path)
    modes.add_argument('--verify', type=Path)
    parser.add_argument('--catalog', type=Path, default=ROOT / 'docs')
    parser.add_argument('--output', type=Path)
    parser.add_argument('--baseline', choices=('ab171824', CURRENT, RENEWAL, SIX, SEVEN), default='ab171824')
    parser.add_argument('--java-base', type=Path)
    parser.add_argument('--java-final', type=Path)
    args = parser.parse_args()
    seven = args.baseline == SEVEN
    six = seven or args.baseline == SIX
    renewal = six or args.baseline == RENEWAL
    current = renewal or args.baseline == CURRENT
    extra = None
    header, items = catalog(args.catalog)
    if six:
        require(binding_digest(items) == CATALOG_DIGEST, '改前 364 项历史映射发生漂移')
    if args.logs:
        require(args.output, '提取时请指定 --output')
        if current:
            require(args.java_base and args.java_final, '本轮提取需要两版 Surefire XML 目录')
            extra = []
        evidence = [header, *collect(args.logs, items, extra, args.java_base, args.java_final, renewal, six, seven)]
        write_rows(args.output, evidence)
    else:
        evidence = read(args.verify)
    totals = verify(header, items, evidence, current=current, renewal=renewal)
    if current:
        totals['重点补充'] = extra_evidence(args.output if args.logs else args.verify, items, extra, renewal, six, seven)
    print(json.dumps(totals, ensure_ascii=False, indent=2))


if __name__ == '__main__':
    main()
