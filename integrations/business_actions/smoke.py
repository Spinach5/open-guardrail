"""Check the documented business action commands against a disposable SQLite service."""

from datetime import datetime, timezone
import importlib.util
import json
import os
from pathlib import Path
import shlex
import socket
import stat
import subprocess
import tempfile


HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
spec = importlib.util.spec_from_file_location("demo_smoke", ROOT / "examples/agent-demo/smoke.py")
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)


def cli_json(context, environment, *args):
    try:
        result = subprocess.run([ROOT / "bin/guardrailctl", *args], cwd=ROOT, env=environment,
                                capture_output=True, timeout=30)
    except subprocess.TimeoutExpired:
        raise RuntimeError(f"{context}: guardrailctl timed out after 30 seconds") from None
    if result.returncode:
        # Raw output can include private arguments. Use the documented CLI exit codes.
        reason = {2: "check command and flags", 3: "authorization rejected",
                  4: "connection failed", 5: "request rejected", 6: "incompatible version"}
        hint = reason.get(result.returncode, "check local setup")
        raise RuntimeError(f"{context}: guardrailctl exited {result.returncode}; {hint}")
    try:
        return json.loads(result.stdout)
    except ValueError:
        raise RuntimeError(f"{context}: expected JSON output; check --format json") from None


def check_submission(scene, run_id, credential, environment):
    info = credential.lstat()
    if not stat.S_ISREG(info.st_mode) or stat.S_IMODE(info.st_mode) != 0o600:
        raise AssertionError(f"{scene} expected a private 0600 credential file")

    # Exercise the normal CLI and service path without issuing a final decision.
    requirements = {
        "outbound-comms": [("audience-and-authorization", "audience-authorization"),
                           ("content-and-commitments", "content-review")],
        "refund-check": [("eligibility-and-authority", "eligibility-record"),
                         ("amount-and-duplicate-protection", "payment-record")],
    }
    observed = datetime.now(timezone.utc).isoformat()
    snapshot = credential.with_suffix(".snapshot.json")
    demo.private_json(snapshot, {
        "baseSubmissionNo": 0, "finishRun": False, "verdict": "UNKNOWN",
        "summary": "Synthetic example only",
        "checks": [{
            "checkId": check, "verdict": "UNKNOWN", "summary": "No provider verification",
            "evidence": [{"requirementId": requirement, "observedAt": observed,
                          "querySummary": "Inspect bundled example",
                          "resultSummary": "No live provider records available"}],
        } for check, requirement in requirements[scene]],
    })
    accepted = cli_json(f"{scene} submission", environment, "--format", "json",
                        "run", "submission", "create", "--credential-file", credential,
                        "--file", snapshot, "--operation-id", f"smoke-{scene}", run_id)
    if accepted["runId"] != run_id or accepted["submissionNo"] != 1 or accepted["finishRun"]:
        raise AssertionError(f"{scene} expected an intermediate Submission for its Run")


def check_examples(work, environment):
    # Use the actual README arguments without evaluating shell code.
    lines = (HERE / "README.md").read_text(encoding="utf-8").splitlines()
    scenes, runs = {}, {}
    for number, line in enumerate(lines, 1):
        if not line.startswith("guardrailctl "):
            continue
        context = f"integrations/business_actions/README.md:{number}"
        end = number
        while line.endswith("\\") and end < len(lines):
            line = line[:-1] + lines[end]
            end += 1
        try:
            args = shlex.split(line)[1:]
        except ValueError as error:
            raise RuntimeError(f"{context}: invalid command quoting") from error
        args = [arg.replace("$guardrail_credentials_dir", str(work)) for arg in args]
        response = cli_json(context, environment, *args)
        try:
            if "scene" in response:
                scenes[response["scene"]["key"]] = response["revision"]["id"]
            else:
                runs[response["sceneKey"]] = response
        except (KeyError, TypeError):
            raise RuntimeError(f"{context}: expected a Scene or Run response") from None

    for scene, filename in (("outbound-comms", "message.json"), ("refund-check", "refund.json")):
        for command, results in (("scene create", scenes), ("run create", runs)):
            if scene not in results:
                raise AssertionError(f"integrations/business_actions/README.md: missing {command} for {scene}")
        run = runs[scene]
        if run["policyRevisionId"] != scenes[scene]:
            raise AssertionError(f"{scene} Run did not use its published Revision")
        if run["changeSet"] != json.loads((HERE / filename).read_text(encoding="utf-8")):
            raise AssertionError(f"{scene} Run did not freeze the documented action")
        check_submission(scene, run["id"], work / filename, environment)


def main():
    for name in ("open-guardrail", "guardrailctl"):
        if not os.access(ROOT / "bin" / name, os.X_OK):
            raise RuntimeError(f"Missing executable bin/{name}. Run make build from the checkout root.")
    environment = {k: os.environ[k] for k in ("PATH", "HOME", "LANG", "TMPDIR") if k in os.environ}
    with tempfile.TemporaryDirectory(prefix="business-actions-") as temporary:
        work = Path(temporary)
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            address = f"127.0.0.1:{listener.getsockname()[1]}"
        origin = f"http://{address}"
        with (work / "server.log").open("w") as log:
            service = subprocess.Popen([ROOT / "bin/open-guardrail", "serve", "--listen", address,
                                        "--data-dir", work / "data"], cwd=work, env=environment,
                                       stdout=log, stderr=log)
        try:
            demo.wait_for_service(service, origin)
            check_examples(work, dict(environment, OPEN_GUARDRAIL_URL=origin))
        finally:
            service.terminate()
            try:
                service.wait(timeout=5)
            except subprocess.TimeoutExpired:
                service.kill()
                service.wait(timeout=5)


if __name__ == "__main__":
    main()
