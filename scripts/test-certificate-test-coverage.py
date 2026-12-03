import importlib.util
import json
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location("coverage", Path(__file__).with_name("check-certificate-test-coverage.py"))
coverage = importlib.util.module_from_spec(spec)
spec.loader.exec_module(coverage)


class CoverageTest(unittest.TestCase):
    def events(self):
        return [{"Package": coverage.PACKAGE, "Test": name, "Action": "pass"} for name in coverage.REQUIRED] + [{"Package": coverage.PACKAGE, "Action": "pass"}]

    def run_events(self, events):
        return coverage.check(map(json.dumps, events))

    def test_complete(self):
        self.assertEqual(self.run_events(self.events()), 8)

    def test_empty_filtered_or_other_package(self):
        for events in ([], self.events()[1:], [dict(e, Package="other") for e in self.events()]):
            with self.assertRaises(AssertionError): self.run_events(events)

    def test_failure_skip_or_missing_package_completion(self):
        for events in (self.events()[:-1], self.events() + [{"Action": "fail"}], self.events() + [{"Test": next(iter(coverage.REQUIRED)), "Action": "skip"}]):
            with self.assertRaises(AssertionError): self.run_events(events)


if __name__ == "__main__": unittest.main()
