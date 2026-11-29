import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().with_name("version.py")
MAIN = "refs/heads/main"
INITIAL_TAG = "refs/tags/v0.1.0"
NEXT_TAG = "refs/tags/v0.1.1"


class VersionTest(unittest.TestCase):
    def setUp(self):
        temp = self.enterContext(tempfile.TemporaryDirectory())
        self.root = Path(temp)
        self.repo = self.root / "checkout"
        self.remote = self.root / "remote.git"
        self.repo.mkdir()
        self.env = dict(os.environ, GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull,
                        GIT_AUTHOR_NAME="Test", GIT_AUTHOR_EMAIL="test@example.com",
                        GIT_COMMITTER_NAME="Test", GIT_COMMITTER_EMAIL="test@example.com")
        self.git("init", "--initial-branch=main")
        self.git("init", "--bare", "--initial-branch=main", str(self.remote))
        self.git("remote", "add", "origin", self.remote.as_uri())
        self.version("0.1.0")
        self.git("add", "VERSION", ".version-bump.json")
        self.git("commit", "-m", "Initial version")
        self.initial = self.git("rev-parse", "HEAD")
        self.git("push", "origin", "main")

    def git(self, *args, cwd=None):
        return subprocess.run(["git", *args], cwd=cwd or self.repo, env=self.env, text=True,
                              capture_output=True, check=True).stdout.strip()

    def remote_refs(self):
        return self.git("show-ref", cwd=self.remote)

    def remote_target(self, ref):
        return self.git("rev-parse", f"{ref}^{{}}", cwd=self.remote)

    def version(self, value, configured=None):
        (self.repo / "VERSION").write_text(f"{value}\n", encoding="utf-8")
        config = {"version": configured or value, "files": [{"path": "VERSION", "format": "text"}]}
        (self.repo / ".version-bump.json").write_text(json.dumps(config) + "\n", encoding="utf-8")

    def cli(self, action, *, event="push", ref=MAIN, sha=None, cwd=None):
        cwd = cwd or self.repo
        env = dict(self.env, GITHUB_EVENT_NAME=event, GITHUB_REF=ref,
                   GITHUB_SHA=sha or self.git("rev-parse", "HEAD", cwd=cwd))
        return subprocess.run([sys.executable, "-B", str(SCRIPT), action], cwd=cwd, env=env,
                              text=True, capture_output=True)

    def assert_tag(self, result, tag):
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, tag + "\n" if tag else "")

    def advance_main(self):
        self.git("commit", "--allow-empty", "-m", "New main change")
        self.git("push", "origin", "main")
        return self.git("rev-parse", "HEAD")

    def test_check_rejects_mismatch_and_invalid_semver(self):
        self.assert_tag(self.cli("check"), "")
        for value, configured in [("0.1.0", "0.1.1"), ("00.1.0", "00.1.0"), ("1.0", "1.0")]:
            with self.subTest(value=value, configured=configured):
                self.version(value, configured)
                self.assertEqual(self.cli("check").returncode, 1)

    def test_initial_tag_on_verified_head(self):
        self.assert_tag(self.cli("prepare"), "v0.1.0")
        self.assertEqual(self.remote_target(INITIAL_TAG), self.initial)
        self.assertEqual(self.remote_target(MAIN), self.initial)
        self.assertEqual(self.git("rev-parse", INITIAL_TAG), self.initial)
        self.assertEqual(self.git("status", "--porcelain"), "")

    def test_dispatch_recovers_annotated_tag_from_shallow_checkout(self):
        self.git("tag", "-a", "v0.1.0", "-m", "Release")
        self.git("push", "origin", INITIAL_TAG)
        refs = self.remote_refs()
        shallow = self.root / "shallow"
        self.git("clone", "--no-tags", "--depth=1", self.remote.as_uri(), str(shallow))
        self.assertEqual(self.git("tag", "--list", cwd=shallow), "")
        self.assert_tag(self.cli("prepare", event="workflow_dispatch", cwd=shallow), "v0.1.0")
        self.assertEqual(self.git("rev-parse", f"{INITIAL_TAG}^{{}}", cwd=shallow), self.initial)
        self.assertEqual(self.remote_refs(), refs)

    def test_patch_bump_commits_only_manifests_and_preserves_old_tag(self):
        self.assert_tag(self.cli("prepare"), "v0.1.0")
        new_main = self.advance_main()
        # Model the release checkout and the subsequent recovery on the bump commit.
        self.git("checkout", "--detach", new_main)
        (self.repo / "unrelated").touch()
        self.git("add", "unrelated")
        self.assert_tag(self.cli("prepare"), "v0.1.1")
        final_main = self.remote_target(MAIN)
        self.assertEqual(self.remote_target(INITIAL_TAG), self.initial)
        self.assertEqual(self.remote_target(NEXT_TAG), final_main)
        self.assertEqual(self.git("rev-parse", "HEAD^"), new_main)
        self.assertEqual(self.git("show", "--format=", "--name-only", "HEAD").splitlines(),
                         [".version-bump.json", "VERSION"])
        self.assertEqual(self.git("log", "-1", "--format=%s"), "Поднял версию до 0.1.1 [skip ci]")
        self.assertEqual(self.git("status", "--porcelain"), "A  unrelated")
        self.assert_tag(self.cli("check"), "")
        self.assert_tag(self.cli("prepare", sha=final_main, event="workflow_dispatch"), "v0.1.1")

    def test_stale_run_does_not_mutate(self):
        self.assert_tag(self.cli("prepare"), "v0.1.0")
        formerly_current = self.advance_main()
        self.advance_main()
        self.git("checkout", "--detach", formerly_current)
        refs = self.remote_refs()
        self.assert_tag(self.cli("prepare"), "")
        self.assertEqual(self.remote_refs(), refs)
        self.assertEqual(self.git("rev-parse", "HEAD"), formerly_current)
        self.assertEqual(self.git("status", "--porcelain"), "")

    def test_rejects_unverified_head_and_other_events_are_noops(self):
        current = self.advance_main()
        refs = self.remote_refs()
        self.assertEqual(self.cli("prepare", sha=self.initial).returncode, 1)
        self.assert_tag(self.cli("prepare", event="pull_request"), "")
        self.assert_tag(self.cli("prepare", ref=INITIAL_TAG), "")
        self.assertEqual(self.remote_refs(), refs)
        self.assertEqual(self.git("rev-parse", "HEAD"), current)

    def test_does_not_move_local_conflicting_tag(self):
        self.git("tag", "v0.1.0")
        self.advance_main()
        refs = self.remote_refs()
        self.assertEqual(self.cli("prepare").returncode, 1)
        self.assertEqual(self.remote_refs(), refs)
        self.assertEqual(self.git("rev-parse", INITIAL_TAG), self.initial)

    def test_does_not_publish_lower_stable_tag(self):
        self.git("tag", "v0.10.0")
        self.git("push", "origin", "refs/tags/v0.10.0")
        refs = self.remote_refs()
        self.assertEqual(self.cli("prepare").returncode, 1)
        self.assertEqual(self.remote_refs(), refs)
        self.assertEqual(self.git("tag", "--list"), "v0.10.0")

    def test_rejected_tag_does_not_push_bump_commit(self):
        self.assert_tag(self.cli("prepare"), "v0.1.0")
        self.advance_main()
        hook = self.remote / "hooks" / "update"
        hook.write_text('#!/bin/sh\n[ "$1" != refs/tags/v0.1.1 ]\n', encoding="utf-8")
        hook.chmod(0o755)
        refs = self.remote_refs()
        self.assertEqual(self.cli("prepare").returncode, 1)
        self.assertEqual(self.remote_refs(), refs)
        self.assertEqual(self.git("tag", "--list"), "v0.1.0")
