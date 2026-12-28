#!/usr/bin/env python3
# SPDX-License-Identifier: MPL-2.0

"""Exercise the configured commit-msg stage with message-file fixtures."""

from __future__ import annotations

import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest


PROJECT_ROOT = Path(__file__).resolve().parents[1]
PRE_COMMIT = shutil.which("pre-commit")

FIXTURE_FILES = (
    ".pre-commit-config.yaml",
    ".commitlintrc.yaml",
    "hooks/check_nonempty_commit_message.py",
)


def git_test_environment() -> dict[str, str]:
    """Return a subprocess environment without inherited Git repository state."""
    return {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}


@unittest.skipUnless(PRE_COMMIT, "pre-commit must be installed to test the commit-msg stage")
class CommitMessagePolicyTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory(prefix="keystone-commitlint-")
        self.root = Path(self.temp.name)
        self.messages = self.root / "messages"
        self.messages.mkdir()
        self.repo = self.root / "repo"
        self.repo.mkdir()

        for filename in FIXTURE_FILES:
            destination = self.repo / filename
            destination.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(PROJECT_ROOT / filename, destination)
        subprocess.run(
            ["git", "init", "--initial-branch=main"],
            cwd=self.repo,
            env=git_test_environment(),
            check=True,
            capture_output=True,
            text=True,
        )
        subprocess.run(
            ["git", "config", "user.name", "Commit Message Policy Test"],
            cwd=self.repo,
            env=git_test_environment(),
            check=True,
        )
        subprocess.run(
            ["git", "config", "user.email", "commit-message-policy@example.invalid"],
            cwd=self.repo,
            env=git_test_environment(),
            check=True,
        )
        subprocess.run(
            ["git", "add", *FIXTURE_FILES],
            cwd=self.repo,
            env=git_test_environment(),
            check=True,
        )
        subprocess.run(
            ["git", "commit", "--no-verify", "-m", "chore: establish commit message test baseline"],
            cwd=self.repo,
            env=git_test_environment(),
            check=True,
            capture_output=True,
            text=True,
        )

    def tearDown(self) -> None:
        self.temp.cleanup()

    def run_stage(self, filename: str, message: str) -> subprocess.CompletedProcess[str]:
        """Run the whole commit-msg stage, as the commit-range helper does."""
        message_file = self.messages / filename
        message_file.write_text(message, encoding="utf-8")
        return subprocess.run(
            [
                PRE_COMMIT,
                "run",
                "--hook-stage",
                "commit-msg",
                "--commit-msg-filename",
                str(message_file),
            ],
            cwd=self.repo,
            env=git_test_environment(),
            capture_output=True,
            text=True,
        )

    def assert_accepted(self, prefix: str, messages: tuple[str, ...]) -> None:
        for index, message in enumerate(messages):
            with self.subTest(message=message.splitlines()[0]):
                result = self.run_stage(f"{prefix}-{index}.msg", message)
                output = result.stdout + result.stderr
                self.assertEqual(result.returncode, 0, output)
                self.assertNotIn("Failed", output)

    def assert_rejected(self, prefix: str, messages: tuple[str, ...], *, hook_id: str) -> None:
        """Require a failure reported by the named hook, not a crashed runner."""
        for index, message in enumerate(messages):
            with self.subTest(message=message.splitlines()[0] if message.strip() else repr(message)):
                result = self.run_stage(f"{prefix}-{index}.msg", message)
                output = result.stdout + result.stderr
                self.assertEqual(result.returncode, 1, output)
                self.assertIn(f"- hook id: {hook_id}", output)

    def test_valid_scoped_unscoped_and_breaking_messages_pass(self) -> None:
        self.assert_accepted(
            "valid",
            (
                "feat(discovery): validate pinned revisions\n",
                "chore: add pre-commit checks\n",
                "feat(discovery): replace baseline field\n\n"
                "Body text.\n\n"
                "BREAKING CHANGE: rename the baseline field.\n",
            ),
        )

    def test_generated_merge_revert_and_fixup_messages_pass(self) -> None:
        self.assert_accepted(
            "generated",
            (
                "Merge pull request #7 from topic\n",
                "Merge branch 'main' into topic\n",
                'Revert "feat: add a setting"\n',
                "fixup! feat: add a setting\n",
                "squash! feat: add a setting\n",
            ),
        )

    def test_malformed_messages_fail(self) -> None:
        self.assert_rejected(
            "malformed",
            (
                "arbitrary prose without a type\n",
                "fix: \n",
                "invalidtype: a subject\n",
            ),
            hook_id="commitlint",
        )

    def test_header_length_is_limited_to_100_characters(self) -> None:
        prefix = "feat: "
        at_limit = prefix + "x" * (100 - len(prefix)) + "\n"
        over_limit = prefix + "x" * (101 - len(prefix)) + "\n"
        self.assertEqual(len(at_limit.rstrip("\n")), 100)
        self.assertEqual(len(over_limit.rstrip("\n")), 101)

        self.assert_accepted("header-at-limit", (at_limit,))
        self.assert_rejected("header-over-limit", (over_limit,), hook_id="commitlint")

    def test_empty_and_comment_only_messages_fail(self) -> None:
        # commitlint skips blank input, so only the local guard can reject these.
        self.assert_rejected(
            "empty",
            (
                "",
                "\n\n",
                "# Please enter the commit message for your changes.\n",
                "\n# Lines starting with '#' will be ignored.\n",
            ),
            hook_id="commit-message-not-empty",
        )


if __name__ == "__main__":
    unittest.main()
