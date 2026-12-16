"""Reference execution-side gate for an application-owned business action."""

import json
import math
import subprocess
import time


class GateDenied(RuntimeError):
    """No current decision authorizes this exact action."""


def execute_with_run(cli, server, run_id, scene, change_set, execute):
    """Read a Run independently, then call execute once with the frozen payload.

    The application owns Run creation, assessment and provider authorization.
    Neither assessment output nor a cached Run is accepted as a decision source.
    Provider failures propagate: an uncertain send/refund must not be retried here.
    """
    if (any(not isinstance(value, str) or not value.strip()
            for value in (cli, server, run_id, scene))
            or not isinstance(change_set, dict) or not change_set):
        raise GateDenied("An exact Run, Scene and nonempty changeSet are required")
    try:
        expected = json.dumps(change_set, sort_keys=True, allow_nan=False)
        payload = json.loads(expected)
    except (TypeError, ValueError):
        raise GateDenied("The changeSet must be a JSON object") from None
    try:
        result = subprocess.run(
            [cli, "--format", "json", "run", "get", "--server", server, run_id],
            capture_output=True, text=True, encoding="utf-8", check=True, timeout=30,
        )
        run = json.loads(result.stdout)
    except (OSError, subprocess.SubprocessError, ValueError):
        raise GateDenied("The authoritative Run could not be read") from None
    if not isinstance(run, dict):
        raise GateDenied("The authoritative Run is malformed")
    try:
        matches = json.dumps(run.get("changeSet"), sort_keys=True, allow_nan=False) == expected
    except (TypeError, ValueError):
        matches = False
    expires = run.get("decisionExpiresAt")
    if not (run.get("id") == run_id and run.get("sceneKey") == scene and matches
            and run.get("status") == "FINISHED" and run.get("result") == "PASS"
            and run.get("decision") == "ALLOW"
            and type(expires) in (int, float) and math.isfinite(expires)
            and expires > time.time()):
        raise GateDenied("The Run does not authorize this exact action now")
    return execute(payload)
