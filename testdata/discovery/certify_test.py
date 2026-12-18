#!/usr/bin/env python3
"""Focused tests for the discovery toolchain verifier."""

import stat
import sys
import tempfile
import unittest
from pathlib import Path


sys.path.insert(0, str(Path(__file__).parent))
import certify  # noqa: E402


class CertifyTest(unittest.TestCase):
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


if __name__ == "__main__":
    unittest.main()
