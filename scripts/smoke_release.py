#!/usr/bin/env python3
"""Verify the native release checksum and run its isolated, source-free demo."""

import argparse
from contextlib import contextmanager
import hashlib
import json
import os
from operator import itemgetter
from pathlib import Path
import platform
import re
import shlex
import signal
import socket
import subprocess
import sys
import tarfile
import tempfile
import time
from urllib.parse import urlsplit
from urllib.request import build_opener, ProxyHandler


def native_platform():
    operating_system = platform.system().lower()
    architecture = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(
        platform.machine().lower()
    )
    if operating_system not in ("linux", "darwin") or architecture is None:
        raise ValueError("release smoke supports Linux/macOS on amd64/arm64")
    return operating_system + "-" + architecture


def wait_for_output(process, log, pattern):
    deadline = time.monotonic() + 60
    while True:
        match = re.search(pattern, log.read_text(encoding="utf-8"), re.MULTILINE)
        if match:
            return match
        if process.poll() is not None:
            raise RuntimeError(f"{log.stem} exited before readiness (exit {process.returncode})")
        if time.monotonic() >= deadline:
            raise RuntimeError(f"{log.stem} did not become ready within 60 seconds")
        time.sleep(.05)


@contextmanager
def running_demo(command, log, environment):
    with log.open("w") as output:
        process = subprocess.Popen(command, cwd=log.parent, env=environment, stdin=subprocess.DEVNULL,
                                   stdout=output, stderr=subprocess.STDOUT, start_new_session=True)
    try:
        yield process
        if process.poll() is not None:
            raise RuntimeError(f"{log.stem} exited unexpectedly (exit {process.returncode})")
    finally:
        if process.poll() is None:
            process.send_signal(signal.SIGINT)
            try:
                process.wait(timeout=50)
            except subprocess.TimeoutExpired:
                os.killpg(process.pid, signal.SIGKILL)
                process.wait(timeout=5)
                raise RuntimeError(f"{log.stem} did not shut down within its cleanup deadline")
    # Keep this outside finally so a nonzero exit cannot replace the original failure.
    if process.returncode != 0:
        raise RuntimeError(f"{log.stem} did not stop cleanly (exit {process.returncode})")


def check_stopped(url):
    address = urlsplit(url)
    with socket.socket() as connection:
        connection.settimeout(.5)
        if connection.connect_ex((address.hostname, address.port)) == 0:
            raise RuntimeError("demo left a local service running after shutdown")


def smoke_cleanup(extracted, temporary, environment, python=None):
    """Start the documented archive entry point, probe it, then stop it cleanly."""
    opener = build_opener(ProxyHandler({}))
    log = temporary / "cleanup-startup.log"
    command = [python or sys.executable, str(extracted / "examples/cleanup-demo/demo.py"), "--port", "0"]
    with running_demo(command, log, environment) as process:
        demo_url = wait_for_output(process, log, r"^Demo: (http://127\.0\.0\.1:\d+/)$").group(1)
        with opener.open(demo_url, timeout=5) as response:
            if b'task-form' not in response.read():
                raise ValueError("cleanup demo page did not load")
        with opener.open(demo_url + "api/state", timeout=5) as response:
            state = json.load(response)
        if (state["busy"] or state["jobs"] or not state["workspaceId"]
            or {item["name"] for item in state["files"]} != {"cache.tmp", "download.tmp", "orders.csv", "config.yaml"}):
            raise ValueError("cleanup demo did not expose the expected initial state")
        console = urlsplit(state["consoleUrl"])
        if (console.scheme != "http" or console.hostname != "127.0.0.1" or not console.port
            or console.username or console.password or console.path or console.query or console.fragment):
            raise ValueError("cleanup demo returned an unexpected local console URL")
        with opener.open(state["consoleUrl"] + "/readyz", timeout=5) as response:
            if response.status != 200:
                raise ValueError("cleanup demo service is not ready")
    check_stopped(demo_url)
    check_stopped(state["consoleUrl"])


