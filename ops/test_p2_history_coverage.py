"""错误对照只使用临时目录内的模拟日志，不依赖本机环境或线上数据。"""
import json
import tempfile
import unittest
from pathlib import Path

import p2_history_coverage as coverage
import test_history_runtime as runtime


class HistoryRenewalTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.logs = Path(temp.name)

    def test_current_baseline_requires_existing_p2_cases_and_both_template_contracts(self):
        head = ['x'] * 6 + list(coverage.STAGES)
        test = ['2', '', '', 'service/model/p2_history_template_test.go', 'TestOne', '静态']
        contract = ['', 'hash', '', 'service/scripts/test-template-update.sh', 'template-contract', '专项']
        items = [test, contract]
        old = [head, test + ['unseen'] * 2 + ['pass'] * 2 + ['—'] * 2, contract + ['—'] * 4 + ['fail', 'pass']]
        coverage.verify(head, items, old)
        with self.assertRaises(ValueError):
            coverage.verify(head, items, old, current=True)
        current = [head, test + ['pass'] * 4 + ['—'] * 2, contract + ['—'] * 4 + ['pass'] * 2]
        coverage.verify(head, items, current, current=True)
        for row, column in [(1, 6), (1, 7), (2, 10), (2, 11)]:
            broken = [r[:] for r in current]
            broken[row][column] = 'fail'
            with self.subTest(row=row, column=column), self.assertRaises(ValueError):
                coverage.verify(head, items, broken, current=True)

    def test_passing_parent_does_not_hide_deleted_or_skipped_subtests(self):
        (self.logs / 'h-go.exit').write_text('0')
        parent = 'TestP2HistorySixteenImageGallery'
        for last, expected in [(None, 'missing-child'), ('skip', 'child-skip'), ('fail', 'child-fail'), ('pass', 'pass')]:
            events = [(f'{parent}/provider-{n}', 'pass') for n in [15, 16]]
            if last:
                events.append((parent + '/provider-17', last))
            events.append((parent, 'pass'))
            (self.logs / 'h-go.log').write_text('\n'.join(
                json.dumps({'Action': state, 'Test': name, 'Package': 'service/contentimport'}) for name, state in events))
            with self.subTest(last=last):
                results = list(coverage.go_results(runtime, self.logs, 'h'))
                self.assertEqual(results, [(('service/contentimport', parent), expected)])

    def test_geometry_needs_its_own_completed_go_replay_with_both_workflows(self):
        log = self.logs / 'geometry-go.log'
        rows = [
            '--- PASS: TestComparisonReplayFourFloors (1s)',
            '--- PASS: TestFullBatchMySQLFourFloorReplay (1s)',
            '    --- PASS: TestFullBatchMySQLFourFloorReplay/continuous (1s)',
            '    --- PASS: TestFullBatchMySQLFourFloorReplay/resume (1s)',
            'ok  service/agent  4s',
        ]
        log.write_text('\n'.join(rows))
        coverage.check_geometry_replay(log)
        for broken in [rows[:-1], rows[:-2] + rows[-1:], rows + rows[2:3], rows + ['--- SKIP: child (1s)']]:
            log.write_text('\n'.join(broken))
            with self.assertRaises(ValueError):
                coverage.check_geometry_replay(log)

    def test_junit_cases_are_read_individually_and_compared_with_maven_summary(self):
        name = 'cn.iyque.phase1.CustomerIntegrationTest'
        log = [f'[INFO] Tests run: 1, Failures: 0, Errors: 0, Skipped: 0, Time elapsed: 1 s - in {name}']
        xml = self.logs / ('TEST-' + name + '.xml')
        def write_case(content='', count=1):
            case = f'<testcase classname="{name}" name="protectManualEdit">{content}</testcase>'
            xml.write_text(f'<testsuite name="{name}" tests="{count}" errors="0" failures="0" skipped="0">{case * count}</testsuite>')
        write_case()
        self.assertEqual(list(coverage.java_results(self.logs, log, [name])), [((name, 'protectManualEdit'), 'pass')])
        for fault in ['<skipped/>', '<error/>', '<failure/>']:
            write_case(fault)
            with self.subTest(fault=fault), self.assertRaises(ValueError):
                list(coverage.java_results(self.logs, log, [name]))
        write_case(count=2)
        with self.assertRaises(ValueError):
            list(coverage.java_results(self.logs, log, [name]))
        write_case()
        with self.assertRaises(ValueError):
            list(coverage.java_results(self.logs, [], [name]))

    def test_binding_is_not_evidence_and_a_missing_runtime_row_never_passes(self):
        items = [
            ['项目确认', 'service/tracking/project_status_policy_test.go', 'TestOne', '静态'],
            ['旧 PC', 'customer-management/frontEnd/pc/tests/j28-forms.test.mjs', 'validates', '静态'],
        ]
        rows = [items[0] + ['pass'] * 4, items[1] + ['unseen', '—', 'pass', '—']]
        coverage.verify_extra(items, rows)
        for change in [rows[:-1], rows + rows, rows[::-1], [rows[0], items[1] + ['unseen', '—', 'unseen', '—']]]:
            with self.assertRaises(ValueError):
                coverage.verify_extra(items, change)
        for state in ['skip', 'child-skip', 'fail', 'unseen', 'ambiguous']:
            with self.subTest(state=state), self.assertRaises(ValueError):
                coverage.verify_extra(items, [items[0] + ['pass', 'pass', 'pass', state], rows[1]])

    def test_million_event_fixture_is_mandatory_in_both_extended_runs(self):
        item = ['分享追踪', 'service/tracking/visit_deep_mysql_test.go', 'TestVisitDeepPageMySQLReadBound', '静态']
        coverage.verify_extra([item], [item + ['skip', 'pass', 'skip', 'pass']])
        for states in [['skip', 'skip', 'skip', 'pass'], ['skip', 'pass', 'skip', 'skip']]:
            with self.subTest(states=states), self.assertRaises(ValueError):
                coverage.verify_extra([item], [item + states])

    def test_new_go_test_only_enters_the_new_version_and_needs_both_runs(self):
        item = ['项目确认', 'service/tracking/j28_history_confirmation_test.go', 'TestJ28ConfirmerReplacementDuringFeedbackReview', '静态']
        coverage.verify_extra([item], [item + ['unseen', 'unseen', 'pass', 'pass']])
        for states in [['pass'] * 4, ['unseen', 'unseen', 'unseen', 'pass'], ['unseen', 'unseen', 'pass', 'skip']]:
            with self.subTest(states=states), self.assertRaises(ValueError):
                coverage.verify_extra([item], [item + states])

    def test_supplement_cannot_shrink_when_both_tables_are_truncated(self):
        path = self.logs / 'history.tsv'
        with self.assertRaisesRegex(ValueError, '813'):
            coverage.extra_evidence(path, [], [])

    def test_dynamic_pc_case_needs_all_expected_expansions(self):
        source = ["test(child + ' stays open', async () => {})"]
        labels = ['aev stays open', 'synch stays open']
        rows = list(coverage.pc_cases(runtime, 'j28-conversation.test.mjs', source, labels))
        self.assertEqual([name for name, anchor in rows], labels)
        for broken in [labels[:1], labels + ['other stays open'], ['other']]:
            with self.assertRaises(ValueError):
                list(coverage.pc_cases(runtime, 'j28-conversation.test.mjs', source, broken))


