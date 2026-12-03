import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('pins', Path(__file__).with_name('check-alpine-package-pins.py'))
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class PinsTest(unittest.TestCase):
    def test_exact_version_across_repositories(self):
        self.assertEqual(m.verify({('libssl3', '3.5.10-r0'), ('tini', '0.19.0-r3')}, [
            'P:libssl3\nV:3.5.10-r0\n', 'P:tini\nV:0.19.0-r3\n']), 2)

    def test_present_package_with_wrong_version_is_not_a_pass(self):
        with self.assertRaisesRegex(ValueError, 'APK_PIN_UNAVAILABLE'):
            m.verify({('libssl3', '3.5.9-r1')}, ['P:libssl3\nV:3.5.10-r0\n'])

    def test_dockerfile_references_must_have_lock_entries(self):
        with self.assertRaises(KeyError):
            m.requested('', '"curl=${ALPINE_CURL_VERSION}"')


if __name__ == '__main__':
    unittest.main()
