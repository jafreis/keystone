#!/usr/bin/env python3
# SPDX-License-Identifier: MPL-2.0

"""Regression tests for the commit-range helper without external dependencies."""

from __future__ import annotations

import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest


PROJECT_ROOT = Path(__file__).resolve().parents[1]
HELPER = Path(__file__).resolve().with_name("check_commit_messages.sh")

# The helper must run the whole commit-msg stage, so the fixture rejects any
# invocation that names a hook id (for example `run commitlint`).
FAKE_PRE_COMMIT = r'''#!/usr/bin/env python3
import json
import os
from pathlib import Path
import sys

args = sys.argv[1:]
try:
    if len(args) != 5 or args[:3] != ["run", "--hook-stage", "commit-msg"]:
        raise ValueError("expected the whole commit-msg stage without a hook id")
    if args[3] != "--commit-msg-filename":
        raise ValueError("expected --commit-msg-filename")
    message_path = Path(args[4])
    message = message_path.read_text(encoding="utf-8")
except (ValueError, OSError) as error:
    print(f"fixture hook invocation error: {error}", file=sys.stderr)
    sys.exit(2)

with Path(os.environ["COMMIT_MESSAGE_CAPTURE"]).open("a", encoding="utf-8") as capture:
    capture.write(json.dumps({"args": args, "message": message}) + "\n")

if "[invalid]" in message:
    print("fixture commit-msg stage rejected message", file=sys.stderr)
    sys.exit(1)
'''


def git_test_environment() -> dict[str, str]:
    """Return a subprocess environment without inherited Git repository state."""
    return {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}


