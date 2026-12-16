"""Regression checks for local demo credential handling and lifecycle."""

import contextlib
import importlib.util
import io
from pathlib import Path
import unittest
from unittest.mock import Mock, patch


spec = importlib.util.spec_from_file_location("agent_demo_smoke", Path(__file__).with_name("smoke.py"))
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)


class DemoLifecycleTests(unittest.TestCase):
    def test_gate_error_summary_reports_failure_without_credentials(self):
        detail = demo.gate_error_summary(
            "Traceback (most recent call last):\n"
            "Jenkins Guardrail adapter stopped: secret-token failed. Inspect the Run.\n",
            ["secret-token"])
        self.assertIn("Jenkins Guardrail adapter stopped:", detail)
        self.assertIn("[REDACTED_SECRET]", detail)
        self.assertNotIn("secret-token", detail)
        self.assertEqual(demo.gate_error_summary("unexpected output", []), "unrecognized stderr")

    def test_gate_error_summary_redacts_all_credential_types_before_truncation(self):
        secrets = ["demo-password", "admin-session-token", "project-key-token", "run-token"]
        detail = demo.gate_error_summary("ValueError: " + " ".join(secrets) + "x" * 500, secrets)
        self.assertLessEqual(len(detail), 400)
        self.assertEqual(detail.count("[REDACTED_SECRET]"), len(secrets))
        for secret in secrets:
            self.assertNotIn(secret, detail)

    def test_unsupported_python_stops_before_building_or_starting_a_service(self):
        error = io.StringIO()
        with patch.object(demo.sys, "version_info", (3, 8)), patch.object(
            demo.subprocess, "run"
        ) as run, patch.object(demo.subprocess, "Popen") as start, contextlib.redirect_stderr(error):
            with self.assertRaises(SystemExit) as stopped:
                demo.main([])
        self.assertEqual(stopped.exception.code, 2)
        self.assertIn("Python 3.9+", error.getvalue())
        self.assertIn("manual walkthrough", error.getvalue())
        run.assert_not_called()
        start.assert_not_called()





    def test_readiness_retries_a_socket_timeout(self):
        service = Mock()
        service.poll.return_value = None
        ready = contextlib.nullcontext(Mock(status=200))
        with patch.object(demo, "urlopen", side_effect=[demo.socket.timeout(), ready]) as request, \
                patch.object(demo.time, "sleep"):
            demo.wait_for_service(service, "http://127.0.0.1:1")
        self.assertEqual(request.call_count, 2)

    def test_readiness_failure_reports_exit_code_and_next_step(self):
        service = Mock()
        service.poll.return_value = -9
        service.returncode = -9
        with self.assertRaisesRegex(RuntimeError, r"exit -9.*terminal"):
            demo.wait_for_service(service, "http://127.0.0.1:1")

    def test_inspection_waits_until_interrupt_without_printing_a_password(self):
        service = Mock()
        service.poll.return_value = None
        output = io.StringIO()
        with patch.object(demo.time, "sleep", side_effect=KeyboardInterrupt), contextlib.redirect_stdout(output):
            demo.inspect_in_browser(service, "http://127.0.0.1:8080")
        self.assertIn("Open http://127.0.0.1:8080 directly", output.getvalue())
        self.assertIn("Ctrl-C", output.getvalue())
        self.assertIn("remove its temporary data", output.getvalue())
        service.terminate.assert_not_called()

    def test_lost_service_does_not_report_successful_inspection(self):
        service = Mock()
        service.poll.return_value = 1
        service.returncode = 1
        with contextlib.redirect_stdout(io.StringIO()), self.assertRaisesRegex(RuntimeError, "exit 1"):
            demo.inspect_in_browser(service, "http://127.0.0.1:8080")


if __name__ == "__main__":
    unittest.main()