def check_batch_evidence(case, verdict, observations, accepted, reported):
    """Compare the offline report with the accepted check and the queries it covers."""
    for checks in (accepted, reported):
        if (not checks or len(checks) != 1 or checks[0].get("checkId") != "batch-health"
                or checks[0].get("verdict") != verdict):
            raise ValueError(f"{case}: expected one batch-health check with verdict {verdict}")

    # The demo includes the follow-up change and order queries in the log evidence.
    groups = {"metrics": [], "logs": [], "alerts": []}
    for item in observations:
        source = item["source"]
        groups["logs" if source in ("changes", "records") else source].append(item)

    def by_requirement(check):
        items = check.get("evidence") or []
        index = {item.get("requirementId"): item for item in items}
        if len(items) != len(groups) or index.keys() != groups.keys():
            raise ValueError(f"{case}: expected one evidence item each for metrics, logs and alerts")
        return index

    submitted = by_requirement(accepted[0])
    archived = by_requirement(reported[0])
    for source, queries in groups.items():
        evidence = submitted[source]
        record = archived[source]
        if (json.loads(evidence["resultSummary"]) != queries or record.get("observedAt") != evidence["observedAt"]
                or record.get("queryDigest") != hashlib.sha256(evidence["querySummary"].encode()).hexdigest()
                or record.get("resultDigest") != hashlib.sha256(evidence["resultSummary"].encode()).hexdigest()):
            raise ValueError(f"{case}: inconsistent {source} evidence in the first-batch trial")


def smoke_first_batch(extracted, temporary, environment, case, verdict, decision):
    """Drive the packaged CLI with synthetic observations and a scripted assessment."""
    entry = [sys.executable, str(extracted / "examples/agent-demo/first_batch.py")]
    log = temporary / f"{case}.log"
    with running_demo([*entry, "start", "--case", case], log, environment) as process:
        # Follow the same handoff as the Skill, including shell-quoted work directories.
        match = wait_for_output(process, log, r"^Use \$open-guardrail-demo for the first-batch Run in (.+)\. Show ")
        work, = shlex.split(match.group(1))

        def invoke(action, *args):
            return subprocess.run([*entry, action, "--work-dir", work, *args], cwd=temporary, env=environment,
                                  stdin=subprocess.DEVNULL, text=True,
                                  capture_output=True, timeout=30)

        def read(action, *args):
            result = invoke(action, *args)
            if result.returncode:
                raise RuntimeError(f"{case}: {action} failed (exit {result.returncode})")
            return result.stdout

        spec = read("spec")
        frozen, end = json.JSONDecoder().raw_decode(spec)
        if "batch-health" not in spec[end:]:
            raise ValueError(f"{case}: missing frozen first-batch check")
        instances = ["checkout-01", "checkout-02"]
        if sorted(frozen["scope"]["instances"]) != instances:
            raise ValueError(f"{case}: expected both first-batch instances checkout-01 and checkout-02")
        observations = []

        def query(source, *args):
            item = json.loads(read("query", source, *args))
            if item["source"] != source or item["scope"] != frozen["scope"]:
                raise ValueError(f"{case}: wrong source or scope for {source}")
            observations.append(item)
            return item["result"]

        metrics = query("metrics")
        logs = query("logs")
        early = invoke("submit", "--verdict", verdict, "--summary", "Missing alerts")
        if early.returncode != 1 or "Query alerts before submitting" not in early.stderr:
            raise ValueError(f"{case}: expected rejection for missing alerts")
        alerts = query("alerts")
        if (any(sorted(row["instance"] for row in rows) != instances for rows in (metrics, alerts))
                or any(row["errorRatePercent"] >= 1 for row in metrics) or any(row["active"] for row in alerts)):
            raise ValueError(f"{case}: expected healthy metrics and alerts for the first batch")
        if case == "write-error":
            error, = logs
            change, = query("changes")
            order, = query("records", "--record-id", error["orderId"])
            if (error["event"] != "write_rejected" or error["handler"] != change["handler"]
                    or error["instance"] not in instances or order["orderId"] != error["orderId"]
                    or (order["payment"], order["state"]) != ("captured", "pending")):
                raise ValueError("write-error: missing evidence of the failed payment write")
        elif case == "clean" and logs != []:
            raise ValueError("clean: expected an empty log result")
        elif case == "logs-unavailable" and not (isinstance(logs, dict) and logs.get("unavailable")):
            raise ValueError("logs-unavailable: missing source failure")

        result = json.loads(read("submit", "--verdict", verdict, "--summary", f"Release smoke: {case}"))
        expected = (frozen["runId"], verdict, decision)
        if (result["runId"], result["result"], result["decision"]) != expected:
            raise ValueError(f"{case}: unexpected first-batch decision")
        origin = json.loads((Path(work) / "connection.json").read_text())["server"]

    check_stopped(origin)
    if Path(work).exists():
        raise ValueError(f"{case}: temporary Run directory survived shutdown")
    record = extracted / "data/first-batch-reports" / (frozen["runId"] + ".json")
    if Path(result["recordPath"]).resolve() != record.resolve():
        raise ValueError(f"{case}: wrong report path")
    saved = json.loads(record.read_text(encoding="utf-8"))
    report = saved["report"]
    run = report["run"]
    if ((run["id"], run["result"], run["decision"]) != expected or run["status"] != "FINISHED"
            or run["latestSubmissionNo"] != 1 or report["revision"]["digest"] != frozen["specDigest"]
            or report["finalSubmission"]["id"] != run["finalSubmissionId"]
            or report["finalSubmission"]["verdict"] != verdict):
        raise ValueError(f"{case}: offline report does not match the finished Run")
    check_batch_evidence(case, verdict, observations, result.get("checks"), report["finalSubmission"].get("checks"))
    if sorted(saved["observations"], key=itemgetter("source")) != sorted(observations, key=itemgetter("source")):
        raise ValueError(f"{case}: offline report does not match the queried observations")
    print(f"first-batch {case}: {verdict}/{decision}, offline report verified")