class FavoriteSearchRenewalTests(unittest.TestCase):
    def test_signed_contract_needs_both_packages_and_every_child(self):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder)
            names = [n for p, children in coverage.SIGNER_CASES.items() for n in [p, *(p + '/' + c for c in children)]]
            log = path / 'signer-go.log'
            def save(events):
                log.write_text('\n'.join(json.dumps(dict(Package='service/route', Test=n, Action=a)) for n, a in events))
            (path/'signer-go.exit').write_text('0')
            passed = [(n, 'pass') for n in names] + [('', 'pass'), ('', 'pass')]
            save(passed)
            self.assertEqual(set(coverage.signer_results(path)), coverage.SIGNATURE)
            for broken in [passed[1:], passed[:-1], passed + passed[:1], passed[1:] + [(names[0], 'skip')],
                           passed[:1] + passed[2:], passed[:1] + [(names[1], 'fail')] + passed[2:]]:
                save(broken)
                with self.assertRaises(ValueError):
                    coverage.signer_results(path)
            save(passed)
            (path/'signer-go.exit').write_text('1')
            with self.assertRaises(ValueError):
                coverage.signer_results(path)

    def test_new_baseline_must_reexecute_prior_tests_and_separate_signed_evidence(self):
        base = ['旧 PC', coverage.PC_TESTS+'/j28-config.test.mjs', 'original', '静态']
        new = ['旧 PC', coverage.PC_TESTS+'/production-assets.test.mjs', 'new', '静态']
        rows = [base+['pass', '—', 'pass', '—'], new+['unseen', '—', 'pass', '—']]
        coverage.verify_extra([base,new], rows, renewal=True)
        rows[0][4] = 'unseen'
        with self.assertRaises(ValueError):
            coverage.verify_extra([base,new], rows, renewal=True)
        head = ['']*6 + list(coverage.STAGES)
        signature = ['', '', '', 'service/route/profile_client_signature_test.go', sorted(coverage.SIGNATURE)[0], '静态']
        for status in ['—','skip','fail','pass']:
            evidence = [head, signature + ['skip']*4 + ['pass', status]]
            with self.subTest(status=status):
                if status == 'pass':
                    coverage.verify(head, [signature], evidence, current=True, renewal=True)
                else:
                    with self.assertRaises(ValueError):
                        coverage.verify(head, [signature], evidence, current=True, renewal=True)


