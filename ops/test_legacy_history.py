"""覆盖原记录、旧声明和现行执行三种独立失败。仅使用固定清单或进程内模拟回执。"""
from collections import Counter
import json
import unittest

import legacy_history as history
import replay_legacy_history as replay


class LegacyHistoryTests(unittest.TestCase):
    def test_both_move_picker_commits_remain_independent_obligations(self):
        rows = replay.origins()
        self.assertEqual(len(rows), 118)
        repeated = [row for row in rows if row[1] == '73']
        self.assertEqual({r[2][:12] for r in repeated}, {'c35b8e3e69b4', '09b38a6df381'})
        self.assertEqual(len({tuple(r[3:5]) for r in repeated}), 1)
        self.assertEqual(Counter(r[7] for r in rows)['规则变更'], 85)

    def test_original_tap_rejects_skips_incomplete_runs_and_duplicate_titles(self):
        lines = ['ok 1 - title', '# tests 1', '# pass 1', '# fail 0',
                 '# skipped 0', '# cancelled 0', '# todo 0', '# duration_ms 2']
        self.assertEqual(replay.node_passes(lines), ['title'])
        for bad in (lines[:-1], [lines[0] + ' # SKIP', *lines[1:]], [lines[0], *lines],
                    ['not ok 1 - title', *lines[1:]], lines[:4] + ['# skipped 1'] + lines[5:]):
            with self.assertRaises(ValueError):
                replay.node_passes(bad)

    def test_original_go_package_success_does_not_hide_skips_or_wrong_package(self):
        def event(action, title=''):
            return json.dumps({'Package': 'service/p', 'Action': action, 'Test': title})
        lines = [event('start'), event('pass','TestOne/x'), event('pass','TestOne'), event('pass')]
        self.assertEqual(replay.go_passes(lines, 'service/p', ['TestOne']), ['TestOne/x','TestOne'])
        for bad in (lines[:-1], [lines[0],event('skip','TestOne/x'),*lines[2:]],
                    [lines[0],event('fail','TestOne/x'),*lines[2:]], lines+[lines[2]]):
            with self.assertRaises(ValueError):
                replay.go_passes(bad,'service/p',['TestOne'])
        with self.assertRaises(ValueError):
            replay.go_passes(lines, 'service/other', ['TestOne'])

    def test_original_source_must_match_path_line_and_git_blob(self):
        content = b"test('one', () => {})\n"
        row = ['1','2','a'*40,'miniprogram/tests/t.test.js','one','1',replay.digest(content),'规则变更']
        replay.check_source(row, content)
        for bad in (content+b' ', content.replace(b'one',b'two')):
            with self.assertRaises(ValueError):
                replay.check_source(row, bad)
        for i, value in [(4,'two'),(5,'2'),(6,'0'*64)]:
            changed = row.copy()
            changed[i] = value
            with self.assertRaises(ValueError):
                replay.check_source(changed, content)

    def test_legacy_go_binding_requires_both_rounds_even_if_a_parent_passed(self):
        binding = ['106','service/component/case_test.go','TestOriginal','静态','已有']
        key = ('service/component','TestOriginal')
        stages = [{key:['pass']} for _ in range(4)]
        self.assertEqual(history.observe(binding,stages), ['pass']*4)
        for i in range(4):
            for states in ([], ['skip'], ['fail'], ['child-skip'], ['pass','pass']):
                changed = stages.copy()
                changed[i] = {key:states}
                with self.assertRaises(ValueError):
                    history.observe(binding,changed)

    def test_new_title_is_absent_from_baseline_and_must_run_once_in_current_suite(self):
        binding = ['13','miniprogram/tests/test.test.js','same title','静态','新增']
        key = ('mini','same title')
        result = {key:['pass']}
        self.assertEqual(history.observe(binding,[{}, {}, result, {}]),['unseen','—','pass','—'])
        for stages in ([result,{},result,{}],[{},{},{},{}],[{},{},{('admin','same title'):['pass']},{}]):
            with self.assertRaises(ValueError):
                history.observe(binding,stages)

    def test_case_links_must_not_be_interchanged_even_if_both_checks_passed(self):
        bindings = [['2','background/scripts/example.test.mjs','one','静态','已有'],
                    ['3','background/scripts/example.test.mjs','two','静态','已有']]
        rows = [b+['pass','—','pass','—'] for b in bindings]
        history.check_links(bindings, rows)
        changed = [row.copy() for row in rows]
        changed[0][2],changed[1][2] = changed[1][2],changed[0][2]
        for bad in (changed, rows[:1], rows + [rows[1]]):
            with self.assertRaises(ValueError):
                history.check_links(bindings, bad)
