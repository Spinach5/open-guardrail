"""Execution-side gate for scaling down a single Deployment."""

import json
import subprocess
import time


class GateDenied(RuntimeError):
    """The Run or live Deployment does not authorize this scale-down."""


class DeploymentChanged(GateDenied):
    """The live Scale differs from the state assessed for this Run."""


def _freeze(change_set):
    if not isinstance(change_set, dict):
        raise GateDenied("A Deployment changeSet is required")
    change = dict(change_set)
    identity = {"cluster", "namespace", "name", "uid", "resourceVersion"}
    if (change.keys() != identity | {"currentReplicas", "targetReplicas"}
            or any(type(change[k]) is not str or not change[k].strip() for k in identity)):
        raise GateDenied("Expected one exact Deployment identity and replica change")
    current, target = change["currentReplicas"], change["targetReplicas"]
    if not (type(current) is int and type(target) is int and 0 <= target < current <= 2**31 - 1):
        raise GateDenied("Expected a replica decrease within the Kubernetes int32 range")
    return change


def _matches(actual, expected):
    # Python considers True, 1 and 1.0 equal. Replica counts must stay integers.
    return (isinstance(actual, dict) and actual == expected
            and all(type(actual[k]) is type(v) for k, v in expected.items()))


def scale_down_with_run(cli, server, run_id, change_set, read_scale, scale):
    """Verify the Run and live Scale, then call the application's writer once.

    read_scale(cluster, namespace, name) returns the changeSet fields except
    targetReplicas. The writer must enforce resourceVersion and currentReplicas
    as write preconditions. Callback errors propagate without retry.
    """
    if (any(not isinstance(v, str) or not v.strip() for v in (cli, server, run_id))
            or run_id.startswith("-")):
        raise GateDenied("An explicit CLI, server and Run ID are required")
    change = _freeze(change_set)
    try:
        response = subprocess.run(
            [cli, "--format", "json", "run", "get", "--server", server, run_id],
            capture_output=True, encoding="utf-8", check=True, timeout=30,
        )
        run = json.loads(response.stdout)
    except (OSError, subprocess.SubprocessError, ValueError):
        raise GateDenied("The authoritative Run could not be read") from None

    if not (isinstance(run, dict) and run.get("id") == run_id
            and run.get("sceneKey") == "k8s-ops-guard"
            and run.get("status") == "FINISHED" and run.get("result") == "PASS"
            and run.get("decision") == "ALLOW" and _matches(run.get("changeSet"), change)):
        raise GateDenied("The Run does not authorize this exact scale-down")
    expires = run.get("decisionExpiresAt")
    if type(expires) is not int or expires <= time.time():
        raise GateDenied("A current decision is required")

    live = read_scale(change["cluster"], change["namespace"], change["name"])
    expected = {k: v for k, v in change.items() if k != "targetReplicas"}
    if not _matches(live, expected):
        raise DeploymentChanged("The Deployment no longer matches the approved state")
    if expires <= time.time():
        raise GateDenied("The decision expired while reading the Deployment")
    return scale(change)