def smoke(archive, version):
    checksum = Path(str(archive) + ".sha256").read_text(encoding="utf-8").split()
    if len(checksum) != 2 or checksum[1] != archive.name:
        raise ValueError("release checksum sidecar must identify this archive")
    with archive.open("rb") as source:
        digest = hashlib.file_digest(source, "sha256").hexdigest()
    if checksum[0] != digest:
        raise ValueError("release checksum does not match archive")
    with tempfile.TemporaryDirectory(prefix="open-guardrail-release-") as temporary:
        root = Path(temporary)
        extracted = root / "release"
        extracted.mkdir()
        with tarfile.open(archive, "r:gz") as package:
            package.extractall(extracted, filter="data")
        for name in ("open-guardrail", "guardrailctl", "guardrailctl-hook", "guardrailctl-pack", "guardrailctl-mcp", "examples/agent-demo/smoke.py",
                     "examples/agent-demo/first_batch.py", "examples/agent-demo/first-batch.yaml",
                     "examples/agent-demo/first-batch-data.json",
                     "examples/cleanup-demo/demo.py", "scenarios/file-cleanup/runtime.py",
                     "scenarios/file-cleanup/worker.py", "scenarios/file-cleanup/scenario.mjs",
                     "scenarios/file-cleanup/policy.yaml",
                     "scenarios/file-cleanup/skills/guardrail-cleanup/SKILL.md",
                     "examples/cleanup-demo/index.html",
                     "examples/policies/recovery.yaml", "integrations/jenkins/agent_client.py",
                     "skills/open-guardrail/SKILL.md",
                     "skills/open-guardrail/references/runs-and-submissions.md",
                     "skills/open-guardrail/references/scenes-and-bindings.md",
                     "skills/open-guardrail/references/spec-authoring.md",
                     ".agents/skills/open-guardrail-demo/SKILL.md"):
            if not (extracted / name).is_file():
                raise ValueError(f"missing release asset: {name}")
        if (extracted / "go.mod").exists():
            raise ValueError("release smoke must run without the source module")
        empty_path = root / "empty-path"
        empty_path.mkdir()
        environment = {key: value for key, value in os.environ.items()
                       if key not in ("PYTHONPATH", "PYTHONHOME")}
        environment.update(PATH=str(empty_path), PYTHONDONTWRITEBYTECODE="1")
        for plugin in ([], ["hook"], ["pack"], ["mcp"]):
            result = subprocess.run([str(extracted / "guardrailctl"), *plugin, "--client-version"],
                                    cwd=root, env=dict(environment, HOME=str(root), PATH=str(extracted)),
                                    capture_output=True, text=True, check=True, timeout=10)
            if result.stdout.strip() != version:
                raise ValueError(f"unexpected client version for {plugin}: {result.stdout!r}")
        # sys.executable and both product commands are absolute paths. Go/Node
        # are deliberately unavailable, so a source-build fallback cannot pass.
        subprocess.run([sys.executable, str(extracted / "examples/agent-demo/smoke.py")],
                       cwd=root, env=environment, check=True, timeout=180)
        smoke_cleanup(extracted, root, environment)
        for case, verdict, decision in (("write-error", "BLOCKED", "DENY"), ("clean", "PASS", "ALLOW"),
                                        ("logs-unavailable", "UNKNOWN", "DENY")):
            smoke_first_batch(extracted, root, environment, case, verdict, decision)
    print(f"release smoke passed without Go/Node: {archive.name}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True)
    args = parser.parse_args()
    if not args.version or any(c not in "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-"
                               for c in args.version):
        parser.error("invalid release version")
    try:
        archive = Path("dist") / f"open-guardrail-{args.version}-{native_platform()}.tar.gz"
        smoke(archive, args.version)
    except (OSError, ValueError, RuntimeError, tarfile.TarError, subprocess.SubprocessError) as error:
        parser.exit(1, f"release smoke failed: {error}\n")


if __name__ == "__main__":
    main()
