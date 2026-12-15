"""Outer-Agent handoff shared by the Jenkins and Argo Recovery demos."""

import json
import os
from pathlib import Path
import tempfile

from integrations.recovery_agent import gate


def child_env(**updates):
    environment = {key: value for key, value in os.environ.items()
                   if key not in ("JENKINS_API_TOKEN", "GUARDRAIL_KEY_FILE",
                                  "OPEN_GUARDRAIL_SESSION_FILE")}
    environment.update(updates)
    return environment


def decrypt_handoff(work, encrypted):
    handoff = work / "handoff.json"
    envelope = work / "gate-envelope.age"
    if len(encrypted) > (1 << 20):
        raise ValueError("encrypted Run handoff exceeds 1 MiB")
    descriptor, temporary_path = tempfile.mkstemp(dir=work, prefix="gate-envelope-", suffix=".age")
    temporary_envelope = Path(temporary_path)
    try:
        with os.fdopen(descriptor, "wb") as output:
            output.write(encrypted)
            output.flush()
            os.fsync(output.fileno())
        os.replace(temporary_envelope, envelope)
    finally:
        temporary_envelope.unlink(missing_ok=True)
    gate.command("age", "-d", "-i", str(work / "agent-identity.txt"), "-o",
                 str(handoff), str(envelope), env=child_env())
    handoff.chmod(0o600)


def read_handoff(path):
    bundle = json.loads(path.read_text(encoding="utf-8"))
    if bundle["runId"] != bundle["runToken"]["runId"]:
        raise ValueError("decrypted Run ID does not match token scope")
    return bundle


def show_handoff(work):
    bundle = read_handoff(work / "handoff.json")
    print(json.dumps({"runId": bundle["runId"], "specSnapshot": bundle["specSnapshot"],
                      "observation": bundle["observation"],
                      "baseSubmissionNo": bundle["baseSubmissionNo"],
                      "policyRevisionId": bundle["policyRevisionId"], "specDigest": bundle["specDigest"],
                      "submissionFile": str(work / "submission.json")}, ensure_ascii=False))


def submit_handoff(work, submission_path, cli):
    handoff = work / "handoff.json"
    bundle = read_handoff(handoff)
    submission = json.loads(submission_path.read_text(encoding="utf-8"))
    gate.validate_submission(submission, bundle["observation"])

    # A failed submission leaves both files in place for an exact retry.
    token_file = work / "run-credential.json"
    if token_file.exists():
        if json.loads(token_file.read_text(encoding="utf-8")) != bundle["runToken"]:
            raise ValueError("saved credential differs from the handoff")
    else:
        gate.private_json(token_file, bundle["runToken"])
    gate.command(cli, "run", "submission", "create", "--credential-file", str(token_file),
                 "--file", str(submission_path), "--operation-id",
                 bundle["operationPrefix"] + "-submit", bundle["runId"],
                 env=child_env(OPEN_GUARDRAIL_URL=bundle["runToken"]["server"]))
    token_file.unlink()
    handoff.unlink()
    return bundle["runId"]
