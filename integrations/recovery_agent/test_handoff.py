"""Offline contracts for the Recovery demo's outer-Agent handoff."""

import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

from integrations.recovery_agent import gate, handoff
from integrations.recovery_agent.test_gate import snapshot


class HandoffTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.work = Path(directory.name)
        self.bundle = self.work / "handoff.json"
        self.token = self.work / "run-credential.json"
        self.submission = self.work / "submission.json"
        self.credential = {"runId": "run_test", "server": "https://guardrail.example", "token": "fixture"}
        observation = {"status": "healthy"}
        gate.private_json(self.bundle, {"runId": "run_test", "runToken": self.credential,
                                      "operationPrefix": "demo", "observation": observation})
        gate.private_json(self.submission, snapshot(observation))

    def test_retry_keeps_credential_and_operation_id_until_success(self):
        with mock.patch.dict(os.environ, {"JENKINS_API_TOKEN": "fixture", "GUARDRAIL_KEY_FILE": "private",
                                          "OPEN_GUARDRAIL_SESSION_FILE": "session"}), \
             mock.patch.object(gate, "command", side_effect=[RuntimeError("timeout"), "{}"]) as command:
            with self.assertRaises(RuntimeError):
                handoff.submit_handoff(self.work, self.submission, "guardrailctl")
            self.assertTrue(self.bundle.exists())
            self.assertEqual(json.loads(self.token.read_text()), self.credential)
            self.assertEqual(handoff.submit_handoff(self.work, self.submission, "guardrailctl"), "run_test")
        first, second = command.call_args_list
        self.assertEqual(first, second)
        self.assertEqual(first.args[-3:], ("--operation-id", "demo-submit", "run_test"))
        for key in ("JENKINS_API_TOKEN", "GUARDRAIL_KEY_FILE", "OPEN_GUARDRAIL_SESSION_FILE"):
            self.assertNotIn(key, first.kwargs["env"])
        self.assertFalse(self.bundle.exists())
        self.assertFalse(self.token.exists())
        self.assertTrue(self.submission.exists())

    def test_mismatched_run_is_rejected_before_display_and_submit(self):
        self.bundle.write_text(json.dumps({"runId": "run_other", "runToken": self.credential}))
        with mock.patch.object(gate, "command") as command:
            with self.assertRaisesRegex(ValueError, "token scope"):
                handoff.show_handoff(self.work)
            with self.assertRaisesRegex(ValueError, "token scope"):
                handoff.submit_handoff(self.work, self.submission, "guardrailctl")
            command.assert_not_called()
        self.assertFalse(self.token.exists())

    def test_wrong_saved_credential_is_neither_used_nor_replaced(self):
        other = {**self.credential, "token": "different"}
        gate.private_json(self.token, other)
        with mock.patch.object(gate, "command") as command:
            with self.assertRaisesRegex(ValueError, "saved credential"):
                handoff.submit_handoff(self.work, self.submission, "guardrailctl")
            command.assert_not_called()
        self.assertEqual(json.loads(self.token.read_text()), other)
        self.assertTrue(self.bundle.exists())
