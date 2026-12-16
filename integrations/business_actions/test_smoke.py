"""Diagnostics for the README smoke test, without a running service."""

from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

from integrations.business_actions import smoke


class SmokeTest(unittest.TestCase):
    def test_missing_binaries_explain_how_to_build(self):
        with tempfile.TemporaryDirectory() as tmp, patch.object(smoke, "ROOT", Path(tmp)):
            with self.assertRaisesRegex(RuntimeError, "make build"):
                smoke.main()

    def test_missing_command_names_the_example(self):
        with patch.object(Path, "read_text", return_value="# No commands"):
            with self.assertRaisesRegex(AssertionError, "README.md: missing scene create for outbound-comms"):
                smoke.check_examples(Path("."), {})

    def test_cli_failure_keeps_original_line_number_and_omits_private_output(self):
        example = "guardrailctl scene \\\n  create\n\nguardrailctl outdated\n"
        scene = b'{"scene":{"key":"outbound-comms"},"revision":{"id":"rev_1"}}'
        results = [subprocess.CompletedProcess([], 0, scene),
                   subprocess.CompletedProcess([], 2, b"private stdout", b"private stderr")]
        with patch.object(Path, "read_text", return_value=example), \
                patch.object(subprocess, "run", side_effect=results):
            with self.assertRaisesRegex(RuntimeError, "README.md:4: guardrailctl exited 2") as error:
                smoke.check_examples(Path("."), {})
        self.assertNotIn("private", str(error.exception))
