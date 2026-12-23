# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
"""Offline checks for the combined collector/chart installation instructions."""
import hashlib
from pathlib import Path
import re
import subprocess
import unittest

ROOT = Path(__file__).resolve().parents[1]


class InstallPairDocsTests(unittest.TestCase):
    def test_release_notes_match_published_bytes(self):
        notes = (ROOT / "docs/releases/v0.6.2.md").read_bytes()
        self.assertEqual(hashlib.sha256(notes).hexdigest(),
                         "894ff25de8af5fa82cb6fa69004436be7dad711fc3d3282ff4edff4790aea579")

    def test_readme_pair(self):
        source = (ROOT / "README.md").read_text()
        self.assertIn("| Collector image | `v0.10.1` |", source)
        self.assertIn("| Helm chart | `0.10.0` |", source)
        self.assertIn("| Artifact | Released version | Reference |", source)
        self.assertNotIn("not yet published", source)
        self.assertIn("source-built README demo", source)

    def test_standalone_connector_pin(self):
        source = (ROOT / "connector/genaisketchconnector/README.md").read_text()
        self.assertIn("gomod: github.com/llm-measurement/otelcol-genai-sketches/connector/genaisketchconnector v0.6.2", source)
        self.assertIn("../../docs/UPGRADING.md#sketchkit-030-in-this-source-candidate", source)

    def test_api_verification_requires_signed_in_cli(self):
        source = (ROOT / "docs/DEPLOYMENT.md").read_text()
        self.assertIn("signed in for OCI provenance API checks", source)

    def test_artifacts_use_their_separate_release_identities(self):
        source = (ROOT / "docs/DEPLOYMENT.md").read_text()
        self.assertIn("\nRELEASE=v0.10.1\n", source)
        self.assertIn("\nCHART_RELEASE=chart-v0.10.0\nCHART_VERSION=0.10.0\n", source)
        self.assertIn("Chart 0.10.0 pins collector v0.10.1", source)
        self.assertIn("`release.yml` at `refs/tags/v0.10.1`", source)
        self.assertIn("`chart-release.yml` at `refs/tags/chart-v0.10.0`", source)
        self.assertIn("test \"$IMAGE_REF\" = 'ghcr.io/llm-measurement/otelcol-genai-sketches@sha256:96f36843efd8705f336b1e7e96f72148cf186910a5f414628adec98d72e69571'", source)
        for workflow, variable in (("release", "RELEASE"), ("chart-release", "CHART_RELEASE")):
            identity = f".github/workflows/{workflow}.yml@refs/tags/${{{variable}}}"
            self.assertEqual(source.count(identity), 2)
        self.assertIn('--source-ref "refs/tags/${CHART_RELEASE}" --deny-self-hosted-runners', source)
        self.assertNotIn(".github/workflows/release.yml@refs/tags/${CHART_RELEASE}", source)

    def test_deployment_prose_matches_released_runtime(self):
        readme = (ROOT / "README.md").read_text()
        released_versions = re.findall(r"\| Collector image \| `v([0-9]+\.[0-9]+\.[0-9]+)` \|", readme)
        self.assertEqual(len(released_versions), 1)
        source = (ROOT / "docs/DEPLOYMENT.md").read_text()
        self.assertEqual(re.findall(r"^Collector appVersion is ([0-9]+\.[0-9]+\.[0-9]+)\.", source, re.M),
                         released_versions)

    def test_metadata_is_authenticated_before_checksums(self):
        source = (ROOT / "docs/DEPLOYMENT.md").read_text()
        self.assertIn("for subject in SHA256SUMS sbom-index.json openvex.json; do", source)
        self.assertIn("--bundle release-assets/provenance.jsonl", source)
        self.assertIn('--source-ref "refs/tags/${RELEASE}" --deny-self-hosted-runners', source)
        self.assertLess(source.index('gh attestation verify "release-assets/$subject"'),
                        source.index("shasum -a 256 -c SHA256SUMS"))

    def test_summary_guide_pins_source_chart_and_verified_image(self):
        source = (ROOT / "docs/SUMMARY_EXPORT_HELM.md").read_text()
        install, validation = source.split("## Validation", 1)
        self.assertIn("--branch chart-v0.10.0", install)
        self.assertEqual(install.count("--version 0.10.0"), 2)
        self.assertIn("private random hashing key of at least 32 bytes", install)
        self.assertIn("networkPolicy.metricsFrom", install)
        self.assertEqual(install.count('--set-string image.digest="${DIGEST:?'), 2)
        self.assertIn("**32 one-minute windows**", install)
        self.assertIn("**26 complete windows**", install)
        self.assertIn("collector v0.3.2 and fleetdiff v0.5.0", validation)
        self.assertNotIn("collector v0.6.2", validation)

    def test_install_shell_blocks_parse_without_execution(self):
        for name in ("DEPLOYMENT.md", "SUMMARY_EXPORT_HELM.md"):
            source = (ROOT / "docs" / name).read_text()
            for index, command in enumerate(re.findall(r"```(?:bash|sh)\n(.*?)\n```", source, re.S)):
                with self.subTest(document=name, block=index):
                    result = subprocess.run(["bash", "-n"], input=command,
                                            text=True, capture_output=True)
                    self.assertEqual(result.returncode, 0, result.stderr)


if __name__ == "__main__":
    unittest.main()