class CommitMessageRangeTests(unittest.TestCase):
    OBJECT_FORMAT = "sha1"

    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory(prefix="keystone-commit-range-")
        self.root = Path(self.temp.name)
        self.repo = self.root / "repo"
        self.repo.mkdir()
        self.bin_dir = self.root / "bin"
        self.bin_dir.mkdir()
        fake = self.bin_dir / "pre-commit"
        fake.write_text(FAKE_PRE_COMMIT, encoding="utf-8")
        fake.chmod(0o755)
        self.capture = self.root / "messages.jsonl"

        subprocess.run(
            ["git", "init", "--initial-branch=main", f"--object-format={self.OBJECT_FORMAT}"],
            cwd=self.repo,
            env=git_test_environment(),
            check=True,
            capture_output=True,
            text=True,
        )
        self.git("config", "user.name", "Commit Range Test")
        self.git("config", "user.email", "commit-range@example.invalid")

        fixture_files = (
            PROJECT_ROOT / ".pre-commit-config.yaml",
            PROJECT_ROOT / ".commitlintrc.yaml",
            HELPER,
        )
        for source in fixture_files:
            destination = self.repo / source.relative_to(PROJECT_ROOT)
            destination.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(source, destination)
        self.git(
            "add",
            ".pre-commit-config.yaml",
            ".commitlintrc.yaml",
            "hooks/check_commit_messages.sh",
        )
        self.git_commit("chore: establish fixture baseline\n")
        self.base = self.git("rev-parse", "HEAD")

        self.env = git_test_environment()
        self.env["PATH"] = os.pathsep.join((str(self.bin_dir), self.env.get("PATH", "")))
        self.env["COMMIT_MESSAGE_CAPTURE"] = str(self.capture)
        self.env["TMPDIR"] = str(self.root)

    def tearDown(self) -> None:
        self.temp.cleanup()

    def git(self, *args: str) -> str:
        result = subprocess.run(
            ["git", *args],
            cwd=self.repo,
            env=git_test_environment(),
            check=True,
            capture_output=True,
            text=True,
        )
        return result.stdout.strip()

    def git_commit(self, message: str, filename: str = "change.txt") -> str:
        (self.repo / filename).write_text(message, encoding="utf-8")
        self.git("add", filename)
        message_file = self.root / "commit-message.txt"
        message_file.write_text(message, encoding="utf-8")
        subprocess.run(
            ["git", "commit", "--no-verify", "-F", str(message_file)],
            cwd=self.repo,
            env=git_test_environment(),
            check=True,
            capture_output=True,
            text=True,
        )
        return self.git("rev-parse", "HEAD")

    def git_message(self, revision: str) -> str:
        result = subprocess.run(
            ["git", "show", "--quiet", "--format=%B", revision],
            cwd=self.repo,
            env=git_test_environment(),
            check=True,
            capture_output=True,
            text=True,
        )
        return result.stdout

    def run_helper(self, base: str, head: str) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [str(self.repo / "hooks" / "check_commit_messages.sh"), base, head],
            cwd=self.repo,
            env=self.env,
            capture_output=True,
            text=True,
        )

    def captured_messages(self) -> list[dict[str, object]]:
        if not self.capture.exists():
            return []
        return [json.loads(line) for line in self.capture.read_text(encoding="utf-8").splitlines()]

    def clear_capture(self) -> None:
        self.capture.unlink(missing_ok=True)

    def test_empty_range_succeeds_without_invoking_the_commit_msg_stage(self) -> None:
        result = self.run_helper(self.base, self.base)

        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(self.captured_messages(), [])

    def test_runs_the_whole_commit_msg_stage_without_a_hook_id(self) -> None:
        commit = self.git_commit("fix(discovery): validate every hook\n")

        result = self.run_helper(self.base, commit)

        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        captured = self.captured_messages()
        self.assertEqual(len(captured), 1)
        args = captured[0]["args"]
        self.assertEqual(args[:3], ["run", "--hook-stage", "commit-msg"])
        self.assertEqual(args[3], "--commit-msg-filename")
        self.assertEqual(len(args), 5)

    def test_invalid_earlier_commit_fails_even_when_head_is_valid(self) -> None:
        invalid_sha = self.git_commit("message [invalid]\n", "invalid.txt")
        valid_sha = self.git_commit("fix(discovery): later valid commit\n", "valid.txt")

        result = self.run_helper(self.base, "HEAD")

        self.assertNotEqual(result.returncode, 0)
        self.assertIn(invalid_sha, result.stdout + result.stderr)
        self.assertEqual(
            [entry["message"] for entry in self.captured_messages()],
            [self.git_message(invalid_sha), self.git_message(valid_sha)],
        )

    def test_multiline_breaking_message_is_passed_intact(self) -> None:
        message = (
            "feat(discovery): replace baseline field\n\n"
            "Keep this body line.\n\n"
            "BREAKING CHANGE: rename the baseline field.\n"
        )
        commit = self.git_commit(message)

        result = self.run_helper(self.base, commit)

        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        captured = [entry["message"] for entry in self.captured_messages()]
        self.assertEqual(captured, [self.git_message(commit)])
        self.assertIn("BREAKING CHANGE: rename the baseline field.", captured[0])

    def test_divergent_pr_history_and_detached_head_validate_head_only(self) -> None:
        self.git("switch", "-c", "target", self.base)
        self.git_commit("docs: update target branch\n", "target.txt")
        self.git("switch", "-c", "pr-head", self.base)
        pr_commit = self.git_commit("feat: add pull request change\n", "pull-request.txt")

        result = self.run_helper("target", "pr-head")

        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(
            [entry["message"] for entry in self.captured_messages()],
            [self.git_message(pr_commit)],
        )

        self.clear_capture()
        self.git("switch", "--detach", pr_commit)
        detached = self.run_helper(self.base, "HEAD")

        self.assertEqual(detached.returncode, 0, detached.stdout + detached.stderr)
        self.assertEqual(
            [entry["message"] for entry in self.captured_messages()],
            [self.git_message(pr_commit)],
        )

    def test_invalid_merge_commit_is_included(self) -> None:
        self.git("switch", "-c", "merge-main", self.base)
        self.git_commit("fix: main branch change\n", "main.txt")
        self.git("switch", "-c", "topic", self.base)
        self.git_commit("feat: topic branch change\n", "topic.txt")
        self.git("switch", "merge-main")
        self.git("merge", "--no-ff", "-m", "Merge [invalid] topic", "topic")
        merge_commit = self.git("rev-parse", "HEAD")

        result = self.run_helper(self.base, merge_commit)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn(merge_commit, result.stdout + result.stderr)
        self.assertEqual(len(self.captured_messages()), 3)

    def test_missing_or_unrelated_refs_fail_before_invoking_hook(self) -> None:
        missing = self.run_helper("missing-ref", "HEAD")
        self.assertNotEqual(missing.returncode, 0)
        self.assertIn("cannot resolve base ref", missing.stderr)

        tree = self.git("rev-parse", "HEAD^{tree}")
        orphan = self.git("commit-tree", tree, "-m", "chore: unrelated history")
        self.git("update-ref", "refs/heads/orphan", orphan)
        unrelated = self.run_helper(self.base, "orphan")
        self.assertNotEqual(unrelated.returncode, 0)
        self.assertIn("no common history", unrelated.stderr)
        self.assertEqual(self.captured_messages(), [])

    def test_zero_object_ids_of_either_length_are_rejected(self) -> None:
        for zero in ("0" * 40, "0" * 64):
            with self.subTest(zero=len(zero)):
                for base, head in ((zero, "HEAD"), ("HEAD", zero)):
                    result = self.run_helper(base, head)

                    self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
                    self.assertIn("zero object IDs", result.stderr)
        self.assertEqual(self.captured_messages(), [])


class Sha256CommitMessageRangeTests(CommitMessageRangeTests):
    """Run the same range cases in a repository with SHA-256 object IDs."""

    OBJECT_FORMAT = "sha256"

    def test_fixture_uses_sha256_object_ids(self) -> None:
        self.assertEqual(len(self.base), 64)
        self.assertEqual(self.git("rev-parse", "--show-object-format"), "sha256")


if __name__ == "__main__":
    unittest.main()
