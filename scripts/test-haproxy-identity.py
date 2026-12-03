import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('identity', Path(__file__).with_name('verify-haproxy-identity.py'))
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)


class IdentityTest(unittest.TestCase):
    def setUp(self):
        self.pins = {'haproxy': {'version': '3.5.0', 'sha256': 'a' * 64},
                     'aws-lc': {'version': '5.15.0', 'sha256': 'b' * 64}}
        self.labels = {'org.pasturestack.haproxy.version': '3.5.0',
                       'org.pasturestack.haproxy.source-sha256': 'a' * 64,
                       'org.pasturestack.aws-lc.version': '5.15.0',
                       'org.pasturestack.aws-lc.source-sha256': 'b' * 64}
        self.details = 'HAProxy version 3.5.0-012abc 2026/12/02\nBuilt with AWS-LC 5.15.0\nBuilt with Lua 5.4.8\n'

    def test_exact_reviewed_target_passes(self):
        self.assertTrue(m.verify(self.pins, self.labels, self.details, 'libc.so')['identityMatchedReviewedPins'])

    def test_old_label_and_old_binary_cannot_pass_by_agreeing(self):
        self.labels['org.pasturestack.haproxy.version'] = '3.4.9'
        with self.assertRaisesRegex(ValueError, 'reviewed target'):
            m.verify(self.pins, self.labels, self.details.replace('3.5.0', '3.4.9'), '')

    def test_new_label_cannot_hide_old_binary(self):
        with self.assertRaisesRegex(ValueError, 'Executed HAProxy'):
            m.verify(self.pins, self.labels, self.details.replace('3.5.0', '3.4.9'), '')

    def test_similar_version_prefix_fails(self):
        with self.assertRaisesRegex(ValueError, 'Executed HAProxy'):
            m.verify(self.pins, self.labels, self.details.replace('3.5.0', '3.5.01'), '')

    def test_wrong_source_hash_fails(self):
        self.labels['org.pasturestack.haproxy.source-sha256'] = 'c' * 64
        with self.assertRaisesRegex(ValueError, 'source hash'):
            m.verify(self.pins, self.labels, self.details, '')

    def test_wrong_tls_version_fails(self):
        with self.assertRaisesRegex(ValueError, 'TLS library'):
            m.verify(self.pins, self.labels, self.details.replace('5.15.0', '5.14.0'), '')

    def test_wrong_lua_abi_fails(self):
        with self.assertRaisesRegex(ValueError, 'Lua'):
            m.verify(self.pins, self.labels, self.details.replace('5.4.8', '5.5.0'), '')

    def test_dynamic_tls_fails(self):
        with self.assertRaisesRegex(ValueError, 'dynamic TLS'):
            m.verify(self.pins, self.labels, self.details, 'libssl.so.3')

    def test_service_label_and_binary_must_match_release_exactly(self):
        labels = {'org.opencontainers.image.version': 'v0.9.37'}
        m.verify_service('v0.9.37', labels, 'lb-controller version v0.9.37 (go1.27.4)')
        for banner in ('lb-controller version v0.9.36', 'lb-controller version v0.9.370'):
            with self.assertRaises(ValueError):
                m.verify_service('v0.9.37', labels, banner)
        with self.assertRaises(ValueError):
            m.verify_service('v0.9.37', {'org.opencontainers.image.version': 'v0.9.36'}, 'v0.9.37')


if __name__ == '__main__':
    unittest.main()
