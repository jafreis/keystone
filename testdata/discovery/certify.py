#!/usr/bin/env python3
"""Certify the pinned Bazel and Target Determinator fixture lane.

The verifier deliberately accepts local binary paths only. It checks the
Linux amd64 host, hashes both binaries before invoking either one, and records
each command's stdout and stderr separately in the requested evidence
directory.
"""

from __future__ import annotations

import argparse
from dataclasses import dataclass
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import signal
import shutil
import subprocess
import sys
import tempfile
import time
from typing import Any, Callable, Mapping, Sequence


class CertificationError(RuntimeError):
    """Raised when certification cannot produce a complete passing result."""


@dataclass
class CommandResult:
    argv: list[str]
    returncode: int
    stdout: str
    stderr: str
    timed_out: bool = False
    duration_seconds: float = 0.0
    stdout_path: Path | None = None
    stderr_path: Path | None = None


LABEL_PATTERN = re.compile(r"//[A-Za-z0-9._/-]+:[A-Za-z0-9._/-]+$")
HEX_SHA256 = re.compile(r"[0-9a-fA-F]{64}$")
TERMINATION_GRACE_SECONDS = 2


def _sanitized_environment() -> dict[str, str]:
    environment = dict(os.environ)
    for key in list(environment):
        if key.startswith("GIT_"):
            del environment[key]
    environment.update(
        {
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_CONFIG_SYSTEM": os.devnull,
            "GIT_CONFIG_GLOBAL": os.devnull,
        }
    )
    return environment


def sha256_file(path: Path) -> str:
    if not path.is_file():
        raise CertificationError(f"binary is not a regular file: {path}")
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _safe_name(name: str) -> str:
    return re.sub(r"[^A-Za-z0-9_.-]+", "_", name)


def _write_command_logs(
    result: CommandResult, evidence_directory: Path, name: str
) -> CommandResult:
    evidence_directory.mkdir(parents=True, exist_ok=True)
    safe_name = _safe_name(name)
    stdout_path = evidence_directory / f"{safe_name}.stdout"
    stderr_path = evidence_directory / f"{safe_name}.stderr"
    stdout_path.write_text(result.stdout, encoding="utf-8")
    stderr_path.write_text(result.stderr, encoding="utf-8")
    result.stdout_path = stdout_path
    result.stderr_path = stderr_path
    return result


