"""The main branch and the old optimized branch have distinct business rules."""
import json
import unittest

import main_history as main


class MainHistoryTests(unittest.TestCase):
    def test_current_tree_preserves_all_required_historical_declarations(self):
        originals = main.replay.origins()
        selected = main.declarations(main.replay.ROOT, originals, main.bindings(originals), False)
        self.assertEqual(len(selected), 189)
        catalog = main.catalog
        self.assertEqual(len(catalog.declarations(main.replay.ROOT, catalog.bindings(), False)), 364)

    def test_agent_delivery_maps_both_historical_behaviors_to_distinct_current_checks(self):
        originals = main.replay.origins()
        path = 'miniprogram/tests/agent-pages.test.js'
        old = next(row[4] for row in originals if row[1] == '11')
        first = 'completed architectural PDFs follow the latest drawing, previous files open in history'
        second = 'completed architectural PDFs follow selected drawings and older versions stay in history'
        original_links = main.bindings(originals, base=True)
        current_links = main.bindings(originals)
        self.assertEqual([(a[0], a[1], b[4]) for a, b in zip(original_links, current_links) if a != b],
                         [('11', path, first)])
        self.assertEqual(main.catalog.agent_title(path, old, False), second)
        self.assertEqual(main.catalog.agent_title(path, old, True), old)
        self.assertEqual(main.catalog.agent_title('other.js', old, False), old)
        self.assertEqual([r[-1] for r in main.catalog.bindings() if r[0] == '11'], [first])
        self.assertEqual([r[-1] for r in main.catalog.bindings(base=True) if r[0] == '11'],
                         [r[4] for r in original_links if r[0] == '11'])
        selected = main.declarations(main.replay.ROOT, originals, current_links, False)
        self.assertIn((path, first), selected)
        self.assertIn((path, second), selected)

    def test_keep_original_bindings_and_only_remap_three_image_rules(self):
        originals = main.replay.origins()
        rows = main.bindings(originals, base=True)
        self.assertEqual(len(rows), 240)
        current = main.bindings(originals)
        self.assertEqual([r[:4] for r in current], [r[:4] for r in rows])
        self.assertEqual({r[0] for r in current if r[2] != r[4]}, {'11', '106', '107', '108'})
        self.assertEqual(len({tuple(r[1:3]) for r in rows}), 187)
        self.assertEqual({r[0] for r in rows if r[2] != r[4]}, {'106', '107', '108'})
        self.assertEqual({r[4] for r in rows if r[0] == '106'}, {'TestLaoZhangWebUsesPreviousVIPAsFirstFallback'})
        self.assertEqual(sum(row[4] == 'TestImageAttemptsDoNotReplayUnknownOutcome' for row in rows), 1)
        self.assertEqual(sum(row[4] == 'TestImageFallbackDoesNotReplayUncertainOrCompletedSlot' for row in rows), 1)

    def test_a_deleted_case_or_a_duplicate_registration_cannot_succeed(self):
        self.assertEqual(main.status(['pass']), 'pass')
        for results in ([], ['pass', 'pass'], ['skip'], ['pass', 'skip'], ['fail']):
            with self.subTest(results=results), self.assertRaises(ValueError):
                main.status(results)

    def test_tap_requires_consistent_totals_and_rejects_children_skipped_by_parent(self):
        log = ['TAP version 13', '    ok 1 - sub', 'ok 1 - root', '1..1', '# tests 2',
               '# pass 2', '# fail 0', '# cancelled 0', '# skipped 0', '# todo 0', '# duration_ms 1']
        self.assertEqual(main.app_passes(log), ['root'])
        for bad in (log[:-1], log + ['# tests 2'], log[:1] + log[2:],
                    [s.replace('sub', 'sub # SKIP') for s in log],
                    [s.replace('# pass 2', '# pass 1') for s in log]):
            with self.assertRaises(ValueError):
                main.app_passes(bad)

    def test_a_go_parent_cannot_hide_missing_failing_or_repeated_children(self):
        name = 'TestP2HistorySixteenImageGallery'
        package = 'service/contentimport'
        def event(action, suffix=''):
            return json.dumps({'Package': package, 'Action': action,
                               'Test': name + suffix if suffix is not None else ''})
        children = [event('pass', '/provider-' + str(i)) for i in range(15, 18)]
        def result(events):
            return main.go_passes([event('start', None), *events, event('pass'), event('pass', None)], package, [name])
        self.assertEqual(result(children), [name])
        for bad in (children[:-1], children + children, children + [event('skip', '/other')],
                    children + [event('fail', '/other')]):
            with self.assertRaises(ValueError):
                result(bad)


