"""Run a real local assessment with synthetic evidence and a simulated Deployment."""

from datetime import datetime, timezone
import importlib.util
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile

from .gate import DeploymentChanged, scale_down_with_run

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
CLI = str(ROOT / "bin/guardrailctl")
spec = importlib.util.spec_from_file_location("demo_smoke", ROOT / "examples/agent-demo/smoke.py")
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)


def sample_assessment():
    observed = datetime.now(timezone.utc).isoformat()

    def check(name, requirement, summary):
        return {"checkId": name, "verdict": "PASS", "summary": summary, "evidence": [{
            "requirementId": requirement, "observedAt": observed,
            "querySummary": "Synthetic " + requirement, "resultSummary": summary,
        }]}

    return {
        "baseSubmissionNo": 0, "finishRun": True, "verdict": "PASS",
        "summary": "Simulated scale-down from five to three replicas",
        "checks": [
            check("replica-capacity", "capacity-snapshot",
                  "Fixture matches the Run at version 1042. Stable, no HPA, 5 available. "
                  "3 would remain, minimum 2. Demand 90 requests/s, capacity 50 per replica."),
            check("change-authorization", "change-record",
                  "Demo ticket 42 approves demo-operator scaling staging/store/catalog "
                  "from 5 to 3 during this exercise. Window open, no freeze."),
        ],
    }


def exercise(work, origin):
    def cli(*args):
        return json.loads(demo.run(CLI, "--format", "json", "--server", origin, *args))

    scene = "k8s-ops-guard"
    cli("scene", "create", "--key", scene, "--name", "Deployment scale-down",
        "--spec", HERE / "k8s-ops-guard.yaml")
    credential = work / "credential.json"
    request = HERE / "scale-down.json"
    run = cli("run", "create", "--scene", scene, "--change-set", request,
              "--operation-id", "demo-scale-42", "--credential-file", credential)
    evidence = work / "assessment.json"
    demo.private_json(evidence, sample_assessment())
    cli("run", "submission", "create", "--credential-file", credential,
        "--file", evidence, "--operation-id", "demo-assess-42", run["id"])

    change = json.loads(request.read_text(encoding="utf-8"))
    live = {key: value for key, value in change.items() if key != "targetReplicas"}

    def preview(approved):
        # Display only. This example never starts kubectl.
        return (f"cluster={approved['cluster']} namespace={approved['namespace']} "
                f"deployment/{approved['name']} --current-replicas={approved['currentReplicas']} "
                f"--resource-version={approved['resourceVersion']} --replicas={approved['targetReplicas']}")

    def attempt():
        return scale_down_with_run(CLI, origin, run["id"], change, lambda *_: live, preview)

    print("Simulated scale request:", attempt())
    live.update(currentReplicas=8, resourceVersion="1043")
    try:
        attempt()
    except DeploymentChanged as error:
        print("Refused after the Deployment changed:", error)
        return
    raise AssertionError("A changed Deployment must require a new assessment")


def main():
    with tempfile.TemporaryDirectory(prefix="k8s-ops-") as temporary:
        work = Path(temporary)
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            address = f"127.0.0.1:{listener.getsockname()[1]}"
        origin = f"http://{address}"
        with (work / "server.log").open("w") as log:
            service = subprocess.Popen([ROOT / "bin/open-guardrail", "serve", "--listen", address,
                                        "--data-dir", work / "data"], cwd=work, stdout=log, stderr=log)
        try:
            demo.wait_for_service(service, origin)
            exercise(work, origin)
        finally:
            service.terminate()
            try:
                service.wait(timeout=5)
            except subprocess.TimeoutExpired:
                service.kill()
                service.wait(timeout=5)


if __name__ == "__main__":
    # Keep local credentials and service configuration out of all demo subprocesses.
    for key in list(os.environ):
        if key.startswith(("OPEN_GUARDRAIL_", "GUARDRAIL_")) or key == "DATABASE_URL":
            del os.environ[key]
    main()
