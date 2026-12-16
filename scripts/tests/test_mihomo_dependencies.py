#!/usr/bin/env python3
"""Static checks for the locked Mihomo source and dependency patch."""

import hashlib
from pathlib import Path
import re
import unittest


ROOT = Path(__file__).resolve().parents[2]
UPSTREAM = ROOT / "deploy" / "shadowsocks" / "upstream"


def read(path):
    return Path(path).read_text(encoding="utf-8")


def lock_values(path):
    values = {}
    for line in read(path).splitlines():
        if not line or line.startswith("#"):
            continue
        key, value = line.split("=", 1)
        values[key] = value
    return values


class MihomoDependencyTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.lock = lock_values(UPSTREAM / "source.lock.env")
        cls.patch_path = UPSTREAM / "mihomo-v1.19.32-dependencies.patch"
        cls.patch = read(cls.patch_path)
        cls.build_script = read(UPSTREAM / "build.sh")

    def test_patch_digest_matches_source_lock(self):
        digest = hashlib.sha256(self.patch_path.read_bytes()).hexdigest()
        self.assertEqual(self.lock["MIHOMO_PATCH_SHA256"], digest)

    def test_go_net_floor_is_locked_in_module_patch(self):
        go_mod_patch = self.patch.split("diff --git a/go.sum", 1)[0]
        self.assertRegex(go_mod_patch, r"(?m)^\+\s*golang\.org/x/net v0\.64\.0$")
        self.assertNotRegex(go_mod_patch, r"(?m)^\+\s*golang\.org/x/net v0\.62\.0$")
        self.assertIn("golang.org/x/net v0.64.0 h1:", self.patch)

    def test_build_script_uses_locked_source_and_patch(self):
        for lock_key in ("MIHOMO_COMMIT", "MIHOMO_SOURCE_SHA256", "MIHOMO_PATCH_SHA256"):
            self.assertIn(f"${lock_key}", self.build_script)
        self.assertIn("constant.Version=$MIHOMO_VERSION-gateway.6", self.build_script)
        self.assertIn("go build -mod=readonly", self.build_script)


if __name__ == "__main__":
    unittest.main()
