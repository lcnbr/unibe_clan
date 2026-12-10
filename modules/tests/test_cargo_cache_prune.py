#!/usr/bin/env python3
"""Synthetic safety tests only: never opens the real shared build cache."""
import errno
import fcntl
import importlib.util
import json
import os
from pathlib import Path
import pwd
import socket
import sys
import tempfile
import time
import unittest
from unittest import mock


SOURCE = sys.argv.pop(1) if len(sys.argv) > 1 and not sys.argv[1].startswith("-") else str(Path(__file__).parents[1] / "cargo-cache-prune.py")
SPEC = importlib.util.spec_from_file_location("cargo_cache_prune", SOURCE)
prune = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = prune
SPEC.loader.exec_module(prune)


class PruneTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix="cargo-prune-synthetic-")
        self.base = Path(self.tmp.name)
        self.cache = self.base / "cache"
        self.cache.mkdir()
        owner = pwd.getpwuid(os.getuid())
        self.account = prune.Account(owner.pw_name, owner.pw_uid, owner.pw_gid)
        self.parts = (self.account.name, "ab", "0123456789abcd", "debug")
        self.profile = self.cache.joinpath(*self.parts)
        self.profile.mkdir(parents=True)
        for cache in ("deps", ".fingerprint", "incremental"):
            (self.profile / cache).mkdir()
        (self.profile / ".cargo-build-lock").touch()
        # Future cutoff is solely a synthetic fixture trick: real ctime cannot
        # be backdated. The production CLI derives a strict now-minus-48h cutoff.
        self.cutoff = time.time_ns() + 2 * 10**9
        self.scope = prune.Scope(str(self.cache), verify_dataset=False)

    def tearDown(self):
        self.scope.close()
        self.tmp.cleanup()

    def artifact(self, name="libhello-0123456789abcdef.rlib", content=b"cache", folder="deps"):
        path = self.profile / folder / name
        path.write_bytes(content)
        os.utime(path, ns=(self.cutoff - 10**9, self.cutoff - 10**9))
        return path

    def report(self, apply=True):
        return prune.new_report(self.account, self.parts, apply)

    def run_profile(self, apply=True, activity=None):
        report = self.report(apply)
        with self.scope.open_relative(self.parts, self.account.uid) as fd:
            prune.prune_profile(self.scope, fd, self.account.uid, self.cutoff,
                                activity or prune.Activity(), apply, report)
        return report

    def fingerprint(self, name="hello-0123456789abcdef"):
        root = self.profile / ".fingerprint" / name
        root.mkdir()
        (root / "lib-hello").write_text("hash")
        (root / "lib-hello.json").write_text("{}")
        (root / "invoked.timestamp").touch()
        return root

    def session(self, name="s-abcd-abcd-abcd"):
        root = self.profile / "incremental" / "hello-abcd" / name
        root.mkdir(parents=True)
        for marker in prune.NATIVE_MARKERS:
            (root / marker).write_bytes(b"cache")
        (root / "abc.o").write_bytes(b"object")
        return root

    def test_hashed_old_dep_is_removed(self):
        artifact = self.artifact()
        report = self.run_profile()
        self.assertFalse(artifact.exists())
        self.assertEqual(report["removedFiles"], 1)

    def test_young_and_future_deps_are_preserved(self):
        old = self.artifact()
        young = self.artifact("libyoung-0123456789abcdef.rmeta")
        future = self.artifact("libfuture-0123456789abcdef.rlib")
        os.utime(young, ns=(self.cutoff + 1, self.cutoff + 1))
        os.utime(future, ns=(self.cutoff + 10**12, self.cutoff + 10**12))
        report = self.run_profile()
        self.assertFalse(old.exists())
        self.assertTrue(young.exists())
        self.assertTrue(future.exists())
        self.assertEqual(report["removedFiles"], 1)

    def test_exact_cutoff_is_eligible(self):
        artifact = self.artifact()
        os.utime(artifact, ns=(self.cutoff, self.cutoff))
        self.assertEqual(self.run_profile()["removedFiles"], 1)

    def test_every_native_lock_is_respected(self):
        artifact = self.artifact()
        for name in prune.LOCK_NAMES:
            (self.profile / name).touch()
        for name in prune.LOCK_NAMES:
            with self.subTest(lock=name):
                with open(self.profile / name, "rb") as holder:
                    fcntl.flock(holder, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    report = prune.process_profile(self.scope, self.account, self.parts, self.cutoff,
                                                   True, activity_reader=lambda **kwargs: prune.Activity())
                self.assertTrue(artifact.exists())
                self.assertEqual(report["reasons"]["active-cargo-lock"], 1)

    def test_dry_run_does_not_remove_or_create(self):
        artifact = self.artifact()
        before = sorted(path.relative_to(self.cache) for path in self.cache.rglob("*"))
        report = prune.process_profile(self.scope, self.account, self.parts, self.cutoff,
                                       False, activity_reader=lambda **kwargs: prune.Activity())
        self.assertTrue(artifact.exists())
        self.assertEqual(report["eligibleFiles"], 1)
        self.assertEqual(report["removedFiles"], 0)
        self.assertEqual(report["wouldCreateLocks"], 2)
        self.assertEqual(before, sorted(path.relative_to(self.cache) for path in self.cache.rglob("*")))

    def test_sources_results_and_unknowns_are_preserved(self):
        names = ("Cargo.toml", "Cargo.lock", "notes.rs", "data.parquet", "results.bin", "README.md", "libhello-0123456789abcdef.rs")
        paths = [self.artifact(name) for name in names]
        report = self.run_profile()
        self.assertTrue(all(path.exists() for path in paths))
        self.assertEqual(report["removedFiles"], 0)

    def test_symlink_artifact_is_preserved_and_target_untouched(self):
        outside = self.base / "outside"
        outside.write_bytes(b"valuable")
        link = self.profile / "deps" / "libhello-0123456789abcdef.rlib"
        link.symlink_to(outside)
        report = self.run_profile()
        self.assertTrue(link.is_symlink())
        self.assertEqual(outside.read_bytes(), b"valuable")
        self.assertEqual(report["removedFiles"], 0)

    def test_symlink_prefix_refused(self):
        actual = self.cache / self.account.name
        moved = self.base / "moved"
        actual.rename(moved)
        actual.symlink_to(moved, target_is_directory=True)
        with self.assertRaises((OSError, prune.Refuse)):
            with self.scope.open_relative(self.parts, self.account.uid):
                pass

    def test_symlink_root_refused(self):
        link = self.base / "linked-cache"
        link.symlink_to(self.cache, target_is_directory=True)
        with self.assertRaises(OSError):
            prune.Scope(str(link), verify_dataset=False)

    def test_same_device_bind_mount_identity_is_refused(self):
        def changed_mount(fd):
            path = os.readlink("/proc/self/fd/" + str(fd))
            return prune.mount_id(fd) + int(path.endswith("/deps"))
        scope = prune.Scope(str(self.cache), verify_dataset=False, mount_reader=changed_mount)
        try:
            with scope.open_relative(self.parts, self.account.uid) as fd:
                with self.assertRaises(prune.Refuse):
                    scope.open_child(fd, "deps", self.account.uid)
        finally:
            scope.close()

    def test_different_device_entry_refused(self):
        artifact = self.artifact()
        self.scope.device += 1
        with self.assertRaises(prune.Refuse):
            self.run_profile()
        self.assertTrue(artifact.exists())

    def test_foreign_owner_refused(self):
        artifact = self.artifact()
        with self.scope.open_relative(self.parts, self.account.uid) as fd:
            cache_fd = self.scope.open_child(fd, "deps", self.account.uid)
            try:
                with self.assertRaises(prune.Refuse):
                    prune.entry_info(self.scope, cache_fd, artifact.name, self.account.uid + 1,
                                     self.cutoff, prune.Activity(), str(artifact))
            finally:
                os.close(cache_fd)

    def test_old_hardlink_with_recent_ctime_is_eligible(self):
        artifact = self.artifact()
        old = time.time_ns() - 49 * 3600 * 10**9
        os.utime(artifact, ns=(old, old))
        other = self.base / "other-hardlink"
        os.link(artifact, other)
        other.unlink()  # changes inode ctime, never its data mtime
        self.cutoff = time.time_ns() - 48 * 3600 * 10**9
        self.assertGreater(artifact.stat().st_ctime_ns, self.cutoff)
        self.assertEqual(self.run_profile()["removedFiles"], 1)

    def test_active_inode_outside_cache_prevents_unlink(self):
        artifact = self.artifact()
        outside = self.base / "running-final-binary"
        os.link(artifact, outside)
        active = prune.Activity({prune.identity(outside.stat())})
        report = self.run_profile(activity=active)
        self.assertTrue(artifact.exists())
        self.assertEqual(report["removedFiles"], 0)
        self.assertEqual(report["reasons"]["active-process-reference"], 1)

    def test_active_profile_cwd_skips_whole_profile(self):
        artifact = self.artifact()
        with self.assertRaises(prune.Refuse):
            self.run_profile(activity=prune.Activity(paths={str(self.profile / "deps")}))
        self.assertTrue(artifact.exists())

    def test_final_target_and_build_output_are_untouched(self):
        target = self.base / "project" / "target" / "release"
        target.mkdir(parents=True)
        binary = target / "important-program"
        binary.write_bytes(b"executable")
        build = self.profile / "build" / "native-0123456789abcdef" / "out"
        build.mkdir(parents=True)
        source = build / "generated.rs"
        source.write_text("fn main() {}")
        self.run_profile()
        self.assertTrue(binary.exists())
        self.assertTrue(source.exists())

    def test_fingerprint_native_unit_removed_roots_kept(self):
        unit = self.fingerprint()
        roots = [self.profile, self.profile / ".fingerprint", self.profile / "deps"]
        before = [prune.identity(path.stat()) for path in roots]
        report = self.run_profile()
        self.assertFalse(unit.exists())
        self.assertEqual(report["removedFiles"], 3)
        self.assertEqual(before, [prune.identity(path.stat()) for path in roots])

    def test_fingerprint_source_marker_preserves_whole_unit(self):
        unit = self.fingerprint()
        (unit / "Cargo.toml").write_text("source")
        self.assertEqual(self.run_profile()["removedFiles"], 0)
        self.assertEqual(len(list(unit.iterdir())), 4)

    def test_fingerprint_unknown_result_preserves_whole_unit(self):
        unit = self.fingerprint()
        (unit / "result.json").write_text("scientific result")
        self.assertEqual(self.run_profile()["removedFiles"], 0)
        self.assertTrue((unit / "lib-hello").exists())

    def test_fingerprint_prefixed_source_and_result_are_preserved(self):
        unit = self.fingerprint()
        (unit / "lib-research.rs").write_text("source")
        (unit / "output-results.csv").write_text("research")
        self.assertEqual(self.run_profile()["removedFiles"], 0)
        self.assertTrue((unit / "lib-research.rs").exists())
        self.assertTrue((unit / "output-results.csv").exists())

    def test_finalized_incremental_session_removed_crate_and_locks_kept(self):
        unit = self.session()
        lock = unit.parent / "s-abcd-abcd.lock"
        lock.touch()
        before = prune.identity(unit.parent.stat())
        report = self.run_profile()
        self.assertFalse(unit.exists())
        self.assertTrue(lock.exists())
        self.assertEqual(before, prune.identity(unit.parent.stat()))
        self.assertEqual(report["removedFiles"], 4)

    def test_working_incremental_session_preserved(self):
        unit = self.session("s-abcd-abcd-working")
        self.assertEqual(self.run_profile()["removedFiles"], 0)
        self.assertTrue(unit.exists())

    def test_missing_incremental_marker_preserves_session(self):
        unit = self.session()
        (unit / "query-cache.bin").unlink()
        self.assertEqual(self.run_profile()["removedFiles"], 0)
        self.assertTrue(unit.exists())

    def test_young_file_prevents_whole_incremental_session(self):
        unit = self.session()
        os.utime(unit / "abc.o", ns=(self.cutoff + 1, self.cutoff + 1))
        self.assertEqual(self.run_profile()["removedFiles"], 0)
        self.assertEqual(len(list(unit.iterdir())), 4)

    def test_held_cargo_lock_skips_without_removal(self):
        artifact = self.artifact()
        with open(self.profile / ".cargo-build-lock", "rb") as holder:
            fcntl.flock(holder, fcntl.LOCK_EX | fcntl.LOCK_NB)
            report = prune.process_profile(self.scope, self.account, self.parts, self.cutoff,
                                           True, activity_reader=lambda **kwargs: prune.Activity())
        self.assertTrue(artifact.exists())
        self.assertEqual(report["reasons"]["active-cargo-lock"], 1)

    def test_profile_worker_preserves_existing_lock_and_adds_compatibility_locks(self):
        artifact = self.artifact()
        existing = self.profile / ".cargo-build-lock"
        before = prune.identity(existing.stat())
        report = prune.process_profile(self.scope, self.account, self.parts, self.cutoff,
                                       True, activity_reader=lambda **kwargs: prune.Activity())
        self.assertFalse(artifact.exists())
        self.assertEqual(report["state"], "cleaned")
        self.assertEqual(report["createdLocks"], 2)
        self.assertEqual(before, prune.identity(existing.stat()))
        self.assertTrue(all((self.profile / name).is_file() for name in prune.LOCK_NAMES))

    def test_hardlinked_lock_refused(self):
        path = self.profile / ".cargo-build-lock"
        os.link(path, self.base / "lock-hardlink")
        report = self.report()
        with self.scope.open_relative(self.parts, self.account.uid) as fd:
            with self.assertRaises(prune.Refuse):
                with prune.locked_profile(self.scope, fd, self.account.uid, False, report):
                    pass

    def test_symlink_lock_refused_without_touching_target(self):
        path = self.profile / ".cargo-build-lock"
        path.unlink()
        outside = self.base / "lock-target"
        outside.write_text("safe")
        path.symlink_to(outside)
        report = self.report()
        with self.scope.open_relative(self.parts, self.account.uid) as fd:
            with self.assertRaises((prune.Refuse, OSError)):
                with prune.locked_profile(self.scope, fd, self.account.uid, True, report):
                    pass
        self.assertEqual(outside.read_text(), "safe")

    def test_fifo_lock_does_not_block(self):
        path = self.profile / ".cargo-build-lock"
        path.unlink()
        os.mkfifo(path)
        report = self.report()
        with self.scope.open_relative(self.parts, self.account.uid) as fd:
            with self.assertRaises(prune.Refuse):
                with prune.locked_profile(self.scope, fd, self.account.uid, True, report):
                    pass

    def test_process_scan_failure_prevents_removal(self):
        artifact = self.artifact()
        def unavailable(**kwargs):
            raise prune.Refuse("process-inspection-unavailable")
        report = prune.process_profile(self.scope, self.account, self.parts, self.cutoff,
                                       True, activity_reader=unavailable)
        self.assertTrue(artifact.exists())
        self.assertEqual(report["removedFiles"], 0)
        self.assertEqual(report["reasons"]["process-inspection-unavailable"], 1)

    def test_nothing_eligible_skips_process_scan(self):
        young = self.artifact()
        os.utime(young, ns=(self.cutoff + 1, self.cutoff + 1))
        def must_not_scan(**kwargs):
            raise AssertionError("process scan requested for a profile with nothing eligible")
        report = prune.process_profile(self.scope, self.account, self.parts, self.cutoff,
                                       True, activity_reader=must_not_scan)
        self.assertTrue(young.exists())
        self.assertEqual(report["state"], "cleaned")
        self.assertTrue(report["activityScanSkipped"])
        self.assertEqual(report["reasons"]["recent-entry"], 1)
        self.assertEqual(report["reasons"]["worker-failed"], 0)

    def test_eligible_profile_still_scans_and_honours_activity(self):
        artifact = self.artifact()
        calls = []
        def busy(**kwargs):
            calls.append(kwargs)
            return prune.Activity({prune.identity(artifact.stat())})
        report = prune.process_profile(self.scope, self.account, self.parts, self.cutoff,
                                       True, activity_reader=busy)
        self.assertEqual(len(calls), 1)
        self.assertTrue(artifact.exists())
        self.assertEqual(report["removedFiles"], 0)
        self.assertNotIn("activityScanSkipped", report)
        self.assertEqual(report["reasons"]["active-process-reference"], 1)

    def test_abnormal_worker_exit_is_reported_partial_unknown(self):
        artifact = self.artifact()
        with mock.patch.object(prune, "prune_profile", side_effect=lambda *args, **kwargs: os._exit(9)):
            report = prune.process_profile(self.scope, self.account, self.parts, self.cutoff,
                                           True, activity_reader=lambda **kwargs: prune.Activity())
        self.assertEqual(report["state"], "partial-unknown")
        self.assertEqual(report["reasons"]["worker-failed"], 1)
        self.assertTrue(artifact.exists())

    def test_profile_discovery_and_cross_target(self):
        nested = self.cache.joinpath(*self.parts[:-1], "x86_64-unknown-linux-gnu", "release")
        nested.mkdir(parents=True)
        for name in ("deps", ".fingerprint"):
            (nested / name).mkdir()
        (nested / ".cargo-lock").touch()
        reasons = prune.Counter()
        found = list(prune.profiles(self.scope, self.account, reasons))
        self.assertEqual(set(found), {self.parts, self.parts[:-1] + ("x86_64-unknown-linux-gnu", "release")})

    def test_unrecognized_hash_and_account_entry_are_not_pruned(self):
        invalid = self.cache / self.account.name / "not-a-hash"
        invalid.mkdir()
        self.artifact("notes.txt", folder="deps")
        reasons = prune.Counter()
        self.assertEqual(list(prune.profiles(self.scope, self.account, reasons)), [self.parts])
        self.assertEqual(reasons["unrecognized-account-entry"], 1)

    def test_repeated_cleanup_preserves_roots_and_has_no_other_effect(self):
        self.artifact()
        self.fingerprint()
        self.session()
        first = self.run_profile()
        after = sorted(path.relative_to(self.cache) for path in self.cache.rglob("*"))
        second = self.run_profile()
        self.assertGreater(first["removedFiles"], 0)
        self.assertEqual(second["removedFiles"], 0)
        self.assertEqual(after, sorted(path.relative_to(self.cache) for path in self.cache.rglob("*")))

    def test_empty_account_cache_is_safe(self):
        other = prune.Account("does-not-exist", self.account.uid, self.account.gid)
        reasons = prune.Counter()
        self.assertEqual(list(prune.profiles(self.scope, other, reasons)), [])
        self.assertEqual(reasons["account-cache-absent"], 1)

    def test_real_mount_guard_rejects_synthetic_cache(self):
        with self.assertRaises(prune.Refuse):
            prune.Scope(str(self.cache), verify_dataset=True)

    def test_report_cannot_write_arbitrary_path(self):
        path = self.base / "not-a-system-report"
        with self.assertRaises(prune.Refuse):
            prune.write_report(str(path), {})
        self.assertFalse(path.exists())


class ProcessTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix="cargo-prune-proc-")
        self.base = Path(self.tmp.name)
        self.proc = self.base / "proc"
        self.pid = self.proc / "123"
        (self.pid / "fd").mkdir(parents=True)
        self.cache = self.base / "cache"
        self.cache.mkdir()
        self.running = self.base / "running-outside-cache"
        self.running.write_bytes(b"exe")
        (self.pid / "exe").symlink_to(self.running)
        (self.pid / "cwd").symlink_to(self.base)
        (self.pid / "maps").write_text("")

    def tearDown(self):
        self.tmp.cleanup()

    def scan(self):
        return prune.process_activity(str(self.proc), cache_root=str(self.cache))

    def test_executable_inode_collected_even_outside_cache(self):
        self.assertIn(prune.identity(self.running.stat()), self.scan().inodes)

    def test_open_fd_inode_collected(self):
        target = self.cache / "open-artifact"
        target.write_bytes(b"open")
        (self.pid / "fd" / "0").symlink_to(target)
        activity = self.scan()
        self.assertIn(prune.identity(target.stat()), activity.inodes)
        self.assertIn(str(target), activity.paths)

    def test_mapped_hardlink_inode_collected_outside_cache(self):
        info = self.running.stat()
        dev = format(os.major(info.st_dev), "x") + ":" + format(os.minor(info.st_dev), "x")
        (self.pid / "maps").write_text(f"1000-2000 r-xp 00000000 {dev} {info.st_ino} {self.running}\n")
        activity = self.scan()
        self.assertIn(prune.identity(info), activity.inodes)

    def test_vanished_descriptor_allowed(self):
        (self.pid / "fd" / "1").symlink_to(self.base / "gone")
        self.assertIn(prune.identity(self.running.stat()), self.scan().inodes)

    def test_ignored_coordinator_and_worker_not_self_blocking(self):
        activity = prune.process_activity(str(self.proc), ignored=(123,), cache_root=str(self.cache))
        self.assertEqual(activity.inodes, set())

    def test_inaccessible_maps_fails_closed(self):
        original = open
        def guarded(path, *args, **kwargs):
            if str(path) == str(self.pid / "maps"):
                raise PermissionError(errno.EACCES, "denied")
            return original(path, *args, **kwargs)
        with mock.patch("builtins.open", side_effect=guarded):
            with self.assertRaises(prune.Refuse):
                self.scan()

    def test_malformed_maps_fails_closed(self):
        (self.pid / "maps").write_text("not maps\n")
        with self.assertRaises(prune.Refuse):
            self.scan()

    def test_activity_roundtrip_preserves_inode_and_path(self):
        original = prune.Activity({(123, 456)}, {"/cache/file"})
        decoded = prune.Activity.decode(json.loads(json.dumps(original.encode())))
        self.assertEqual(original, decoded)


if __name__ == "__main__":
    unittest.main()
