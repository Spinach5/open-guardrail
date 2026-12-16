"""Check the documented business action commands against a disposable SQLite service."""

import importlib.util
import json
import os
from pathlib import Path
import shlex
import socket
import subprocess
import tempfile


HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
spec = importlib.util.spec_from_file_location("demo_smoke", ROOT / "examples/agent-demo/smoke.py")
demo = importlib.util.module_from_spec(spec)
spec.loader.exec_module(demo)


def check_examples(work, environment):
    # Use the actual README arguments without evaluating shell code.
    readme = (HERE / "README.md").read_text(encoding="utf-8").replace("\\\n", "")
    scenes, runs = {}, {}
    for line in readme.splitlines():
        if not line.startswith("guardrailctl "):
            continue
        args = [arg.replace("$guardrail_credentials_dir", str(work)) for arg in shlex.split(line)[1:]]
        result = subprocess.run([ROOT / "bin/guardrailctl", *args], cwd=ROOT, env=environment,
                                check=True, stdout=subprocess.PIPE, timeout=30)
        response = json.loads(result.stdout)
        if "scene" in response:
            scenes[response["scene"]["key"]] = response["revision"]["id"]
        else:
            runs[response["sceneKey"]] = response

    for scene, filename in (("outbound-comms", "message.json"), ("refund-check", "refund.json")):
        run = runs[scene]
        if run["policyRevisionId"] != scenes[scene]:
            raise AssertionError(f"{scene} Run did not use its published Revision")
        if run["changeSet"] != json.loads((HERE / filename).read_text(encoding="utf-8")):
            raise AssertionError(f"{scene} Run did not freeze the documented action")
        credential = json.loads((work / filename).read_text(encoding="utf-8"))
        if (credential["server"] != environment["OPEN_GUARDRAIL_URL"]
                or credential["runId"] != run["id"] or not credential["token"]):
            raise AssertionError(f"{scene} credential does not match its Run")


def main():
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
