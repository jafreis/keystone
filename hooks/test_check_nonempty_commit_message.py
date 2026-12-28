# SPDX-License-Identifier: MPL-2.0

"""Tests for the commit-msg guard using disposable Git repositories."""

from pathlib import Path
import os
import subprocess
import sys
import tempfile
import unittest
from unittest import mock


SCRIPT = Path(__file__).resolve().with_name("check_nonempty_commit_message.py")


def git_test_environment(**overrides):
    """Return a subprocess environment without inherited Git repository state."""
    environment = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
    environment.update(overrides)
    return environment


class CommitMessageGuardTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temporary_directory = tempfile.TemporaryDirectory(prefix="keystone-commit-guard-")
        cls.repository = Path(cls.temporary_directory.name) / "fixture repository"
        cls.repository.mkdir()
        subprocess.run(
            ["git", "init", "--quiet"],
            cwd=cls.repository,
            env=git_test_environment(),
            check=True,
        )
        cls.message_path = cls.repository / "message file with spaces.txt"

    @classmethod
    def tearDownClass(cls):
        cls.temporary_directory.cleanup()

    def run_guard(self, message, comment_char="#"):
        subprocess.run(
            ["git", "config", "core.commentChar", comment_char],
            cwd=self.repository,
            env=git_test_environment(),
            check=True,
        )
        self.message_path.write_text(message, encoding="utf-8")
        return subprocess.run(
            [sys.executable, str(SCRIPT), str(self.message_path)],
            cwd=self.repository,
            env=git_test_environment(),
            capture_output=True,
            text=True,
            check=False,
        )

    def test_accepts_a_nonempty_message_from_a_path_with_spaces(self):
        result = self.run_guard("feat(discovery): add bounded fetch\n")

        self.assertEqual(result.returncode, 0, result.stderr)

    def test_rejects_whitespace_only_message(self):
        result = self.run_guard(" \n\t\n")

        self.assertEqual(result.returncode, 1)
        self.assertIn("non-empty header", result.stderr)

    def test_rejects_comment_only_message(self):
        result = self.run_guard("# commit template hint\n# more guidance\n")

        self.assertEqual(result.returncode, 1)
        self.assertIn("non-empty header", result.stderr)

    def test_rejects_content_only_after_the_comment_scissor(self):
        result = self.run_guard(
            "# ------------------------ >8 ------------------------\n"
            "feat(discovery): hidden below scissor\n"
        )

        self.assertEqual(result.returncode, 1)
        self.assertIn("non-empty header", result.stderr)

    def test_uses_a_custom_git_comment_character(self):
        result = self.run_guard("; template comment\n", comment_char=";")

        self.assertEqual(result.returncode, 1)
        self.assertIn("non-empty header", result.stderr)

    def test_hook_git_environment_does_not_change_another_repository(self):
        # Git hooks in a linked worktree export the repository they run for.
        # The test fixture must use its own repository, not that inherited one.
        other = Path(self.temporary_directory.name) / "other repository"
        other.mkdir()
        subprocess.run(
            ["git", "init", "--quiet"],
            cwd=other,
            env=git_test_environment(),
            check=True,
        )
        other_git_dir = other / ".git"
        config_before = subprocess.run(
            ["git", "--git-dir", str(other_git_dir), "config", "--local", "--list"],
            env=git_test_environment(),
            capture_output=True,
            text=True,
            check=True,
        ).stdout

        inherited = {
            "GIT_DIR": str(other_git_dir),
            "GIT_WORK_TREE": str(other),
            "GIT_INDEX_FILE": str(other_git_dir / "index"),
        }
        with mock.patch.dict(os.environ, inherited):
            result = self.run_guard("; template comment\n", comment_char=";")

        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("non-empty header", result.stderr)
        config_after = subprocess.run(
            ["git", "--git-dir", str(other_git_dir), "config", "--local", "--list"],
            env=git_test_environment(),
            capture_output=True,
            text=True,
            check=True,
        ).stdout
        self.assertEqual(config_after, config_before)

    def test_rejects_gpg_signature_only_content(self):
        result = self.run_guard("gpg: signature metadata\n")

        self.assertEqual(result.returncode, 1)
        self.assertIn("non-empty header", result.stderr)

    def test_rejects_missing_or_extra_arguments(self):
        for arguments in ([], [str(self.message_path), "extra"]):
            with self.subTest(arguments=arguments):
                result = subprocess.run(
                    [sys.executable, str(SCRIPT), *arguments],
                    cwd=self.repository,
                    env=git_test_environment(),
                    capture_output=True,
                    text=True,
                    check=False,
                )

                self.assertEqual(result.returncode, 2)
                self.assertIn("expected one commit-message file path", result.stderr)

    def test_rejects_an_unreadable_message_path(self):
        for path in (self.repository / "missing message.txt", self.repository):
            with self.subTest(path=path):
                result = subprocess.run(
                    [sys.executable, str(SCRIPT), str(path)],
                    cwd=self.repository,
                    env=git_test_environment(),
                    capture_output=True,
                    text=True,
                    check=False,
                )

                self.assertEqual(result.returncode, 2)
                self.assertIn("cannot read commit message", result.stderr)

    def test_rejects_invalid_utf8(self):
        self.message_path.write_bytes(b"\xff\xfe")
        result = subprocess.run(
            [sys.executable, str(SCRIPT), str(self.message_path)],
            cwd=self.repository,
            env=git_test_environment(),
            capture_output=True,
            text=True,
            check=False,
        )

        self.assertEqual(result.returncode, 2)
        self.assertIn("cannot read commit message", result.stderr)

    def test_rejects_a_git_configuration_failure(self):
        configuration = self.repository / "malformed gitconfig"
        configuration.write_text("[broken\n", encoding="utf-8")
        self.message_path.write_text("chore: valid header\n", encoding="utf-8")
        result = subprocess.run(
            [sys.executable, str(SCRIPT), str(self.message_path)],
            cwd=self.repository,
            env=git_test_environment(GIT_CONFIG_GLOBAL=str(configuration)),
            capture_output=True,
            text=True,
            check=False,
        )

        self.assertEqual(result.returncode, 2)
        self.assertIn("cannot read Git's core.commentChar setting", result.stderr)


if __name__ == "__main__":
    unittest.main()
