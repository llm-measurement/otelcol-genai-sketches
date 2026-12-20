# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, patch

import qualify_litellm as qualify


class QualificationBoundaries(unittest.TestCase):
    def test_optimization_refuses_before_output_setup(self):
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / 'not-created'
            result = subprocess.run([sys.executable, '-B', '-O', qualify.__file__,
                                     '--output', str(output)], capture_output=True, text=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('without Python optimization', result.stderr)
            self.assertFalse(output.exists())

    def test_endpoint_and_checkout_refuse_before_litellm_import(self):
        for endpoint in ('https://127.0.0.1/v1/traces', 'http://example.invalid/v1/traces',
                         'http://key@localhost/v1/traces', 'http://localhost/v1/traces?secret=1'):
            with self.subTest(endpoint=endpoint), tempfile.TemporaryDirectory() as directory:
                output = Path(directory) / 'not-created'
                with patch('sys.argv', ['qualify', '--output', str(output), '--otlp-endpoint', endpoint]):
                    with self.assertRaises(SystemExit):
                        qualify.main()
                self.assertFalse(output.exists())
        with patch('sys.argv', ['qualify', '--output', str(qualify.SOURCE)]):
            with self.assertRaises(SystemExit):
                qualify.main()

    def test_otlp_export_never_follows_redirects_or_retries(self):
        for status in (200, 302, 500):
            with self.subTest(status=status), patch.object(qualify, 'HTTPConnection') as factory:
                connection = factory.return_value
                connection.getresponse.return_value = Mock(status=status)
                if status == 200:
                    qualify.export_fixture('http://127.0.0.1:4318/v1/traces', b'{}')
                else:
                    with self.assertRaises(AssertionError):
                        qualify.export_fixture('http://127.0.0.1:4318/v1/traces', b'{}')
                factory.assert_called_once_with('127.0.0.1', 4318, timeout=10)
                connection.request.assert_called_once_with('POST', '/v1/traces', b'{}',
                                                           {'Content-Type': 'application/json'})
                connection.close.assert_called_once()


if __name__ == '__main__':
    unittest.main()
