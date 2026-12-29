"""Protect the required P2 Go results. These synthetic events are only parser tests."""
import contextlib
from io import StringIO
import json
from pathlib import Path
import runpy
import subprocess
import unittest
from unittest.mock import patch


gate = runpy.run_path(str(Path(__file__).with_name('check-p2.py')))
groups = {key: names for key, names in gate['cases']().items() if key.startswith('service/')}
fixtures = dict.fromkeys([
    'JDLG_TEMPLATE_VIEWS_MYSQL_TEST_DSN', 'JDLG_TEST_MYSQL_DSN', 'JDLG_OPEN_MYSQL_DSN', 'JDLG_TEMPLATE_TEST_MYSQL_DSN',
    'TEMPLATE_BUDGET_MYSQL_TEST_DSN', 'JDLG_WALLET_TEST_MYSQL_DSN', 'JDLG_PAYMENT_TEST_MYSQL_DSN',
], 'fixture')
events = []
for package, cases in groups.items():
    events.append(dict(Package=package, Action='start'))
    for case in sorted(cases):
        events.extend(dict(Package=package, Test=case, Action=action) for action in ('run', 'pass'))
    events.append(dict(Package=package, Action='pass'))


def verify(records):
    with contextlib.redirect_stdout(StringIO()):
        gate['check_go'](map(json.dumps, records), groups)


class GoReceiptTests(unittest.TestCase):
    def test_complete_run(self):
        self.assertEqual(sum('/' not in name for cases in groups.values() for name in cases), 88)
        self.assertEqual(sum('/' in name for cases in groups.values() for name in cases), 41)
        verify(events)

    def test_every_case_and_child_is_required(self):
        for group, names in groups.items():
            for name in names:
                with self.subTest(package=group, case=name), self.assertRaises(ValueError):
                    verify(e for e in events if (e['Package'], e.get('Test')) != (group, name))

    def test_bad_events(self):
        for action in ('skip', 'fail', 'build-fail'):
            with self.subTest(status=action), self.assertRaises(ValueError):
                verify([*events, dict(Package='service/route', Action=action, Test='TestExtra')])
        for incomplete in (events[1:], events[:-1], events[:1] + events[2:], events + events[1:3],
                           events + [dict(Package='service/unexpected', Action='pass')]):
            with self.assertRaises(ValueError):
                verify(incomplete)

    def test_wrong_package(self):
        with self.assertRaises(ValueError):
            verify(dict(e, Package='service/route') if e.get('Test') == 'TestHistoryGapImportRestartMySQL'
                   else e for e in events)

    @patch.dict('os.environ', fixtures, clear=True)
    @patch('subprocess.run')
    def test_race_and_test_selection(self, run):
        run.return_value = subprocess.CompletedProcess([], 0, stdout='\n'.join(map(json.dumps, events)))
        with contextlib.redirect_stdout(StringIO()):
            gate['go'](gate['cases']())
        command = run.call_args.args[0]
        for flag in ('-race', '-count=1', '-json', '-mod=readonly', '-timeout=6m'):
            self.assertIn(flag, command)
        selection = command.index('-run') + 1
        self.assertIn('TestHistoryGapImportRestartMySQL', command[selection])
        self.assertIn('TestRecentTemplateViewsWithMySQL', command[selection])
        self.assertNotIn('TestComparisonReplayFourFloors', command[selection])
        self.assertEqual(set(command[selection + 1:]), set(groups))

    @patch.dict('os.environ', fixtures, clear=True)
    @patch('subprocess.run')
    def test_nonzero_exit_fails_even_with_complete_events(self, run):
        run.return_value = subprocess.CompletedProcess(['go', 'test'], 1, stdout='\n'.join(map(json.dumps, events)))
        with contextlib.redirect_stderr(StringIO()), self.assertRaises(subprocess.CalledProcessError):
            gate['go'](gate['cases']())


if __name__ == '__main__':
    unittest.main()