def run_command(
    argv: Sequence[os.PathLike[str] | str],
    *,
    cwd: Path | None = None,
    env: Mapping[str, str] | None = None,
    timeout: int,
    evidence_directory: Path,
    name: str,
) -> CommandResult:
    command = [os.fspath(argument) for argument in argv]
    command_environment = dict(env) if env is not None else _sanitized_environment()
    started = time.monotonic()
    process: subprocess.Popen[str] | None = None
    try:
        process = subprocess.Popen(
            command,
            cwd=cwd,
            env=command_environment,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            stdin=subprocess.DEVNULL,
            start_new_session=True,
        )
        stdout, stderr = process.communicate(timeout=timeout)
        result = CommandResult(
            argv=command,
            returncode=process.returncode,
            stdout=stdout,
            stderr=stderr,
            duration_seconds=time.monotonic() - started,
        )
        return _write_command_logs(result, evidence_directory, name)
    except subprocess.TimeoutExpired:
        assert process is not None
        try:
            os.killpg(process.pid, signal.SIGTERM)
        except ProcessLookupError:
            pass
        try:
            stdout, stderr = process.communicate(timeout=TERMINATION_GRACE_SECONDS)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(process.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            try:
                stdout, stderr = process.communicate(timeout=TERMINATION_GRACE_SECONDS)
            except subprocess.TimeoutExpired:
                process.kill()
                stdout, stderr = process.communicate()
        result = CommandResult(
            argv=command,
            returncode=process.returncode if process.returncode is not None else -1,
            stdout=stdout,
            stderr=stderr,
            timed_out=True,
            duration_seconds=time.monotonic() - started,
        )
        return _write_command_logs(result, evidence_directory, name)
    except OSError as error:
        result = CommandResult(
            argv=command,
            returncode=-1,
            stdout="",
            stderr=str(error),
            duration_seconds=time.monotonic() - started,
        )
        return _write_command_logs(result, evidence_directory, name)

def require_success(result: CommandResult, context: str) -> None:
    if result.timed_out:
        raise CertificationError(
            f"{context} timed out; stdout={result.stdout_path} "
            f"stderr={result.stderr_path}"
        )
    if result.returncode != 0:
        detail = result.stderr.strip() or "no stderr"
        raise CertificationError(
            f"{context} exited {result.returncode}: {detail}; "
            f"stdout={result.stdout_path} stderr={result.stderr_path}"
        )


def verify_binary_digest(*, binary: Path, expected_sha256: str, name: str) -> str:
    if not HEX_SHA256.fullmatch(expected_sha256):
        raise CertificationError(f"invalid pinned SHA-256 for {name}")

    actual_sha256 = sha256_file(binary)
    if actual_sha256.lower() != expected_sha256.lower():
        raise CertificationError(
            f"{name} SHA-256 mismatch: expected {expected_sha256}, "
            f"got {actual_sha256}; refusing to execute binary"
        )
    return actual_sha256


def run_binary_version(
    *,
    binary: Path,
    version_args: Sequence[str],
    expected_version: str,
    timeout: int,
    evidence_directory: Path,
    name: str,
) -> str:
    result = run_command(
        [binary, *version_args],
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=f"{name}.version",
    )
    require_success(result, f"{name} version command")
    version_output = result.stdout + result.stderr
    if expected_version not in version_output:
        raise CertificationError(
            f"{name} version output does not identify {expected_version}; "
            f"stdout={result.stdout_path} stderr={result.stderr_path}"
        )
    return version_output


def verify_binary_and_version(
    *,
    binary: Path,
    expected_sha256: str,
    version_args: Sequence[str],
    expected_version: str,
    timeout: int,
    evidence_directory: Path,
    name: str,
) -> str:
    verify_binary_digest(
        binary=binary,
        expected_sha256=expected_sha256,
        name=name,
    )
    return run_binary_version(
        binary=binary,
        version_args=version_args,
        expected_version=expected_version,
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=name,
    )


def normalize_label(label: str) -> str:
    """Normalize only the canonical spellings of the main repository."""
    if label.startswith("@@//"):
        label = label[2:]
    elif label.startswith("@_main//"):
        label = label[len("@_main") :]
    elif label.startswith("@//"):
        label = label[1:]
    if not LABEL_PATTERN.fullmatch(label):
        raise CertificationError(f"invalid Bazel label: {label!r}")
    return label


def parse_label_output(output: str, compatible_labels: set[str]) -> list[str]:
    """Validate complete newline-delimited output before sorting/deduping."""
    if not output or "\r" in output or not output.endswith("\n"):
        raise CertificationError("label output is not newline-delimited")

    labels: list[str] = []
    for raw_line in output[:-1].split("\n"):
        if not raw_line:
            raise CertificationError("label output contains a blank line")
        label = normalize_label(raw_line)
        if label not in compatible_labels:
            raise CertificationError(f"label is outside compatible scope: {label}")
        labels.append(label)
    if not labels:
        raise CertificationError("label output is empty")
    return sorted(set(labels))


def _load_json(path: Path) -> dict[str, Any]:
    try:
        value = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as error:
        raise CertificationError(f"cannot load JSON {path}: {error}") from error
    if not isinstance(value, dict):
        raise CertificationError(f"expected JSON object in {path}")
    return value


def _require_string(mapping: Mapping[str, Any], key: str, context: str) -> str:
    value = mapping.get(key)
    if not isinstance(value, str) or not value:
        raise CertificationError(f"{context}.{key} must be a non-empty string")
    return value


def _require_string_list(mapping: Mapping[str, Any], key: str, context: str) -> list[str]:
    value = mapping.get(key)
    if not isinstance(value, list) or not all(isinstance(item, str) for item in value):
        raise CertificationError(f"{context}.{key} must be a string array")
    return list(value)


def _validate_expected(expected: Mapping[str, Any]) -> dict[str, Any]:
    if expected.get("format") != 1:
        raise CertificationError("unsupported expected.json format")
    scope = _require_string(expected, "scope", "expected")
    if scope != "//cases:all":
        raise CertificationError(f"unexpected discovery scope: {scope}")
    if expected.get("platform") != "host":
        raise CertificationError("fixture certification requires platform=host")
    startup_flags = _require_string_list(expected, "startup_flags", "expected")
    if startup_flags != ["--ignore_all_rc_files"]:
        raise CertificationError("unexpected startup flags in expected.json")

    configurations = expected.get("configurations")
    if not isinstance(configurations, list) or len(configurations) != 2:
        raise CertificationError("expected exactly two fixture configurations")
    by_name: dict[str, dict[str, Any]] = {}
    for configuration in configurations:
        if not isinstance(configuration, dict):
            raise CertificationError("configuration entry must be an object")
        name = _require_string(configuration, "name", "configuration")
        flags = _require_string_list(configuration, "analysis_flags", name)
        labels = _require_string_list(configuration, "expected_labels", name)
        if labels != sorted(set(labels)):
            raise CertificationError(f"{name} expected labels must be sorted and unique")
        if len(labels) != (6 if name == "changed" else 5):
            raise CertificationError(f"unexpected label count for {name}")
        if name in by_name:
            raise CertificationError(f"duplicate configuration: {name}")
        by_name[name] = {
            "name": name,
            "analysis_flags": flags,
            "expected_labels": labels,
        }
    if set(by_name) != {"changed", "default"}:
        raise CertificationError("expected changed and default configurations")

    scope_labels = _require_string_list(expected, "scope_labels", "expected")
    if scope_labels != sorted(set(scope_labels)):
        raise CertificationError("expected.scope_labels must be sorted and unique")
    if len(scope_labels) != 7:
        raise CertificationError("expected seven labels in the compatible scope")
    if "//cases:unrelated" not in scope_labels:
        raise CertificationError("expected.scope_labels must include //cases:unrelated")
    missing = {
        label
        for name in ("changed", "default")
        for label in by_name[name]["expected_labels"]
        if label not in scope_labels
    }
    if missing:
        raise CertificationError(
            f"expected.scope_labels omits expected labels: {sorted(missing)}"
        )
    return {
        "scope": scope,
        "startup_flags": startup_flags,
        "configurations": by_name,
        "scope_labels": set(scope_labels),
    }


def _validate_toolchain(toolchain: Mapping[str, Any]) -> dict[str, Any]:
    if toolchain.get("format") != 1:
        raise CertificationError("unsupported toolchain.json format")
    if toolchain.get("workspace_mode") != "bzlmod":
        raise CertificationError("certification requires workspace_mode=bzlmod")
    host = toolchain.get("host")
    if not isinstance(host, dict) or host.get("os") != "linux" or host.get("architecture") != "amd64":
        raise CertificationError("toolchain host must be linux/amd64")
    for key in ("bazel", "target_determinator"):
        value = toolchain.get(key)
        if not isinstance(value, dict):
            raise CertificationError(f"toolchain.{key} must be an object")
        for field in ("repository", "release", "commit", "asset", "url", "sha256"):
            _require_string(value, field, f"toolchain.{key}")
        if not HEX_SHA256.fullmatch(value["sha256"]):
            raise CertificationError(f"toolchain.{key}.sha256 is not a SHA-256")
        version_args = value.get("version_args")
        if not isinstance(version_args, list) or not all(
            isinstance(item, str) for item in version_args
        ):
            raise CertificationError(f"toolchain.{key}.version_args must be a string array")
    return dict(toolchain)


def _host_architecture() -> str:
    value = platform.machine().lower()
    return {"x86_64": "amd64", "amd64": "amd64"}.get(value, value)


def _resolve_binary_path(value: Path, name: str) -> Path:
    try:
        resolved = value.expanduser().resolve(strict=True)
    except OSError as error:
        raise CertificationError(f"cannot resolve {name} path {value}: {error}") from error
    if not resolved.is_file() or not os.access(resolved, os.X_OK):
        raise CertificationError(f"{name} is not an executable file: {resolved}")
    return resolved


def _resolve_directory_path(value: Path, name: str) -> Path:
    try:
        resolved = value.expanduser().resolve(strict=True)
    except OSError as error:
        raise CertificationError(f"cannot resolve {name} path {value}: {error}") from error
    if not resolved.is_dir():
        raise CertificationError(f"{name} is not a directory: {resolved}")
    return resolved


def _require_linux_amd64() -> None:
    observed = f"{platform.system().lower()}/{_host_architecture()}"
    if observed != "linux/amd64":
        raise CertificationError(
            f"certification requires linux/amd64 execution; observed {observed}"
        )


def _git_command(fixture: Path, *arguments: str) -> list[str]:
    git_binary = shutil.which("git")
    if git_binary is None:
        raise CertificationError("git is not available on PATH")
    return [str(Path(git_binary).resolve()), "-C", str(fixture), *arguments]


def _git_output(
    fixture: Path,
    *arguments: str,
    timeout: int,
    evidence_directory: Path,
    name: str,
) -> str:
    result = run_command(
        _git_command(fixture, *arguments),
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=name,
    )
    require_success(result, f"git {' '.join(arguments)}")
    return result.stdout.strip()


def _assert_clean_detached_head(
    fixture: Path,
    expected_sha: str,
    *,
    timeout: int,
    evidence_directory: Path,
    name: str,
) -> None:
    actual_sha = _git_output(
        fixture,
        "rev-parse",
        "--verify",
        "HEAD",
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=f"{name}.sha",
    )
    if actual_sha != expected_sha:
        raise CertificationError(
            f"{name}: expected HEAD {expected_sha}, got {actual_sha}"
        )
    symbolic_head = run_command(
        _git_command(fixture, "symbolic-ref", "--quiet", "--short", "HEAD"),
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=f"{name}.symbolic-head",
    )
    if symbolic_head.timed_out or symbolic_head.returncode == 0:
        raise CertificationError(f"{name}: fixture is not detached")
    if _git_output(
        fixture,
        "status",
        "--porcelain",
        "--untracked-files=all",
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=f"{name}.status",
    ):
        raise CertificationError(f"{name}: fixture is not clean")


def _checkout(
    fixture: Path,
    revision: str,
    current_sha: str,
    *,
    timeout: int,
    evidence_directory: Path,
    name: str,
) -> None:
    _assert_clean_detached_head(
        fixture,
        current_sha,
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=f"{name}.before",
    )
    result = run_command(
        _git_command(fixture, "checkout", "--quiet", "--detach", revision),
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=name,
    )
    require_success(result, f"checkout {revision}")
    _assert_clean_detached_head(
        fixture,
        revision,
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=f"{name}.after",
    )


def _validate_fixture(
    fixture: Path,
    *,
    timeout: int,
    evidence_directory: Path,
) -> tuple[str, str]:
    base_sha = _git_output(
        fixture,
        "rev-parse",
        "--verify",
        "refs/heads/fixture-base^{commit}",
        timeout=timeout,
        evidence_directory=evidence_directory,
        name="fixture.base-sha",
    )
    head_sha = _git_output(
        fixture,
        "rev-parse",
        "--verify",
        "refs/heads/fixture-head^{commit}",
        timeout=timeout,
        evidence_directory=evidence_directory,
        name="fixture.head-sha",
    )
    parent_line = _git_output(
        fixture,
        "rev-list",
        "--parents",
        "-n",
        "1",
        head_sha,
        timeout=timeout,
        evidence_directory=evidence_directory,
        name="fixture.head-parent",
    ).split()
    if parent_line != [head_sha, base_sha]:
        raise CertificationError(
            f"fixture head must have exactly fixture base as its parent: {parent_line}"
        )
    _assert_clean_detached_head(
        fixture,
        head_sha,
        timeout=timeout,
        evidence_directory=evidence_directory,
        name="fixture.initial-state",
    )
    if _git_output(
        fixture,
        "remote",
        timeout=timeout,
        evidence_directory=evidence_directory,
        name="fixture.remote",
    ):
        raise CertificationError("fixture unexpectedly has a Git remote")

    expected_paths = {
        "M\tcases/direct.txt",
        "M\tcases/transitive.txt",
        "M\tcases/generator.txt",
        "M\tcases/selected.txt",
    }
    changed_paths = set(
        _git_output(
            fixture,
            "diff",
            "--name-status",
            base_sha,
            head_sha,
            timeout=timeout,
            evidence_directory=evidence_directory,
            name="fixture.diff",
        ).splitlines()
    )
    if changed_paths != expected_paths:
        raise CertificationError(f"unexpected fixture diff: {sorted(changed_paths)!r}")
    if _git_output(
        fixture,
        "rev-parse",
        "--is-inside-work-tree",
        timeout=timeout,
        evidence_directory=evidence_directory,
        name="fixture.worktree",
    ) != "true":
        raise CertificationError("fixture is not a Git worktree")
    return base_sha, head_sha


def _bazel_query(
    bazel: Path,
    fixture: Path,
    startup_flags: Sequence[str],
    analysis_flags: Sequence[str],
    expression: str,
    *,
    timeout: int,
    evidence_directory: Path,
    name: str,
) -> CommandResult:
    return run_command(
        [
            bazel,
            *startup_flags,
            "cquery",
            "--noshow_progress",
            "--output=starlark",
            "--starlark:expr=target.label",
            *analysis_flags,
            expression,
        ],
        cwd=fixture,
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=name,
    )


def _bazel_build(
    bazel: Path,
    fixture: Path,
    startup_flags: Sequence[str],
    analysis_flags: Sequence[str],
    *,
    timeout: int,
    evidence_directory: Path,
    name: str,
) -> CommandResult:
    return run_command(
        [
            bazel,
            *startup_flags,
            "build",
            "--noshow_progress",
            *analysis_flags,
            "//cases:generate",
            "//cases:generated_consumer",
        ],
        cwd=fixture,
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=name,
    )


def _bazel_shutdown(
    bazel: Path,
    fixture: Path,
    startup_flags: Sequence[str],
    *,
    timeout: int,
    evidence_directory: Path,
    name: str,
) -> CommandResult:
    return run_command(
        [bazel, *startup_flags, "shutdown"],
        cwd=fixture,
        timeout=timeout,
        evidence_directory=evidence_directory,
        name=name,
    )


def _bazel_startup_flags(
    expected_startup_flags: Sequence[str], bazel_user_root: Path
) -> list[str]:
    return [
        *expected_startup_flags,
        f"--output_user_root={bazel_user_root}",
    ]


def _run_bazel_lifecycle(
    operation: Callable[[], CommandResult],
    *,
    bazel: Path,
    fixture: Path,
    startup_flags: Sequence[str],
    timeout: int,
    evidence_directory: Path,
    shutdown_name: str,
    context: str,
) -> CommandResult:
    try:
        result = operation()
        require_success(result, context)
        return result
    finally:
        shutdown_result = _bazel_shutdown(
            bazel,
            fixture,
            startup_flags,
            timeout=timeout,
            evidence_directory=evidence_directory,
            name=shutdown_name,
        )
        if sys.exc_info()[0] is None:
            require_success(shutdown_result, f"{context} shutdown")


def _record_result(result: CommandResult) -> dict[str, Any]:
    return {
        "argv": result.argv,
        "returncode": result.returncode,
        "timed_out": result.timed_out,
        "duration_seconds": round(result.duration_seconds, 3),
        "stdout": str(result.stdout_path) if result.stdout_path else None,
        "stderr": str(result.stderr_path) if result.stderr_path else None,
    }


def certify(
    *,
    bazel: Path,
    target_determinator: Path,
    evidence_directory: Path,
    timeout: int,
    scratch_parent: Path | None = None,
) -> dict[str, Any]:
    bazel = _resolve_binary_path(Path(bazel), "Bazel")
    target_determinator = _resolve_binary_path(
        Path(target_determinator), "Target Determinator"
    )
    evidence_directory = Path(evidence_directory).expanduser().resolve()
    if scratch_parent is not None:
        scratch_parent = _resolve_directory_path(Path(scratch_parent), "scratch parent")
    _require_linux_amd64()
    repository = Path(__file__).resolve().parents[2]
    expected = _validate_expected(
        _load_json(repository / "testdata/discovery/expected.json")
    )
    toolchain = _validate_toolchain(
        _load_json(repository / "testdata/discovery/toolchain.json")
    )
    evidence_directory.mkdir(parents=True, exist_ok=True)
    summary: dict[str, Any] = {
        "status": "running",
        "workspace_mode": toolchain["workspace_mode"],
        "platform": "linux/amd64",
        "toolchain": toolchain,
        "configurations": {},
    }

    bazel_metadata = toolchain["bazel"]
    target_metadata = toolchain["target_determinator"]
    bazel_sha256 = verify_binary_digest(
        binary=bazel,
        expected_sha256=bazel_metadata["sha256"],
        name="bazel",
    )
    target_sha256 = verify_binary_digest(
        binary=target_determinator,
        expected_sha256=target_metadata["sha256"],
        name="target-determinator",
    )
    summary["verified_sha256"] = {
        "bazel": bazel_sha256,
        "target_determinator": target_sha256,
    }
    summary["versions"] = {
        "bazel": run_binary_version(
            binary=bazel,
            version_args=bazel_metadata["version_args"],
            expected_version=bazel_metadata["release"],
            timeout=timeout,
            evidence_directory=evidence_directory,
            name="bazel",
        ),
        "target_determinator": run_binary_version(
            binary=target_determinator,
            version_args=target_metadata["version_args"],
            expected_version=target_metadata["release"].lstrip("v"),
            timeout=timeout,
            evidence_directory=evidence_directory,
            name="target-determinator",
        ),
    }

    scratch_kwargs: dict[str, Any] = {"prefix": "keystone-discovery-certify-"}
    if scratch_parent is not None:
        scratch_kwargs["dir"] = scratch_parent
    with tempfile.TemporaryDirectory(**scratch_kwargs) as scratch_name:
        scratch = Path(scratch_name).resolve()
        fixture = (scratch / "fixture").resolve()
        init_result = run_command(
            [repository / "testdata/discovery/init.sh", fixture],
            cwd=repository,
            timeout=timeout,
            evidence_directory=evidence_directory,
            name="fixture.init",
        )
        require_success(init_result, "fixture initialization")
        base_sha, head_sha = _validate_fixture(
            fixture,
            timeout=timeout,
            evidence_directory=evidence_directory,
        )
        summary["fixture"] = {
            "base_sha": base_sha,
            "head_sha": head_sha,
            "init_stdout": str(init_result.stdout_path),
            "init_stderr": str(init_result.stderr_path),
        }

        bazel_user_root = scratch / "bazel-user-root"
        startup_flags = _bazel_startup_flags(
            expected["startup_flags"], bazel_user_root
        )
        summary["bazel_startup_flags"] = startup_flags

        current_revision = head_sha
        for revision_name, revision in (("base", base_sha), ("head", head_sha)):
            if revision != current_revision:
                _checkout(
                    fixture,
                    revision,
                    current_revision,
                    timeout=timeout,
                    evidence_directory=evidence_directory,
                    name=f"fixture.checkout.{revision_name}",
                )
                current_revision = revision
            else:
                _assert_clean_detached_head(
                    fixture,
                    revision,
                    timeout=timeout,
                    evidence_directory=evidence_directory,
                    name=f"fixture.checkout.{revision_name}.existing",
                )
            for configuration_name, configuration in expected["configurations"].items():
                scope_context = (
                    f"Bazel {revision_name} {configuration_name} scope query"
                )
                query_result = _run_bazel_lifecycle(
                    lambda: _bazel_query(
                        bazel,
                        fixture,
                        startup_flags,
                        configuration["analysis_flags"],
                        expected["scope"],
                        timeout=timeout,
                        evidence_directory=evidence_directory,
                        name=f"bazel.{revision_name}.{configuration_name}.scope",
                    ),
                    bazel=bazel,
                    fixture=fixture,
                    startup_flags=startup_flags,
                    timeout=timeout,
                    evidence_directory=evidence_directory,
                    shutdown_name=(
                        f"bazel.{revision_name}.{configuration_name}.scope-shutdown"
                    ),
                    context=scope_context,
                )
                labels = parse_label_output(query_result.stdout, expected["scope_labels"])
                if revision_name == "head" and set(labels) != expected["scope_labels"]:
                    raise CertificationError(
                        f"head {configuration_name} scope did not resolve all seven labels"
                    )
                summary["configurations"].setdefault(configuration_name, {})[
                    f"{revision_name}_scope_labels"
                ] = labels

                select_context = (
                    f"Bazel {revision_name} {configuration_name} select query"
                )
                dependency_result = _run_bazel_lifecycle(
                    lambda: _bazel_query(
                        bazel,
                        fixture,
                        startup_flags,
                        configuration["analysis_flags"],
                        "labels(srcs, //cases:configured)",
                        timeout=timeout,
                        evidence_directory=evidence_directory,
                        name=f"bazel.{revision_name}.{configuration_name}.select",
                    ),
                    bazel=bazel,
                    fixture=fixture,
                    startup_flags=startup_flags,
                    timeout=timeout,
                    evidence_directory=evidence_directory,
                    shutdown_name=(
                        f"bazel.{revision_name}.{configuration_name}.select-shutdown"
                    ),
                    context=select_context,
                )
                dependency_labels = parse_label_output(
                    dependency_result.stdout,
                    {
                        "//cases:selected.txt",
                        "//cases:default.txt",
                    },
                )
                selected = (
                    "//cases:selected.txt"
                    if configuration_name == "changed"
                    else "//cases:default.txt"
                )
                inactive = (
                    "//cases:default.txt"
                    if configuration_name == "changed"
                    else "//cases:selected.txt"
                )
                if dependency_labels != [selected] or inactive in dependency_labels:
                    raise CertificationError(
                        f"select() dependency is wrong for {revision_name}/"
                        f"{configuration_name}: {dependency_labels}"
                    )
                summary["configurations"][configuration_name][
                    f"{revision_name}_selected_dependency"
                ] = selected

        _assert_clean_detached_head(
            fixture,
            head_sha,
            timeout=timeout,
            evidence_directory=evidence_directory,
            name="fixture.head-before-builds",
        )
        source_bytes = (fixture / "cases/generator.txt").read_bytes()
        for configuration_name, configuration in expected["configurations"].items():
            build_context = f"Bazel head {configuration_name} build"
            build_result = _run_bazel_lifecycle(
                lambda: _bazel_build(
                    bazel,
                    fixture,
                    startup_flags,
                    configuration["analysis_flags"],
                    timeout=timeout,
                    evidence_directory=evidence_directory,
                    name=f"bazel.head.{configuration_name}.build",
                ),
                bazel=bazel,
                fixture=fixture,
                startup_flags=startup_flags,
                timeout=timeout,
                evidence_directory=evidence_directory,
                shutdown_name=f"bazel.head.{configuration_name}.build-shutdown",
                context=build_context,
            )
            generated = fixture / "bazel-bin/cases/generated.txt"
            consumer = fixture / "bazel-bin/cases/generated_consumer.out"
            if not generated.is_file() or not consumer.is_file():
                raise CertificationError(
                    f"generated outputs missing for {configuration_name}"
                )
            if generated.read_bytes() != source_bytes or consumer.read_bytes() != source_bytes:
                raise CertificationError(
                    f"generated output bytes differ from head generator.txt for "
                    f"{configuration_name}"
                )
            summary["configurations"][configuration_name]["build"] = _record_result(
                build_result
            )

            comparison_argv: list[os.PathLike[str] | str] = [
                target_determinator,
                "-working-directory",
                fixture,
                "-bazel",
                bazel,
                "-targets",
                expected["scope"],
                "-nocache_results",
                "-before-query-error-behavior",
                "fatal",
            ]
            for flag in startup_flags:
                comparison_argv.extend(["-bazel-startup-opts", flag])
            for flag in configuration["analysis_flags"]:
                comparison_argv.extend(["-bazel-opts", flag])
            comparison_argv.append(base_sha)
            _assert_clean_detached_head(
                fixture,
                head_sha,
                timeout=timeout,
                evidence_directory=evidence_directory,
                name=f"fixture.before-comparison.{configuration_name}",
            )
            comparison_context = (
                f"Target Determinator {configuration_name} comparison"
            )

            def run_comparison() -> CommandResult:
                result = run_command(
                    comparison_argv,
                    cwd=fixture,
                    timeout=timeout,
                    evidence_directory=evidence_directory,
                    name=f"target-determinator.{configuration_name}",
                )
                _assert_clean_detached_head(
                    fixture,
                    head_sha,
                    timeout=timeout,
                    evidence_directory=evidence_directory,
                    name=f"fixture.after-comparison.{configuration_name}",
                )
                require_success(result, comparison_context)
                return result

            comparison_result = _run_bazel_lifecycle(
                run_comparison,
                bazel=bazel,
                fixture=fixture,
                startup_flags=startup_flags,
                timeout=timeout,
                evidence_directory=evidence_directory,
                shutdown_name=f"bazel.{configuration_name}.shutdown",
                context=comparison_context,
            )
            observed = parse_label_output(
                comparison_result.stdout, expected["scope_labels"]
            )
            expected_labels = configuration["expected_labels"]
            if observed != expected_labels:
                raise CertificationError(
                    f"Target Determinator {configuration_name} labels mismatch: "
                    f"expected {expected_labels}, observed {observed}; "
                    f"stdout={comparison_result.stdout_path} "
                    f"stderr={comparison_result.stderr_path}"
                )
            if configuration_name == "default" and "//cases:configured" in observed:
                raise CertificationError("default comparison selected configured target")
            if "//cases:unrelated" in observed:
                raise CertificationError("comparison selected unrelated target")
            summary["configurations"][configuration_name]["expected_labels"] = expected_labels
            summary["configurations"][configuration_name]["observed_labels"] = observed
            summary["configurations"][configuration_name]["comparison"] = _record_result(
                comparison_result
            )

        _assert_clean_detached_head(
            fixture,
            head_sha,
            timeout=timeout,
            evidence_directory=evidence_directory,
            name="fixture.final-head",
        )
        summary["status"] = "passed"
        summary["scratch"] = "temporary and removed after success"

    (evidence_directory / "summary.json").write_text(
        json.dumps(summary, indent=2, sort_keys=True) + "\n", encoding="utf-8"
    )
    return summary


def _parse_args(argv: Sequence[str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bazel", type=Path, help="verified Linux amd64 Bazel binary")
    parser.add_argument(
        "--target-determinator",
        type=Path,
        help="verified Linux amd64 Target Determinator binary",
    )
    parser.add_argument(
        "--evidence-dir",
        type=Path,
        help="directory for separate command logs and summary.json",
    )
    parser.add_argument(
        "--scratch-parent",
        type=Path,
        help="optional parent for fresh temporary fixture scratch space",
    )
    parser.add_argument(
        "--timeout",
        type=int,
        default=180,
        help="per-subprocess timeout in seconds (default: 180)",
    )
    return parser.parse_args(argv)


def main(argv: Sequence[str] | None = None) -> int:
    args = _parse_args(argv or sys.argv[1:])
    if args.bazel is None or args.target_determinator is None or args.evidence_dir is None:
        print(
            "--bazel, --target-determinator and --evidence-dir are required",
            file=sys.stderr,
        )
        return 2
    if args.timeout <= 0:
        print("--timeout must be positive", file=sys.stderr)
        return 2
    try:
        summary = certify(
            bazel=args.bazel,
            target_determinator=args.target_determinator,
            evidence_directory=args.evidence_dir,
            timeout=args.timeout,
            scratch_parent=args.scratch_parent,
        )
    except CertificationError as error:
        print(f"certification unavailable: {error}", file=sys.stderr)
        return 1
    print(json.dumps(summary, indent=2, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
