import json
import os
from pathlib import Path
import shlex
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).resolve().with_name("version.py")
MAIN = "refs/heads/main"
INITIAL_TAG = "refs/tags/brew-v0.1.0"
NEXT_TAG = "refs/tags/brew-v0.1.1"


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

    def git(self, *args, cwd=None, input=None):
        return subprocess.run(["git", *args], cwd=cwd or self.repo, env=self.env, text=True,
                              input=input, capture_output=True, check=True).stdout.strip()

    def remote_refs(self):
        return self.git("show-ref", cwd=self.remote)

    def remote_target(self, ref):
        return self.git("rev-parse", f"{ref}^{{}}", cwd=self.remote)

    def publish_package(self, ref, source, *, legacy=False, annotated=False):
        blob = self.git("hash-object", "-w", "--stdin", input=f"{source}\n", cwd=self.remote)
        entries = "" if legacy else self.git("ls-tree", source, cwd=self.remote) + "\n"
        tree = self.git("mktree", input=entries + f"100644 blob {blob}\tSOURCE\n", cwd=self.remote)
        parents = [] if legacy else ["-p", source]
        package = self.git("commit-tree", tree, *parents, "-m", "Package", cwd=self.remote)
        annotation = ["-a", "-m", "Release"] if annotated else []
        self.git("tag", *annotation, ref.removeprefix("refs/tags/"), package, cwd=self.remote)
        return package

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

    def test_free_version_ignores_legacy_and_unstable_tags_without_mutation(self):
        for tag in ("v0.1.0", "v2.0.0", "brew-v3.0.0-rc.1"):
            self.git("tag", tag, cwd=self.remote)
        refs = self.remote_refs()
        self.assert_tag(self.cli("prepare"), "v0.1.0")
        self.assertEqual(self.remote_refs(), refs)
        self.assertEqual(self.git("tag", "--list"), "")
        self.assertEqual(self.git("rev-parse", "HEAD"), self.initial)
        self.assertEqual(self.git("status", "--porcelain"), "")

    def test_dispatch_reads_annotated_root_package_in_shallow_checkout(self):
        self.publish_package(INITIAL_TAG, self.initial, legacy=True, annotated=True)
        refs = self.remote_refs()
        shallow = self.root / "shallow"
        self.git("clone", "--no-tags", "--depth=1", self.remote.as_uri(), str(shallow))
        self.assert_tag(self.cli("prepare", event="workflow_dispatch", cwd=shallow), "v0.1.0")
        self.assertEqual(self.git("tag", "--list", cwd=shallow), "")
        # A stale local tag must neither override the remote package nor be rewritten.
        self.git("tag", "brew-v0.1.0", self.initial, cwd=shallow)
        self.assert_tag(self.cli("prepare", event="workflow_dispatch", cwd=shallow), "v0.1.0")
        self.assertEqual(self.git("rev-parse", INITIAL_TAG, cwd=shallow), self.initial)
        self.assertEqual(self.remote_refs(), refs)

    def test_patch_bump_commits_only_manifests_and_preserves_package_tags(self):
        old_package = self.publish_package(INITIAL_TAG, self.initial, legacy=True)
        new_main = self.advance_main()
        shallow = self.root / "shallow"
        self.git("clone", "--depth=1", "--no-tags", self.remote.as_uri(), str(shallow))
        self.repo = shallow
        self.git("checkout", "--detach", new_main)
        self.git("config", "push.followTags", "true")
        self.git("tag", "-a", "unpublished", "-m", "Local only")
        (self.repo / "unrelated").touch()
        self.git("add", "unrelated")
        self.assert_tag(self.cli("prepare"), "v0.1.1")
        final_main = self.remote_target(MAIN)
        self.assertEqual(self.remote_target(INITIAL_TAG), old_package)
        self.assertEqual(self.git("tag", "--list", cwd=self.remote), "brew-v0.1.0")
        self.assertEqual(self.git("tag", "--list"), "unpublished")
        self.assertEqual(self.git("rev-parse", "HEAD"), final_main)
        self.assertEqual(self.git("rev-parse", "HEAD^"), new_main)
        self.assertEqual(self.git("show", "--format=", "--name-only", "HEAD").splitlines(),
                         [".version-bump.json", "VERSION"])
        self.assertEqual(self.git("log", "-1", "--format=%s"), "Поднял версию до 0.1.1 [skip ci]")
        self.assertEqual(self.git("status", "--porcelain"), "A  unrelated")
        self.assert_tag(self.cli("check"), "")
        self.assertEqual((self.repo / "VERSION").read_text(), "0.1.1\n")
        # Retry after the bump both before and after the package is published.
        self.assert_tag(self.cli("prepare", sha=final_main, event="workflow_dispatch"), "v0.1.1")
        self.publish_package(NEXT_TAG, final_main)
        refs = self.remote_refs()
        self.assert_tag(self.cli("prepare", sha=final_main, event="workflow_dispatch"), "v0.1.1")
        self.assertEqual(self.remote_refs(), refs)

    def test_stale_run_does_not_mutate(self):
        self.publish_package(INITIAL_TAG, self.initial)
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

    def test_missing_package_source_blocks_release(self):
        self.git("tag", "brew-v0.1.0", self.initial, cwd=self.remote)
        refs = self.remote_refs()
        self.assertEqual(self.cli("prepare").returncode, 1)
        self.assertEqual(self.remote_refs(), refs)
        self.assertEqual(self.git("rev-parse", "HEAD"), self.initial)

    def test_does_not_publish_lower_stable_version(self):
        self.publish_package("refs/tags/brew-v0.10.0", self.initial)
        refs = self.remote_refs()
        self.assertEqual(self.cli("prepare").returncode, 1)
        self.assertEqual(self.remote_refs(), refs)
        self.assertEqual(self.git("tag", "--list"), "")

    def test_concurrent_main_rewind_is_not_overwritten(self):
        package = self.publish_package(INITIAL_TAG, self.initial)
        head = self.advance_main()
        # Rewind main after the allocator's remote reads but before push negotiation.
        receiver = self.root / "receive-pack"
        receiver.write_text(f'#!/bin/sh\ngit --git-dir="$1" update-ref {MAIN} {self.initial} {head} || exit 1\n'
                            'exec git receive-pack "$1"\n', encoding="utf-8")
        receiver.chmod(0o755)
        self.git("config", "remote.origin.receivepack", shlex.quote(str(receiver)))
        self.assertEqual(self.cli("prepare").returncode, 1)
        self.assertEqual(self.remote_target(MAIN), self.initial)
        self.assertEqual(self.remote_target(INITIAL_TAG), package)
        self.assertEqual(self.git("tag", "--list", cwd=self.remote), "brew-v0.1.0")