class SixPageCoverageTests(unittest.TestCase):
    def test_prior_go_and_pc_are_required_in_both_runs_but_new_page_behaviors_are_extra(self):
        original = ['可见性与授权', 'service/route/favorite_search_plan_mysql_test.go', 'prior', '静态']
        pc = ['旧 PC', coverage.RENEWAL_PC, 'production', '静态']
        page = ['可见性与授权', 'miniprogram/tests/six-history-public-pages.test.js', 'added', '静态']
        items = [original, pc, page]
        rows = [original + ['pass'] * 4, pc + ['pass', '—', 'pass', '—'], page + ['unseen', '—', 'pass', '—']]
        coverage.verify_extra(items, rows, renewal=True, six=True)
        for index, column, status in [(0, 4, 'unseen'), (0, 5, 'skip'), (1, 4, 'unseen'), (1, 6, 'fail'),
                                      (2, 4, 'pass'), (2, 6, 'skip'), (2, 6, 'unseen')]:
            changed = [r[:] for r in rows]
            changed[index][column] = status
            with self.subTest(index=index, column=column, status=status), self.assertRaises(ValueError):
                coverage.verify_extra(items, changed, renewal=True, six=True)

    def test_nested_pc_build_results_must_each_run_and_pass_even_with_green_parent(self):
        children = ['    ok ' + str(index) + ' - ' + name for index, name in enumerate(coverage.PC_BUILD_CHILDREN, 1)]
        parent = ['ok 1 - 真实生产包的样式、按需入口和脚本体积', '# duration_ms 123']
        coverage.check_pc_children(runtime, children + parent)
        for changed in [children[:-1], children + children[:1], children[:-1] + [children[-1] + ' # SKIP'],
                        children[:-1] + [children[-1].replace('ok ', 'not ok ')],
                        children[:-1] + [children[-1].lstrip()]]:
            with self.assertRaises(ValueError):
                coverage.check_pc_children(runtime, changed + parent)

    def test_paired_tables_cannot_silently_swap_a_case_while_preserving_group_counts(self):
        cases = [['组', 'path', 'case A', '静态'], ['组', 'path', 'case B', '静态']]
        fixed = coverage.binding_digest(cases)
        self.assertEqual(fixed, coverage.binding_digest(list(reversed(cases))))
        self.assertNotEqual(fixed, coverage.binding_digest([cases[0], ['组', 'path', 'another', '静态']]))


class SevenHistoryCoverageTests(unittest.TestCase):
    def test_seven_must_repeat_six_pages_and_run_all_new_go_cases_twice(self):
        prior = ['可见性与授权', coverage.SIX_PAGE, 'page', '静态']
        new = ['可见性与授权', 'miniprogram/tests/seven-history-share.test.js', 'share', '静态']
        ddl = ['模板读写', 'service/template_rank_migration_test.go', 'migration', '静态']
        items = [prior, new, ddl]
        rows = [prior + ['pass','—','pass','—'], new + ['unseen','—','pass','—'],
                ddl + ['unseen','unseen','pass','pass']]
        coverage.verify_extra(items, rows, renewal=True, six=True, seven=True)
        for i, j, value in [(0,4,'unseen'), (1,6,'skip'), (2,6,'fail'), (2,7,'skip')]:
            broken = [r[:] for r in rows]
            broken[i][j] = value
            with self.subTest(row=i, col=j), self.assertRaises(ValueError):
                coverage.verify_extra(items, broken, renewal=True, six=True, seven=True)


if __name__ == '__main__':
    unittest.main()
