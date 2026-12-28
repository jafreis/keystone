#!/usr/bin/env python3
"""Focused tests for the discovery toolchain verifier."""

import os
import stat
import sys
import tempfile
import subprocess
import time
import unittest
from pathlib import Path
from unittest import mock


sys.path.insert(0, str(Path(__file__).parent))
import certify  # noqa: E402


REPOSITORY = Path(__file__).resolve().parents[2]
INIT = REPOSITORY / "testdata/discovery/init.sh"


class CertifyTest(unittest.TestCase):
    def test_validate_fixture_materializes_real_history_and_ignores_ambient_git(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            fixture = root / "fixture"
            subprocess.run([INIT, fixture], check=True, capture_output=True, text=True)
            outside = root / "outside"
            outside.mkdir()
            (outside / ".git-marker").write_text("outside")
            evidence = root / "evidence"

            with mock.patch.dict(
                "os.environ",
                {
                    "GIT_DIR": str(outside),
                    "GIT_WORK_TREE": str(outside),
                    "GIT_CONFIG_COUNT": "1",
                    "GIT_CONFIG_KEY_0": "core.bare",
                    "GIT_CONFIG_VALUE_0": "true",
                    "GIT_TEMPLATE_DIR": str(outside),
                },
                clear=False,
            ):
                base_sha, head_sha = certify._validate_fixture(
                    fixture,
                    timeout=2,
                    evidence_directory=evidence,
                )

            self.assertEqual(
                subprocess.check_output(
                    ["git", "-C", fixture, "rev-parse", "fixture-head^"],
                    env=certify._sanitized_environment(),
                    text=True,
                ).strip(),
                base_sha,
            )
            self.assertNotEqual(base_sha, head_sha)

    def test_bazel_query_requests_label_only_starlark_output(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            fake_bazel = root / "fake-bazel"
            fake_bazel.write_text("#!/bin/sh\nprintf '@@//cases:direct\\n'\n")
            fake_bazel.chmod(fake_bazel.stat().st_mode | stat.S_IXUSR)
            fixture = root / "fixture"
            fixture.mkdir()
            result = certify._bazel_query(
                fake_bazel,
                fixture,
                ["--ignore_all_rc_files"],
                [],
                "//cases:all",
                timeout=2,
                evidence_directory=root / "evidence",
                name="fake-bazel-query",
            )

            self.assertEqual(result.returncode, 0)
            self.assertIn("--output=starlark", result.argv)
            self.assertIn("--starlark:expr=target.label", result.argv)
            self.assertNotIn("--output=label", result.argv)
            self.assertEqual(
                certify.parse_label_output(result.stdout, {"//cases:direct"}),
                ["//cases:direct"],
            )

    def test_bazel_cquery_config_shutdown_lifecycle_keeps_state(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            state = root / "configuration-state"
            fake_bazel = root / "fake-bazel"
            fake_bazel.write_text(
                "#!/bin/sh\n"
                "command=''\n"
                "for arg in \"$@\"; do\n"
                "  case \"$arg\" in\n"
                "    cquery|config|shutdown) command=\"$arg\" ;;\n"
                "  esac\n"
                "done\n"
                "case \"$command\" in\n"
                f"  cquery) touch {state!s}; printf '@@//cases:direct\\n' ;;\n"
                "  config)\n"
                "    for arg in \"$@\"; do test \"$arg\" = '--batch' && exit 2; done\n"
                f"    test -f {state!s} || exit 2\n"
                "    printf '{\"configuration\":true}\\n' ;;\n"
                f"  shutdown) rm -f {state!s} ;;\n"
                "  *) exit 3 ;;\n"
                "esac\n"
            )
            fake_bazel.chmod(fake_bazel.stat().st_mode | stat.S_IXUSR)
            fixture = root / "fixture"
            fixture.mkdir()
            startup_flags = certify._bazel_startup_flags(
                ["--ignore_all_rc_files"], root / "bazel-user-root"
            )
            query = certify._bazel_query(
                fake_bazel,
                fixture,
                startup_flags,
                [],
                "//cases:all",
                timeout=2,
                evidence_directory=root / "evidence",
                name="lifecycle-query",
            )
            self.assertEqual(query.returncode, 0)
            self.assertNotIn("--batch", query.argv)
            self.assertIn("--ignore_all_rc_files", query.argv)

            config = certify.run_command(
                [fake_bazel, *startup_flags, "config", "--output=json", "--dump_all"],
                cwd=fixture,
                timeout=2,
                evidence_directory=root / "evidence",
                name="lifecycle-config",
            )
            self.assertEqual(config.returncode, 0)
            self.assertIn('"configuration":true', config.stdout)

            shutdown = certify._bazel_shutdown(
                fake_bazel,
                fixture,
                startup_flags,
                timeout=2,
                evidence_directory=root / "evidence",
                name="lifecycle-shutdown",
            )
            self.assertEqual(shutdown.returncode, 0)
            self.assertFalse(state.exists())

    def test_query_failure_still_attempts_bazel_shutdown(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            shutdown_result = certify.CommandResult(
                argv=["fake-bazel", "shutdown"],
                returncode=0,
                stdout="",
                stderr="",
            )
            with mock.patch.object(
                certify, "_bazel_shutdown", return_value=shutdown_result
            ) as shutdown:
                def failed_query():
                    raise certify.CertificationError("simulated query failure")

                with self.assertRaisesRegex(
                    certify.CertificationError, "simulated query failure"
                ):
                    certify._run_bazel_lifecycle(
                        failed_query,
                        bazel=root / "bazel",
                        fixture=root / "fixture",
                        startup_flags=["--ignore_all_rc_files"],
                        timeout=2,
                        evidence_directory=root / "evidence",
                        shutdown_name="query-failure-shutdown",
                        context="simulated query",
                    )
            shutdown.assert_called_once()

    def test_build_timeout_still_attempts_bazel_shutdown(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            timed_out_build = certify.CommandResult(
                argv=["fake-bazel", "build"],
                returncode=-1,
                stdout="partial",
                stderr="",
                timed_out=True,
            )
            shutdown_result = certify.CommandResult(
                argv=["fake-bazel", "shutdown"],
                returncode=0,
                stdout="",
                stderr="",
            )
            with mock.patch.object(
                certify, "_bazel_shutdown", return_value=shutdown_result
            ) as shutdown:
                with self.assertRaisesRegex(certify.CertificationError, "timed out"):
                    certify._run_bazel_lifecycle(
                        lambda: timed_out_build,
                        bazel=root / "bazel",
                        fixture=root / "fixture",
                        startup_flags=["--ignore_all_rc_files"],
                        timeout=2,
                        evidence_directory=root / "evidence",
                        shutdown_name="build-timeout-shutdown",
                        context="simulated build",
                    )
            shutdown.assert_called_once()

    def test_timeout_terminates_descendants(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            marker = root / "child-finished"
            child_code = (
                "import time; time.sleep(0.4); "
                f"open({str(marker)!r}, 'w', encoding='utf-8').write('finished')"
            )
            parent = root / "parent.py"
            parent.write_text(
                "import subprocess, sys, time\n"
                f"subprocess.Popen([sys.executable, '-c', {child_code!r}])\n"
                "time.sleep(10)\n"
            )
            result = certify.run_command(
                [sys.executable, parent],
                timeout=0.2,
                evidence_directory=root / "evidence",
                name="timeout-parent",
            )

            self.assertTrue(result.timed_out)
            time.sleep(0.7)
            self.assertFalse(marker.exists())

    def test_certify_resolves_relative_paths_at_entry(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "bazel").write_text("#!/bin/sh\nexit 0\n")
            (root / "target-determinator").write_text("#!/bin/sh\nexit 0\n")
            (root / "bazel").chmod(0o755)
            (root / "target-determinator").chmod(0o755)
            (root / "scratch").mkdir()
            resolved_files = []
            resolved_directories = []
            original_file_resolver = certify._resolve_binary_path
            original_directory_resolver = certify._resolve_directory_path

            def resolve_file(value, name):
                result = original_file_resolver(value, name)
                resolved_files.append(result)
                return result

            def resolve_directory(value, name):
                result = original_directory_resolver(value, name)
                resolved_directories.append(result)
                return result

            previous_directory = Path.cwd()
            try:
                os.chdir(root)
                with mock.patch.object(
                    certify, "_resolve_binary_path", side_effect=resolve_file
                ), mock.patch.object(
                    certify, "_resolve_directory_path", side_effect=resolve_directory
                ), mock.patch.object(
                    certify,
                    "_require_linux_amd64",
                    side_effect=certify.CertificationError("stop after path resolution"),
                ):
                    with self.assertRaises(certify.CertificationError):
                        certify.certify(
                            bazel=Path("bazel"),
                            target_determinator=Path("target-determinator"),
                            evidence_directory=Path("evidence"),
                            timeout=2,
                            scratch_parent=Path("scratch"),
                        )
            finally:
                os.chdir(previous_directory)

            self.assertTrue(resolved_files)
            self.assertTrue(all(path.is_absolute() for path in resolved_files))
            self.assertEqual(len(resolved_directories), 1)
            self.assertTrue(resolved_directories[0].is_absolute())

    def test_checksum_mismatch_prevents_version_command(self):
        with tempfile.TemporaryDirectory() as directory:
            binary = Path(directory) / "fake-binary"
            marker = Path(directory) / "executed"
            binary.write_text(
                "#!/bin/sh\n"
                f"touch {marker}\n"
                "printf 'version 9.3.3\\n'\n"
            )
            binary.chmod(binary.stat().st_mode | stat.S_IXUSR)

            with self.assertRaises(certify.CertificationError):
                certify.verify_binary_and_version(
                    binary=binary,
                    expected_sha256="0" * 64,
                    version_args=["--version"],
                    expected_version="9.3.3",
                    timeout=2,
                    evidence_directory=Path(directory),
                    name="fake",
                )

            self.assertFalse(marker.exists())

    def test_nonzero_comparison_is_failure_even_with_plausible_stdout(self):
        with tempfile.TemporaryDirectory() as directory:
            binary = Path(directory) / "fake-target-determinator"
            binary.write_text(
                "#!/bin/sh\n"
                "printf '//cases:direct\\n'\n"
                "printf 'comparison failed\\n' >&2\n"
                "exit 7\n"
            )
            binary.chmod(binary.stat().st_mode | stat.S_IXUSR)
            result = certify.run_command(
                [binary],
                timeout=2,
                evidence_directory=Path(directory),
                name="fake-comparison",
            )

            with self.assertRaises(certify.CertificationError):
                certify.require_success(result, "Target Determinator comparison")

    def test_canonical_main_repository_labels_are_normalized(self):
        self.assertEqual(
            certify.parse_label_output("@@//cases:direct\n", {"//cases:direct"}),
            ["//cases:direct"],
        )

    def test_label_output_must_be_newline_delimited_and_in_scope(self):
        with self.assertRaises(certify.CertificationError):
            certify.parse_label_output(
                "//cases:direct\nnot a label\n", {"//cases:direct"}
            )

    def _expected_document(self):
        return certify._load_json(REPOSITORY / "testdata/discovery/expected.json")

    def test_expected_scope_labels_are_read_from_expected_json(self):
        document = self._expected_document()
        expected = certify._validate_expected(document)
        self.assertEqual(expected["scope_labels"], set(document["scope_labels"]))
        self.assertEqual(len(expected["scope_labels"]), 7)

    def test_expected_scope_labels_must_be_sorted_unique_and_complete(self):
        document = self._expected_document()
        scope = document["scope_labels"]
        bad_lists = {
            "unsorted": [scope[1], scope[0], *scope[2:]],
            "duplicated": [scope[0], scope[0], *scope[2:]],
            "missing an expected label": sorted(
                [label for label in scope if label != "//cases:direct"]
                + ["//cases:outside"]
            ),
            "missing the unrelated label": sorted(
                [label for label in scope if label != "//cases:unrelated"]
                + ["//cases:outside"]
            ),
        }
        for name, labels in bad_lists.items():
            with self.subTest(name=name):
                document["scope_labels"] = labels
                with self.assertRaises(certify.CertificationError):
                    certify._validate_expected(document)


if __name__ == "__main__":
    unittest.main()
