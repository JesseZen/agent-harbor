#!/usr/bin/env python3
"""Build, publish inputs for, and resolve the Herdr used by a Harbor release."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time


ROOT = Path(__file__).resolve().parent.parent
RECIPE = ROOT / "distribution/herdr-build.json"
FORK = "JesseZen/herdr"
WORKFLOW = "harbor-herdr-build.yml"
API_VERSION = "X-GitHub-Api-Version: 2026-03-10"
GROUPS = {
    "standard": ("linux-amd64", "linux-arm64", "darwin-arm64"),
    "intel": ("darwin-amd64",),
}
TARGETS = tuple(target for group in GROUPS.values() for target in group)


def compact(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"))


def sha256(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def recipe():
    spec = json.loads(RECIPE.read_text())
    spec["builder_sha256"] = sha256(ROOT / "distribution/herdr-native-build.sh")
    spec["patches"] = [
        {"path": path, "sha256": sha256(ROOT / path)} for path in spec["patches"]
    ]
    return spec


def build_plan(group):
    spec = recipe()
    matrix = [{"target": target, "os": spec["targets"][target]} for target in GROUPS[group]]
    recipe_id = hashlib.sha256(compact({"recipe": spec, "matrix": matrix}).encode()).hexdigest()
    return {
        "recipe": spec,
        "tag": f"harbor-build-{recipe_id}-{group}",
        "matrix": matrix,
    }


def group_for(target):
    return "intel" if target == "darwin-amd64" else "standard"


def write_plan(group, output):
    plan = build_plan(group)
    with output.open("a") as stream:
        print("tag=" + plan["tag"], file=stream)
        print("matrix=" + compact({"include": plan["matrix"]}), file=stream)
        for name in ("rust", "zig"):
            print(f"{name}={plan['recipe'][name]}", file=stream)
    print(f"Requested Herdr dependency {plan['tag']}")


def apply_patches(source):
    spec = recipe()
    subprocess.run(
        [
            "git", "-C", source, "apply",
            *(str(ROOT / patch["path"]) for patch in spec["patches"]),
        ],
        check=True,
    )


def build(target, workspace, output):
    plan = build_plan(group_for(target))
    spec = plan["recipe"]
    workspace.mkdir(parents=True, exist_ok=True)
    output.mkdir(parents=True, exist_ok=True)
    asset = output / f"herdr-{target}"
    subprocess.run(
        ["sh", ROOT / "distribution/herdr-native-build.sh", workspace, asset, spec["rust"]],
        check=True,
    )
    metadata = {"tag": plan["tag"], "target": target, "recipe": spec, "sha256": sha256(asset)}
    asset.with_suffix(".json").write_text(compact(metadata) + "\n")


def api(endpoint, *, token=None, payload=None, missing_ok=False):
    command = ["gh", "api", endpoint, "-H", API_VERSION]
    if payload is not None:
        command.extend(["--method", "POST", "--input", "-"])
    env = dict(os.environ, GH_TOKEN=token) if token else None
    # Only retry reads. An interrupted dispatch may have already started a build.
    attempts = 3 if payload is None else 1
    for attempt in range(attempts):
        proc = subprocess.run(
            command, input=compact(payload) if payload is not None else None,
            env=env, text=True, capture_output=True,
        )
        if proc.returncode == 0:
            return json.loads(proc.stdout)
        if missing_ok and "(HTTP 404)" in proc.stderr:
            return None
        is_http_error = "(HTTP " in proc.stderr
        is_retryable = not is_http_error or re.search(r"\(HTTP (429|5\d\d)\)", proc.stderr)
        if not is_retryable or attempt + 1 == attempts:
            raise ValueError(f"GitHub API failed for {endpoint}: {proc.stderr.strip()}")
        time.sleep(2 ** attempt)


def published(plan):
    tag = plan["tag"]
    release = api(f"repos/{FORK}/releases/tags/{tag}", missing_ok=True)
    if release is None:
        return False
    names = {asset["name"] for asset in release["assets"] if asset["state"] == "uploaded"}
    expected = {
        f"herdr-{row['target']}{suffix}"
        for row in plan["matrix"]
        for suffix in ("", ".json")
    }
    if release["tag_name"] != tag or release["draft"] or not expected <= names:
        raise ValueError(f"Herdr release {tag} has missing assets or invalid metadata")
    return True


def wait_for_run(run_id, token):
    deadline = time.monotonic() + 50 * 60
    while time.monotonic() < deadline:
        run = api(f"repos/{FORK}/actions/runs/{run_id}", token=token, missing_ok=True)
        if run and run["status"] == "completed":
            return run["conclusion"]
        time.sleep(15)
    raise ValueError(f"Herdr build {run_id} timed out")


def resolve(commit, groups):
    if not re.fullmatch("[0-9a-f]{40}", commit):
        raise ValueError("A full Agent Harbor commit SHA is required")
    for group in groups:
        plan = build_plan(group)
        tag = plan["tag"]
        if published(plan):
            print(f"Reusing Herdr {tag}", flush=True)
            continue
        token = os.environ.get("HERDR_BUILD_TOKEN")
        if not token:
            raise ValueError(
                f"Herdr {tag} has not been built. Set the HERDR_BUILD_TOKEN Actions secret "
                f"with Actions read/write on {FORK}."
            )
        result = api(
            f"repos/{FORK}/actions/workflows/{WORKFLOW}/dispatches",
            token=token,
            payload={"ref": "master", "inputs": {"harbor_commit": commit, "group": group, "tag": tag}},
        )
        print(f"Waiting for Herdr {tag} at {result['html_url']}", flush=True)
        conclusion = wait_for_run(result["workflow_run_id"], token)
        if conclusion != "success" or not published(plan):
            raise ValueError(f"Herdr {tag} build ended with {conclusion}: {result['html_url']}")
        print(f"Herdr {tag} is ready", flush=True)


def stage(target, output):
    plan = build_plan(group_for(target))
    name = f"herdr-{target}"
    candidate = output / f"herdr-candidate-{target}"
    metadata_path = candidate.with_suffix(".build.json")
    base = f"https://github.com/{FORK}/releases/download/{plan['tag']}/{name}"
    for suffix, path in ((".json", metadata_path), ("", candidate)):
        subprocess.run(
            ["curl", "-fsSL", "--retry", "3", "--max-time", "180", base + suffix, "-o", path],
            check=True,
        )
    metadata = json.loads(metadata_path.read_text())
    digest = sha256(candidate)
    expected = {"tag": plan["tag"], "target": target, "recipe": plan["recipe"], "sha256": digest}
    if metadata != expected:
        raise ValueError(f"Herdr {target} build metadata or SHA-256 does not match {plan['tag']}")
    stamp_candidate(candidate, plan["recipe"], digest)


def stamp_candidate(candidate, spec, digest):
    # Keep the candidate stamps used by bridge/package.sh and existing local fixtures.
    patches = {patch["path"]: patch["sha256"] for patch in spec["patches"]}
    if "docs/herdr-resume-command.patch" not in patches or "docs/herdr-remote-executable.patch" not in patches:
        raise ValueError("The Herdr recovery and remote-executable patches are required for packaging")
    candidate.with_suffix(".source").write_text("60a5316204b0c538229defb2628e50660a469b85\n")
    candidate.with_suffix(".sha256").write_text(digest + "\n")
    candidate.with_suffix(".upstream").write_text(spec["upstream_commit"] + "\n")
    candidate.with_suffix(".remote-patch.sha256").write_text(patches["docs/herdr-remote-executable.patch"] + "\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    plan = commands.add_parser("plan")
    plan.add_argument("group", choices=GROUPS)
    plan.add_argument("output", type=Path)
    resolver = commands.add_parser("resolve")
    resolver.add_argument("commit")
    resolver.add_argument("groups", choices=GROUPS, nargs="+")
    builder = commands.add_parser("build")
    builder.add_argument("target", choices=TARGETS)
    builder.add_argument("workspace", type=Path)
    builder.add_argument("output", type=Path)
    stage_parser = commands.add_parser("stage")
    stage_parser.add_argument("target", choices=TARGETS)
    stage_parser.add_argument("output", type=Path)
    patch = commands.add_parser("apply")
    patch.add_argument("source", type=Path)
    stamp = commands.add_parser("stamp")
    stamp.add_argument("candidate", type=Path)
    commands.add_parser("base")
    args = parser.parse_args()
    if args.command == "plan":
        write_plan(args.group, args.output)
    elif args.command == "resolve":
        resolve(args.commit, args.groups)
    elif args.command == "build":
        build(args.target, args.workspace.resolve(), args.output.resolve())
    elif args.command == "stage":
        stage(args.target, args.output)
    elif args.command == "apply":
        apply_patches(args.source)
    elif args.command == "stamp":
        stamp_candidate(args.candidate, recipe(), sha256(args.candidate))
    else:
        print(recipe()["upstream_commit"])


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as error:
        sys.exit(str(error))
