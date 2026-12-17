"""Exercise the example with synthetic Run and Kubernetes responses."""

import json
from pathlib import Path
import subprocess
import unittest
from unittest import mock

from integrations.k8s_ops import gate


class ScaleDownGateTest(unittest.TestCase):
    def setUp(self):
        sample = Path(__file__).with_name("scale-down.json")
        self.change = json.loads(sample.read_text(encoding="utf-8"))
        self.live = dict(self.change)
        del self.live["targetReplicas"]
        self.run = {
            "id": "run_test", "sceneKey": "k8s-ops-guard", "changeSet": dict(self.change),
            "status": "FINISHED", "result": "PASS", "decision": "ALLOW",
            "decisionExpiresAt": 2000,
        }
        self.read_scale = mock.Mock(return_value=self.live)
        self.scale = mock.Mock(return_value="scaled")
        self.command = mock.Mock()
        self.clock = mock.Mock(return_value=1000)

    def invoke(self, run_id="run_test"):
        self.command.return_value = subprocess.CompletedProcess([], 0, json.dumps(self.run))
        with mock.patch.object(gate.subprocess, "run", self.command), \
                mock.patch.object(gate.time, "time", self.clock):
            return gate.scale_down_with_run(
                "guardrailctl", "https://guardrail.example.test", run_id,
                self.change, self.read_scale, self.scale,
            )

    def test_allow_passes_frozen_target_and_write_preconditions_once(self):
        approved = dict(self.change)

        def read(cluster, namespace, name):
            self.change["targetReplicas"] = 0
            return self.live

        self.read_scale.side_effect = read
        self.assertEqual(self.invoke(), "scaled")
        self.command.assert_called_once_with(
            ["guardrailctl", "--format", "json", "run", "get", "--server",
             "https://guardrail.example.test", "run_test"],
            capture_output=True, encoding="utf-8", check=True, timeout=30,
        )
        self.read_scale.assert_called_once_with(
            approved["cluster"], approved["namespace"], approved["name"])
        self.scale.assert_called_once_with(approved)

    def test_invalid_intent_rejected_before_cli(self):
        for run_id in ("", "  ", "--help", None):
            with self.subTest(run_id=run_id), self.assertRaises(gate.GateDenied):
                self.invoke(run_id)
        original = self.change
        for patch in ({"cluster": ""}, {"uid": None}, {"resourceVersion": 42},
                      {"extra": "arg"}, {"currentReplicas": 2**31}, {"currentReplicas": 5.0},
                      *({"targetReplicas": v} for v in (-1, 5, 6, True, 3.0, "3"))):
            self.change = {**original, **patch}
            with self.subTest(patch=patch), self.assertRaises(gate.GateDenied):
                self.invoke()
        self.command.assert_not_called()
        self.scale.assert_not_called()

    def test_invalid_run_or_wrong_operation_never_reaches_cluster(self):
        original = self.run
        for patch in ({"id": "run_other"}, {"sceneKey": "other"}, {"status": "OPEN"},
                      {"result": "UNKNOWN"}, {"result": "BLOCKED"}, {"decision": "DENY"},
                      {"changeSet": {**self.change, "targetReplicas": 2}},
                      {"changeSet": {**self.change, "currentReplicas": 5.0}},
                      *({"decisionExpiresAt": v} for v in (None, "2000", True, 999, 1000))):
            self.run = {**original, **patch}
            with self.subTest(patch=patch), self.assertRaises(gate.GateDenied):
                self.invoke()
        self.read_scale.assert_not_called()
        self.scale.assert_not_called()

    def test_unavailable_or_malformed_cli_never_reaches_cluster(self):
        for error in (OSError(), subprocess.CalledProcessError(1, "guardrailctl"),
                      subprocess.TimeoutExpired("guardrailctl", 30)):
            self.command.side_effect = error
            with self.subTest(error=error), self.assertRaises(gate.GateDenied):
                self.invoke()
        self.command.side_effect = [subprocess.CompletedProcess([], 0, "not JSON")]
        with self.assertRaises(gate.GateDenied):
            self.invoke()
        self.read_scale.assert_not_called()
        self.scale.assert_not_called()

    def test_changed_or_unverifiable_live_scale_prevents_write(self):
        for live in (None, {}, {**self.live, "currentReplicas": 8},
                     {**self.live, "currentReplicas": 5.0},
                     *({**self.live, k: "other"} for k in
                       ("cluster", "namespace", "name", "uid", "resourceVersion"))):
            self.read_scale.return_value = live
            with self.subTest(live=live), self.assertRaises(gate.GateDenied):
                self.invoke()
        self.scale.assert_not_called()

    def test_expiry_during_live_read_prevents_write(self):
        self.clock.side_effect = [1999, 2000]
        with self.assertRaises(gate.GateDenied):
            self.invoke()
        self.read_scale.assert_called_once()
        self.scale.assert_not_called()

    def test_read_failure_and_write_conflict_are_not_retried(self):
        self.read_scale.side_effect = TimeoutError("read failed")
        with self.assertRaises(TimeoutError):
            self.invoke()
        self.read_scale.assert_called_once()
        self.scale.assert_not_called()

        self.read_scale.side_effect = None
        self.scale.side_effect = RuntimeError("resourceVersion conflict")
        with self.assertRaisesRegex(RuntimeError, "conflict"):
            self.invoke()
        self.scale.assert_called_once_with(self.change)