class MainCatalogTests(unittest.TestCase):
    def test_all_catalog_rows_survive_including_refund_handoff_change(self):
        import main_history_catalog as catalog
        rows = catalog.bindings()
        self.assertEqual(len(rows), 364)
        self.assertEqual(len({tuple(r[-2:]) for r in rows}), 364)
        changed = {r[4]: r[-1] for r in rows if r[4] != r[-1]}
        self.assertEqual(len(changed), 5)
        previous = catalog.bindings(base=True)
        self.assertEqual(len({tuple(r[-2:]) for r in previous}), 364)
        self.assertEqual(len([r for r in previous if r[4] != r[-1]]), 4)
        self.assertEqual([(a[0], a[3]) for a, b in zip(previous, rows) if a != b],
                         [('11', 'miniprogram/tests/agent-pages.test.js')])
        self.assertEqual(changed['TestReleaseVirtualPayRefundRestoresOnceAndRejectsStaleReceipt'],
                         'TestRechargeRefundUnknownKeepsSingleDebitUntilVerifiedMySQL')
        self.assertEqual({r[0] for r in rows if r[-1] in main.IMAGES.values()}, {'106', '107', '108'})

    def test_sql_evidence_rejects_missing_or_repeated_assertions(self):
        import main_history_catalog as catalog
        visit = ['1'] * 12 + ['checks_passed', '16']
        expected = ['PASS ' + str(n) for n in range(17)]
        self.assertTrue(catalog.sql_checks(visit, expected, expected))
        for missing, extra in [(visit[:-1], expected), (visit, expected[:-1]), (visit, expected + expected[:1])]:
            with self.assertRaises(ValueError):
                catalog.sql_checks(missing, extra, expected)

    def test_two_geometry_workflows_need_their_own_subtests(self):
        import main_history_catalog as catalog
        full = 'TestFullBatchMySQLFourFloorReplay'
        lines = ['--- PASS: ' + full + sub + ' (1s)' for sub in ['/continuous', '/resume', '']]
        self.assertTrue(catalog.full_replay(lines + ['ok  service/agent 2s']))
        for bad in [lines[1:], lines + ['--- SKIP: duplicate'], lines[:-1]]:
            with self.assertRaises(ValueError):
                catalog.full_replay(bad + ['ok  service/agent 2s'])

    def test_python_report_requires_all_completed_cases(self):
        lines = ['test_a (fixture.Case) ... ok', 'test_b (fixture.Case) ... ok',
                 'Ran 2 tests in 0.001s', 'OK']
        self.assertEqual(main.python_passes(lines), ['test_a', 'test_b'])
        for bad in (lines[1:], lines[:-1], lines + ['OK'], [lines[0], *lines],
                    [s.replace('test_b', 'test_a') for s in lines]):
            with self.assertRaises(ValueError):
                main.python_passes(bad)

    def test_geometry_report_cannot_reuse_the_other_workflows_inputs(self):
        import main_history_catalog as catalog
        previous = 'ef09c98d567384e3070664eda50ada2044688059c84b303ca5a34728c77c8b6c'
        old = 'f90b2b4f3ba192d5bbd8a4687e02de45bc96a0a7ee00300025e974f4da7f59d0'
        rooms = 'b8e5039333ef6ead28ab6c6c2888729bd8bfd2f48d0d8f88bc1f1d9a6bf2bc2a'
        pair = [f'fixture-sha256 {previous} {old}']
        current = [f'fixture-sha256 {previous} {rooms}']
        catalog.fixture_identity('geometry', pair)
        catalog.fixture_identity('room-geometry', current)
        for bad in (pair + pair, current, [], [f'fixture-sha256 {old} {previous}']):
            with self.assertRaises(ValueError):
                catalog.fixture_identity('geometry', bad)

    def test_full_go_run_proves_both_geometry_children_and_separate_comparison(self):
        package = 'service/agent'
        path = package + '/replay_test.go'
        full = 'TestFullBatchMySQLFourFloorReplay'
        comparison = 'TestComparisonReplayFourFloors'
        selected = {(path, full), (path, comparison)}
        def event(action, title=''):
            return json.dumps({'Package': package, 'Action': action, 'Test': title})
        passed = [event('start'), event('pass', full + '/continuous'), event('pass', full + '/resume'),
                  event('pass', full), event('pass', comparison), event('pass')]
        self.assertEqual(main.extended(passed, selected), selected)
        for bad in [passed[1:], passed[:-1], passed[:2] + passed[3:], passed[:4] + passed[5:],
                    passed + [event('skip', full + '/broken')], passed + [event('pass', comparison)],
                    passed + [event('fail', 'TestOther')]]:
            with self.assertRaises(ValueError):
                main.extended(bad, selected)
