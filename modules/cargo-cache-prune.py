#!/usr/bin/env python3
"""Conservative, lock-aware pruning of itphlies' disposable Cargo intermediates.

The privileged coordinator only reads metadata and /proc. All cache mutations
are performed by a forked process after dropping supplementary groups and UID.
Source checkouts and final target directories are never enumerated or modified.
"""

import argparse
from collections import Counter
from contextlib import contextmanager
from dataclasses import dataclass, field
import errno
import fcntl
import json
import os
import pwd
import re
import socket
import stat
import sys
import time


CACHE_ROOT = "/common/build-cache"
DATASET = "zroot/local/common/build-cache"
MIN_AGE_HOURS = 24
DIR_FLAGS = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC
LOCK_NAMES = (".cargo-build-lock", ".cargo-lock", ".cargo-artifact-lock")
HASHED = re.compile(r"[A-Za-z0-9_.+~-]+-[0-9a-f]{16}")
DEPS = re.compile(r"[A-Za-z0-9_.+~-]+-[0-9a-f]{16}(?:\.(?:rlib|rmeta|so|a|o|d|dwo|dwp|bc|ll|wasm|pdb|dll|lib|exe))?")
CRATE = re.compile(r"[A-Za-z0-9_]+-[a-z0-9]+")
SESSION = re.compile(r"s-[a-z0-9]+-[a-z0-9]+-(?!working$)[a-z0-9]+")
NATIVE_MARKERS = ("dep-graph.bin", "query-cache.bin", "work-products.bin")
FINGERPRINT = re.compile(r"(?:dep-|lib-|bin-|test-|example-|integration-test-|run-build-script-|build-script-|output-)[A-Za-z0-9_+~-]+(?:\.json)?|invoked\.timestamp")
INCREMENTAL = re.compile(r"[A-Za-z0-9_.-]+\.(?:o|rmeta|bc)|dep-graph\.bin|query-cache\.bin|work-products\.bin|thin-lto-past-keys\.bin")
VCS = frozenset((".git", ".jj", ".hg", ".svn", "Cargo.toml", "Cargo.lock"))
GONE = (errno.ENOENT, errno.ESRCH)


class Refuse(Exception):
    """An expected safety refusal, never a reason to force cleanup."""


def identity(info):
    return info.st_dev, info.st_ino


def beneath(path, root):
    return path == root or path.startswith(root + "/")


def mount_id(fd):
    """Linux mount identity also detects bind mounts on the same filesystem."""
    with open("/proc/self/fdinfo/" + str(fd), encoding="ascii") as stream:
        for line in stream:
            if line.startswith("mnt_id:"):
                return int(line.split()[1])
    raise Refuse("mount-identity-unavailable")


def unescape_mount(value):
    return re.sub(r"\\([0-7]{3})", lambda match: chr(int(match[1], 8)), value)


def require_dataset(fd, root=CACHE_ROOT):
    expected_id = mount_id(fd)
    with open("/proc/self/mountinfo", encoding="utf-8") as stream:
        for line in stream:
            before, after = line.rstrip("\n").split(" - ", 1)
            fields, filesystem = before.split(), after.split()
            if int(fields[0]) == expected_id:
                if (unescape_mount(fields[4]) != root or filesystem[0] != "zfs"
                        or unescape_mount(filesystem[1]) != DATASET):
                    raise Refuse("cache-is-not-the-dedicated-zfs-dataset")
                return
    raise Refuse("cache-mount-not-found")


@dataclass(frozen=True)
class Account:
    name: str
    uid: int
    gid: int


@dataclass
class Activity:
    inodes: set = field(default_factory=set)
    paths: set = field(default_factory=set)

    def busy(self, info, path):
        return identity(info) in self.inodes or any(beneath(item, path) for item in self.paths)

    def encode(self):
        return {"inodes": list(self.inodes), "paths": list(self.paths)}

    @classmethod
    def decode(cls, value):
        return cls({tuple(item) for item in value["inodes"]}, set(value["paths"]))


def process_activity(proc="/proc", ignored=(), cache_root=CACHE_ROOT):
    """Root-only global scan: include hardlinks OUTSIDE the cache by inode.

    Do not read environment, command lines, or file contents. Disappearing PIDs
    and descriptors are normal; permission failures invalidate the whole scan.
    """
    activity = Activity()
    ignored = {str(pid) for pid in ignored}
    for pid in os.listdir(proc):
        if not pid.isdigit() or pid in ignored:
            continue
        base = os.path.join(proc, pid)
        try:
            references = [os.path.join(base, "exe"), os.path.join(base, "cwd")]
            references.extend(os.path.join(base, "fd", name) for name in os.listdir(os.path.join(base, "fd")))
            for reference in references:
                try:
                    target = os.readlink(reference).removesuffix(" (deleted)")
                    info = os.stat(reference)
                except OSError as error:
                    if error.errno in GONE:
                        continue
                    # Kernel threads can have no exe/cwd link.
                    if error.errno == errno.EINVAL and os.path.basename(reference) in ("exe", "cwd"):
                        continue
                    raise
                activity.inodes.add(identity(info))
                if beneath(target, cache_root):
                    activity.paths.add(target)
            with open(os.path.join(base, "maps"), encoding="utf-8", errors="replace") as stream:
                for line in stream:
                    fields = line.split(None, 5)
                    if len(fields) < 5:
                        raise Refuse("malformed-process-maps")
                    major, minor = (int(value, 16) for value in fields[3].split(":"))
                    inode = int(fields[4])
                    if inode:
                        activity.inodes.add((os.makedev(major, minor), inode))
                    if len(fields) == 6:
                        path = fields[5].rstrip("\n").removesuffix(" (deleted)")
                        if beneath(path, cache_root):
                            activity.paths.add(path)
        except OSError as error:
            if error.errno in GONE:
                continue
            raise Refuse("process-inspection-unavailable") from error
        except (ValueError, IndexError) as error:
            raise Refuse("malformed-process-maps") from error
    return activity


class Scope:
    def __init__(self, root=CACHE_ROOT, verify_dataset=True, mount_reader=mount_id):
        self.root = root
        self.mount_reader = mount_reader
        if not os.path.isabs(root) or os.path.normpath(root) != root or root == "/":
            raise Refuse("invalid-cache-root")
        fd = os.open("/", DIR_FLAGS)
        try:
            for component in root.lstrip("/").split("/"):
                child = os.open(component, DIR_FLAGS, dir_fd=fd)
                os.close(fd)
                fd = child
            self.fd = fd
            self.device = os.fstat(fd).st_dev
            self.mount = mount_reader(fd)
            if verify_dataset:
                require_dataset(fd, root)
        except BaseException:
            os.close(fd)
            raise

    def close(self):
        os.close(self.fd)

    def verify(self, fd, uid=None, directory=True):
        info = os.fstat(fd)
        correct_type = stat.S_ISDIR(info.st_mode) if directory else stat.S_ISREG(info.st_mode)
        if not correct_type or info.st_dev != self.device or self.mount_reader(fd) != self.mount:
            raise Refuse("symlink-special-file-or-nested-mount")
        if uid is not None and info.st_uid != uid:
            raise Refuse("unexpected-owner")
        return info

    def open_child(self, parent, name, uid=None):
        if not name or "/" in name or name in (".", ".."):
            raise Refuse("invalid-path-component")
        fd = os.open(name, DIR_FLAGS, dir_fd=parent)
        try:
            self.verify(fd, uid)
            # Check the name still resolves to the descriptor we opened.
            if identity(os.stat(name, dir_fd=parent, follow_symlinks=False)) != identity(os.fstat(fd)):
                raise Refuse("directory-replaced")
            return fd
        except BaseException:
            os.close(fd)
            raise

    @contextmanager
    def open_relative(self, components, uid):
        fd = os.dup(self.fd)
        try:
            for name in components:
                child = self.open_child(fd, name, uid)
                os.close(fd)
                fd = child
            yield fd
        finally:
            os.close(fd)


def is_profile(fd):
    try:
        if not all(stat.S_ISDIR(os.stat(name, dir_fd=fd, follow_symlinks=False).st_mode)
                   for name in ("deps", ".fingerprint")):
            return False
        return any(stat.S_ISREG(os.stat(name, dir_fd=fd, follow_symlinks=False).st_mode)
                   for name in LOCK_NAMES if exists(fd, name))
    except OSError:
        return False


def exists(fd, name):
    try:
        os.stat(name, dir_fd=fd, follow_symlinks=False)
        return True
    except FileNotFoundError:
        return False


def entries(fd):
    # Also close the directory stream when a safety exception aborts a scan.
    with os.scandir(fd) as iterator:
        yield from iterator


# <2hex>/<14hex>: Cargo's own workspace build dirs; <2hex>/hybrid-<64hex>:
# cargo-dyndrv's per-derivation trees. Both hold <profile> or <triple>/<profile>.
WORKSPACE_HASH = re.compile(r"[0-9a-f]{14}|hybrid-[0-9a-f]{64}")
SIBLING_LOCK_SUFFIXES = (".dyndrv.lock", ".lock")
SIBLING_LOCK = re.compile(r"(?:[0-9a-f]{14}|hybrid-[0-9a-f]{64})(?:\.dyndrv\.lock|\.lock)")


def profiles(scope, account, reasons):
    """Only recognized workspace hashes (Cargo's two-component hash or
    cargo-dyndrv's hybrid-<hash>) and up to triple/profile."""
    try:
        with scope.open_relative((account.name,), account.uid) as user_fd:
            for prefix in entries(user_fd):
                if not re.fullmatch(r"[0-9a-f]{2}", prefix.name):
                    reasons["unrecognized-account-entry"] += 1
                    continue
                try:
                    with scope.open_relative((account.name, prefix.name), account.uid) as prefix_fd:
                        for suffix in entries(prefix_fd):
                            if not WORKSPACE_HASH.fullmatch(suffix.name):
                                # A workspace's own sibling lock file (e.g. cargo-dyndrv's
                                # hybrid-<hash>.dyndrv.lock) is expected, not unrecognized.
                                if not (SIBLING_LOCK.fullmatch(suffix.name)
                                        and suffix.is_file(follow_symlinks=False)):
                                    reasons["unrecognized-hash-entry"] += 1
                                continue
                            hash_parts = (account.name, prefix.name, suffix.name)
                            # One unsafe hash directory must not hide its prefix's siblings.
                            try:
                                with scope.open_relative(hash_parts, account.uid) as hash_fd:
                                    for entry in entries(hash_fd):
                                        if not entry.is_dir(follow_symlinks=False):
                                            continue
                                        try:
                                            profile_fd = scope.open_child(hash_fd, entry.name, account.uid)
                                            try:
                                                if is_profile(profile_fd):
                                                    yield hash_parts + (entry.name,)
                                                else:
                                                    for nested in entries(profile_fd):
                                                        if not nested.is_dir(follow_symlinks=False):
                                                            continue
                                                        nested_fd = scope.open_child(profile_fd, nested.name, account.uid)
                                                        try:
                                                            if is_profile(nested_fd):
                                                                yield hash_parts + (entry.name, nested.name)
                                                        finally:
                                                            os.close(nested_fd)
                                            finally:
                                                os.close(profile_fd)
                                        except (OSError, Refuse):
                                            reasons["unsafe-profile-directory"] += 1
                            except (OSError, Refuse):
                                reasons["unsafe-workspace-hash"] += 1
                except (OSError, Refuse):
                    reasons["unsafe-workspace-hash"] += 1
    except FileNotFoundError:
        reasons["account-cache-absent"] += 1
    except (OSError, Refuse):
        reasons["unsafe-account-directory"] += 1


def validate_lock(scope, profile_fd, name, fd, uid):
    info = scope.verify(fd, uid, directory=False)
    named = os.stat(name, dir_fd=profile_fd, follow_symlinks=False)
    if info.st_nlink != 1 or identity(info) != identity(named) or not stat.S_ISREG(named.st_mode):
        raise Refuse("lock-replaced-or-hardlinked")


def is_sibling_lock_name(name):
    return name.endswith(SIBLING_LOCK_SUFFIXES)


class SiblingLocks(list):
    """(name, fd) of every sibling lock held; `absent` lists the sibling lock
    names that did not exist when the locks were taken."""

    def __init__(self):
        super().__init__()
        self.absent = []


@contextmanager
def locked_siblings(scope, parent_fd, name, uid):
    """Hold an EXCLUSIVE nonblocking flock (LOCK_EX | LOCK_NB) on every existing
    sibling lock of <name> for the whole with-body.

    cargo-dyndrv guards <2hex>/hybrid-<hash> with <2hex>/hybrid-<hash>.dyndrv.lock
    and holds it LOCK_SH for the whole of a build and LOCK_EX while cleaning;
    the lock is adjacent to the tree and survives clean. Only an exclusive lock
    conflicts with both, so any active cargo-dyndrv build or clean makes this
    refuse with active-sibling-lock, and none can start while it is held. On
    Linux flock() needs no write access, so an O_RDONLY descriptor suffices.

    Missing locks are never created (`absent` records them for
    revalidate_siblings); each existing one gets the same fail-closed checks as
    Cargo's own profile locks. Callers must take this once per unit: a second
    LOCK_EX on a new open file description would block on the first."""
    handles = SiblingLocks()
    try:
        for suffix in SIBLING_LOCK_SUFFIXES:
            if name.endswith(suffix):
                continue
            lock_name = name + suffix
            try:
                fd = os.open(lock_name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=parent_fd)
            except FileNotFoundError:
                handles.absent.append(lock_name)
                continue
            except OSError as error:
                if error.errno == errno.ELOOP:
                    raise Refuse("symlink-special-file-or-nested-mount") from error
                raise
            handles.append((lock_name, fd))
            validate_lock(scope, parent_fd, lock_name, fd, uid)
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError as error:
                raise Refuse("active-sibling-lock") from error
            validate_lock(scope, parent_fd, lock_name, fd, uid)
        yield handles
    finally:
        for _, fd in reversed(handles):
            os.close(fd)


def revalidate_siblings(scope, parent_fd, siblings, uid):
    """Run after the (slow) activity scan and right before any mutation: every
    held sibling lock must still be the same safe file under its name, and no
    sibling lock that was absent when locked_siblings ran may have appeared
    since (its creator, e.g. a starting cargo-dyndrv build, could already hold
    it). Missing locks are never created, so a lock created only after this
    check is not excluded: the same residual window as any lockless process."""
    for lock_name, fd in siblings:
        validate_lock(scope, parent_fd, lock_name, fd, uid)
    for lock_name in siblings.absent:
        if exists(parent_fd, lock_name):
            raise Refuse("active-sibling-lock")


@contextmanager
def locked_profile(scope, profile_fd, uid, apply, report):
    handles = []
    try:
        if not is_profile(profile_fd):
            raise Refuse("not-a-recognized-cargo-profile")
        for name in LOCK_NAMES:
            try:
                fd = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=profile_fd)
            except FileNotFoundError:
                if not apply:
                    report["wouldCreateLocks"] += 1
                    continue
                # Already owner-dropped. O_EXCL never truncates an existing file.
                try:
                    fd = os.open(name, os.O_RDWR | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC,
                                 0o600, dir_fd=profile_fd)
                    report["createdLocks"] += 1
                except FileExistsError:
                    fd = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=profile_fd)
            handles.append((name, fd))
            validate_lock(scope, profile_fd, name, fd, uid)
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError as error:
                raise Refuse("active-cargo-lock") from error
            validate_lock(scope, profile_fd, name, fd, uid)
        yield handles
    finally:
        for _, fd in reversed(handles):
            os.close(fd)


def entry_info(scope, fd, name, uid, cutoff, activity, path, directory=False):
    if name in VCS:
        raise Refuse("source-or-vcs-marker")
    info = os.stat(name, dir_fd=fd, follow_symlinks=False)
    wanted = stat.S_ISDIR(info.st_mode) if directory else stat.S_ISREG(info.st_mode)
    if not wanted or info.st_dev != scope.device:
        raise Refuse("symlink-special-file-or-nested-mount")
    if info.st_uid != uid:
        raise Refuse("unexpected-owner")
    if info.st_mtime_ns > cutoff or (directory and info.st_ctime_ns > cutoff):
        raise Refuse("recent-entry")
    if activity.busy(info, path):
        raise Refuse("active-process-reference")
    return info


def allowed_inner(kind, name):
    return bool((FINGERPRINT if kind == "fingerprint" else INCREMENTAL).fullmatch(name))


def scan_unit(scope, fd, uid, cutoff, activity, path, kind, depth=0):
    """Validate a whole native unit before removing any of its contents."""
    if depth > 16:
        raise Refuse("unexpected-artifact-depth")
    own = scope.verify(fd, uid)
    if own.st_mtime_ns > cutoff or own.st_ctime_ns > cutoff:
        raise Refuse("recent-entry")
    if activity.busy(own, path):
        raise Refuse("active-process-reference")
    count, allocated = 0, 0
    for entry in entries(fd):
        if not allowed_inner(kind, entry.name):
            raise Refuse("unrecognized-native-artifact")
        info = entry_info(scope, fd, entry.name, uid, cutoff, activity, path + "/" + entry.name)
        # Current native units contain regular files only. Refuse new formats,
        # rather than interpreting generated source or arbitrary nested data.
        opened = os.open(entry.name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=fd)
        try:
            scope.verify(opened, uid, directory=False)
            if identity(os.fstat(opened)) != identity(info):
                raise Refuse("artifact-replaced")
        finally:
            os.close(opened)
        count += 1
        allocated += info.st_blocks * 512
    return count, allocated


def remove_unit_contents(scope, fd, uid, cutoff, activity, path, kind, report):
    for entry in entries(fd):
        if not allowed_inner(kind, entry.name):
            raise Refuse("unrecognized-native-artifact")
        info = entry_info(scope, fd, entry.name, uid, cutoff, activity, path + "/" + entry.name)
        opened = os.open(entry.name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=fd)
        try:
            scope.verify(opened, uid, directory=False)
            if identity(os.fstat(opened)) != identity(info):
                raise Refuse("artifact-replaced")
            # Recheck the name immediately before descriptor-relative unlink.
            current = entry_info(scope, fd, entry.name, uid, cutoff, activity, path + "/" + entry.name)
            if identity(current) != identity(info) or (current.st_mtime_ns, current.st_size) != (info.st_mtime_ns, info.st_size):
                raise Refuse("artifact-replaced")
            os.unlink(entry.name, dir_fd=fd)
            report["removedFiles"] += 1
            report["removedAllocatedBytes"] += info.st_blocks * 512
        finally:
            os.close(opened)


def prune_profile(scope, profile_fd, uid, cutoff, activity, apply, report):
    path = os.readlink("/proc/self/fd/" + str(profile_fd)).removesuffix(" (deleted)")
    if activity.busy(os.fstat(profile_fd), path):
        raise Refuse("active-process-reference")
    # Any path reference beneath this profile already causes the whole profile
    # to be skipped above. Other profiles' paths cannot affect these artifacts;
    # keep only O(1) inode membership checks in the potentially million-file loop.
    activity = Activity(activity.inodes)
    for cache in ("deps", ".fingerprint", "incremental"):
        try:
            cache_fd = scope.open_child(profile_fd, cache, uid)
        except FileNotFoundError:
            continue
        try:
            cache_path = path + "/" + cache
            if activity.busy(os.fstat(cache_fd), cache_path):
                report["reasons"]["active-process-reference"] += 1
                continue
            for entry in entries(cache_fd):
                try:
                    if cache == "deps":
                        if not DEPS.fullmatch(entry.name):
                            raise Refuse("unrecognized-deps-artifact")
                        info = entry_info(scope, cache_fd, entry.name, uid, cutoff, activity, cache_path + "/" + entry.name)
                        opened = os.open(entry.name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=cache_fd)
                        try:
                            scope.verify(opened, uid, directory=False)
                            if identity(os.fstat(opened)) != identity(info):
                                raise Refuse("artifact-replaced")
                            report["eligibleFiles"] += 1
                            report["eligibleAllocatedBytes"] += info.st_blocks * 512
                            if apply:
                                current = entry_info(scope, cache_fd, entry.name, uid, cutoff, activity, cache_path + "/" + entry.name)
                                if (identity(current) != identity(info)
                                        or (current.st_mtime_ns, current.st_size) != (info.st_mtime_ns, info.st_size)):
                                    raise Refuse("artifact-replaced")
                                os.unlink(entry.name, dir_fd=cache_fd)
                                report["removedFiles"] += 1
                                report["removedAllocatedBytes"] += info.st_blocks * 512
                        finally:
                            os.close(opened)
                    elif cache == ".fingerprint":
                        if not HASHED.fullmatch(entry.name):
                            raise Refuse("unrecognized-fingerprint-directory")
                        prune_unit(scope, cache_fd, entry.name, uid, cutoff, activity, cache_path, "fingerprint", apply, report)
                    else:
                        if not CRATE.fullmatch(entry.name):
                            raise Refuse("unrecognized-incremental-crate")
                        crate_fd = scope.open_child(cache_fd, entry.name, uid)
                        try:
                            for session in entries(crate_fd):
                                try:
                                    if not SESSION.fullmatch(session.name):
                                        raise Refuse("working-or-unrecognized-incremental-session")
                                    prune_unit(scope, crate_fd, session.name, uid, cutoff, activity,
                                               cache_path + "/" + entry.name, "incremental", apply, report)
                                except (Refuse, OSError) as error:
                                    report["reasons"][reason(error)] += 1
                        finally:
                            os.close(crate_fd)
                except (Refuse, OSError) as error:
                    report["reasons"][reason(error)] += 1
        finally:
            os.close(cache_fd)


def prune_unit(scope, parent, name, uid, cutoff, activity, parent_path, kind, apply, report):
    path = parent_path + "/" + name
    info = entry_info(scope, parent, name, uid, cutoff, activity, path, directory=True)
    fd = scope.open_child(parent, name, uid)
    try:
        if identity(os.fstat(fd)) != identity(info):
            raise Refuse("artifact-replaced")
        if kind == "incremental":
            for marker in NATIVE_MARKERS:
                if not stat.S_ISREG(os.stat(marker, dir_fd=fd, follow_symlinks=False).st_mode):
                    raise Refuse("missing-native-incremental-marker")
        count, allocated = scan_unit(scope, fd, uid, cutoff, activity, path, kind)
        report["eligibleFiles"] += count
        report["eligibleAllocatedBytes"] += allocated
        if apply:
            # Revalidate the pinned directory's name; preserve every Cargo root,
            # and remove only the fingerprint/session unit after its contents.
            current = entry_info(scope, parent, name, uid, cutoff, activity, path, directory=True)
            if (identity(current) != identity(info)
                    or (current.st_mtime_ns, current.st_ctime_ns) != (info.st_mtime_ns, info.st_ctime_ns)):
                raise Refuse("artifact-replaced")
            remove_unit_contents(scope, fd, uid, cutoff, activity, path, kind, report)
            os.rmdir(name, dir_fd=parent)
            report["removedUnits"] += 1
    finally:
        os.close(fd)


def reason(error):
    # Never leak arbitrary filenames, command lines, or exception contents.
    return str(error) if isinstance(error, Refuse) else "filesystem-error-" + str(error.errno)


def new_report(account, parts, apply):
    return {"account": account.name, "profile": "/".join(parts), "mode": "apply" if apply else "dry-run",
            "state": "skipped", "eligibleFiles": 0, "eligibleAllocatedBytes": 0,
            "removedFiles": 0, "removedAllocatedBytes": 0, "removedUnits": 0,
            "createdLocks": 0, "wouldCreateLocks": 0, "reasons": Counter()}


def send(stream, value):
    stream.write(json.dumps(value, separators=(",", ":")) + "\n")
    stream.flush()


def receive(stream):
    line = stream.readline()
    if not line:
        raise Refuse("worker-channel-closed")
    return json.loads(line)


def process_profile(scope, account, parts, cutoff, apply, activity_reader=process_activity):
    report = new_report(account, parts, apply)
    with scope.open_relative(parts, account.uid) as profile_fd:
        original = identity(os.fstat(profile_fd))
        parent_socket, child_socket = socket.socketpair()
        child = os.fork()
        if child == 0:
            parent_socket.close()
            try:
                with child_socket.makefile("rw", encoding="utf-8") as channel:
                    try:
                        if os.geteuid() == 0:
                            os.setgroups([])
                            os.setgid(account.gid)
                            os.setuid(account.uid)
                        elif (os.geteuid(), os.getegid()) != (account.uid, account.gid):
                            raise Refuse("cannot-drop-to-cache-owner")
                        if os.geteuid() != account.uid:
                            raise Refuse("incorrect-worker-uid")
                        # Sibling locks (cargo-dyndrv) first, as their holders take
                        # them before Cargo's own locks; both stay held (sibling
                        # locks exclusively, see locked_siblings) until the
                        # final prune_profile() returns.
                        with scope.open_relative(parts[:2], account.uid) as parent_fd, \
                                locked_siblings(scope, parent_fd, parts[2], account.uid) as siblings, \
                                locked_profile(scope, profile_fd, account.uid, apply, report) as locks:
                            # The global /proc scan costs seconds of CPU and most
                            # profiles hold nothing old enough to prune. Process
                            # activity only ever adds refusals, so a read-only pass
                            # without it bounds what the real pass could remove:
                            # when it finds nothing, skip the scan entirely.
                            probe = new_report(account, parts, False)
                            prune_profile(scope, profile_fd, account.uid, cutoff, Activity(), False, probe)
                            if not probe["eligibleFiles"]:
                                # The final result message below answers the
                                # coordinator without ever requesting a scan.
                                report["reasons"].update(probe["reasons"])
                                report["activityScanSkipped"] = True
                            else:
                                send(channel, {"ready": True})
                                response = receive(channel)
                                if not response.get("permit"):
                                    raise Refuse(response.get("reason", "coordinator-refused"))
                                activity = Activity.decode(response["activity"])
                                with scope.open_relative(parts, account.uid) as reopened:
                                    if identity(os.fstat(reopened)) != original:
                                        raise Refuse("profile-replaced")
                                with scope.open_relative(parts[:2], account.uid) as reparent:
                                    if identity(os.fstat(reparent)) != identity(os.fstat(parent_fd)):
                                        raise Refuse("profile-replaced")
                                revalidate_siblings(scope, parent_fd, siblings, account.uid)
                                for name, lock_fd in locks:
                                    validate_lock(scope, profile_fd, name, lock_fd, account.uid)
                                prune_profile(scope, profile_fd, account.uid, cutoff, activity, apply, report)
                            report["state"] = "cleaned" if apply else "eligible"
                    except (Refuse, OSError) as error:
                        report["reasons"][reason(error)] += 1
                        if report["removedFiles"]:
                            report["state"] = "partial"
                    send(channel, {"result": report})
                child_socket.close()
                os._exit(0)
            except BaseException:
                os._exit(1)
        child_socket.close()
        try:
            with parent_socket.makefile("rw", encoding="utf-8") as channel:
                response = receive(channel)
                if response.get("ready"):
                    try:
                        activity = activity_reader(ignored=(os.getpid(), child), cache_root=scope.root)
                        send(channel, {"permit": True, "activity": activity.encode()})
                    except (Refuse, OSError) as error:
                        send(channel, {"permit": False, "reason": reason(error)})
                    response = receive(channel)
                report = response["result"]
                report["reasons"] = Counter(report["reasons"])
        except (Refuse, OSError, KeyError, ValueError) as error:
            report["reasons"][reason(error) if isinstance(error, (Refuse, OSError)) else "invalid-worker-response"] += 1
        finally:
            parent_socket.close()
            _, status = os.waitpid(child, 0)
            if status:
                report["reasons"]["worker-failed"] += 1
                report["state"] = "partial-unknown" if apply else "skipped"
    return report


def stale_units(scope, account, reasons):
    """Whole build trees: Cargo's <2hex>/<14hex> workspace build dirs, custom
    target directories, and tool trees such as cargo-dyndrv's <2hex>/hybrid-<hash>.
    Names ending in a SIBLING_LOCK_SUFFIXES suffix are never yielded."""
    try:
        with scope.open_relative((account.name,), account.uid) as user_fd:
            for prefix in entries(user_fd):
                # Sibling lock files (cargo-dyndrv's <tree>.dyndrv.lock, <tree>.lock)
                # are never units of their own, whatever their file type: they
                # outlive their tree's own changes, guard the tree in the
                # profile pass, and an unsafe one must stay to refuse it there.
                if is_sibling_lock_name(prefix.name):
                    continue
                if not re.fullmatch(r"[0-9a-f]{2}", prefix.name):
                    yield (account.name, prefix.name)
                    continue
                if not prefix.is_dir(follow_symlinks=False):
                    continue
                try:
                    with scope.open_relative((account.name, prefix.name), account.uid) as prefix_fd:
                        for suffix in entries(prefix_fd):
                            if is_sibling_lock_name(suffix.name):
                                continue
                            yield (account.name, prefix.name, suffix.name)
                except (OSError, Refuse):
                    reasons["unsafe-workspace-hash"] += 1
    except FileNotFoundError:
        pass
    except (OSError, Refuse):
        reasons["unsafe-account-directory"] += 1


def touched(info, cutoff):
    # The dataset is mounted noatime, so reads and executions leave no trace:
    # only content (mtime) or inode (ctime: rename, chmod, link) changes count.
    return info.st_mtime_ns > cutoff or info.st_ctime_ns > cutoff


def link_state(info):
    """The inode fields that a write, chmod, chown, link or unlink normally
    changes. ctime is included so cross-tick metadata-only changes (xattr,
    same-mode chmod, an mtime-restoring write) also show, but ctime comes from
    a coarse filesystem clock (ZFS current_time()): a change in the same tick
    as a recorded state can leave every one of these fields equal."""
    return (info.st_mode, info.st_uid, info.st_gid, info.st_mtime_ns, info.st_size,
            info.st_nlink, info.st_ctime_ns)


def self_unlinked(info, cutoff, unlinked):
    """True when the inode, still with an mtime at or before the cutoff, stat()s
    exactly as fstat saw it right after this removal unlinked one of its other
    names inside the same stale unit (mode, uid, gid, mtime, size, nlink and
    ctime all equal). This is a stat comparison, not proof that nobody touched
    the inode: see unlink_tracked for the window it cannot close."""
    return (unlinked is not None and info.st_mtime_ns <= cutoff
            and unlinked.get(identity(info)) == link_state(info))


def stale_entry(scope, fd, name, uid, cutoff, activity, path, unit=False, unlinked=None):
    """Inside a unit only file and symlink times count: removing old files
    (including this pruner's own profile pass) rewrites directory mtimes, while
    any real write, rename or hardlink leaves a fresh mtime or ctime on a file.

    `unlinked` is remove_stale_tree's record for inodes that have at least two
    names inside this very stale unit and whose other names it has just
    removed; only those exact recorded states may carry the ctime that the
    kernel sets on the inode when a link is removed. scan_stale_tree never
    passes it, so the whole tree must have mtime and ctime <= cutoff before
    anything is removed."""
    if name in VCS:
        raise Refuse("source-or-vcs-marker")
    info = os.stat(name, dir_fd=fd, follow_symlinks=False)
    if not (stat.S_ISDIR(info.st_mode) or stat.S_ISREG(info.st_mode) or stat.S_ISLNK(info.st_mode)):
        raise Refuse("special-file")
    if info.st_dev != scope.device:
        raise Refuse("symlink-special-file-or-nested-mount")
    if info.st_uid != uid:
        raise Refuse("unexpected-owner")
    if unit or stat.S_ISDIR(info.st_mode):
        if unit and touched(info, cutoff):
            raise Refuse("recent-entry")
    elif touched(info, cutoff) and not self_unlinked(info, cutoff, unlinked):
        raise Refuse("recent-entry")
    if activity.busy(info, path):
        raise Refuse("active-process-reference")
    if name in LOCK_NAMES and stat.S_ISREG(info.st_mode):
        # A Cargo build in progress holds its profile lock even while idle.
        lock = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=fd)
        try:
            if identity(os.fstat(lock)) != identity(info):
                raise Refuse("artifact-replaced")
            try:
                fcntl.flock(lock, fcntl.LOCK_SH | fcntl.LOCK_NB)
            except BlockingIOError as error:
                raise Refuse("active-cargo-lock") from error
        finally:
            os.close(lock)
    return info


# Distinct multi-link inodes one stale unit may hold in memory (scan counter,
# then the in-unit record): about 120 MB at worst, well under MemoryMax=512M.
# Real Cargo trees have one per linked artifact; beyond this, fail closed.
MAX_TRACKED_HARDLINKS = 262144


def scan_stale_tree(scope, fd, uid, cutoff, activity, path, multi_links=None, depth=0):
    """Whole-tree validation before anything is removed: every entry must be
    untouched (mtime and ctime <= cutoff), owned, on the cache dataset, and
    unreferenced. `multi_links`, if given, counts the names each st_nlink > 1
    inode has inside this tree."""
    if depth > 64:
        raise Refuse("unexpected-tree-depth")
    own = scope.verify(fd, uid)
    if activity.busy(own, path):
        raise Refuse("active-process-reference")
    count, allocated = 0, own.st_blocks * 512
    for entry in entries(fd):
        child_path = path + "/" + entry.name
        info = stale_entry(scope, fd, entry.name, uid, cutoff, activity, child_path)
        if stat.S_ISDIR(info.st_mode):
            child = scope.open_child(fd, entry.name, uid)
            try:
                if identity(os.fstat(child)) != identity(info):
                    raise Refuse("artifact-replaced")
                files, size = scan_stale_tree(scope, child, uid, cutoff, activity, child_path, multi_links, depth + 1)
            finally:
                os.close(child)
            count += files
            allocated += size
        else:
            if multi_links is not None and info.st_nlink > 1:
                key = identity(info)
                if key not in multi_links and len(multi_links) >= MAX_TRACKED_HARDLINKS:
                    raise Refuse("too-many-hardlinks")
                multi_links[key] += 1
            count += 1
            allocated += info.st_blocks * 512
    return count, allocated


def unlink_tracked(fd, name, info, report, in_tree, unlinked):
    """Unlink one name and count it in `report` as soon as the unlink succeeds.

    Removing one name of a hardlinked inode sets ctime to now on the inode its
    other names still share (Cargo links build scripts and deps/ outputs this
    way). `in_tree` holds the names still left in this stale unit for inodes
    with at least two of them; only for those is the post-unlink state recorded
    in `unlinked`, so stale_entry can accept that exact state for the next name.
    An inode whose other names are all outside the unit is never revisited and
    never recorded.

    Every st_nlink > 1 name is pinned with O_PATH (no contents are opened, and a
    hardlinked symlink is pinned itself) and must match the validated stat
    before the unlink; after it, mode, uid, gid, mtime and size must be
    unchanged and nlink exactly one lower, or the whole unit stops here as
    recent-entry, whether the surviving names are inside or outside the unit.

    Limit: POSIX has no atomic unlink-and-fstat, and ctime ticks with a coarse
    filesystem clock. A concurrent writer that rewrites a surviving name with
    the same length and restores its old mtime, either between unlink() and
    fstat() or within the same clock tick as the recorded fstat, leaves a state
    that stat() cannot tell apart from this unlink. As with the pre-unlink
    process/stat snapshot, this guards against normal concurrent Cargo and tool
    activity (writes that advance mtime; size, mode, owner or link count
    changes; renames; cross-tick metadata changes; locks; open references); it
    never modifies the contents of surviving external links."""
    key = identity(info)
    if info.st_nlink <= 1:
        os.unlink(name, dir_fd=fd)
        report["removedFiles"] += 1
        report["removedAllocatedBytes"] += info.st_blocks * 512
        in_tree.pop(key, None)
        unlinked.pop(key, None)
        return
    pinned = os.open(name, os.O_PATH | os.O_NOFOLLOW | os.O_CLOEXEC, dir_fd=fd)
    try:
        before = os.fstat(pinned)
        if identity(before) != key:
            raise Refuse("artifact-replaced")
        if link_state(before) != link_state(info):
            raise Refuse("recent-entry")
        os.unlink(name, dir_fd=fd)
        # Counted before anything else can fail, so a later error still
        # reports this unit as partial.
        report["removedFiles"] += 1
        report["removedAllocatedBytes"] += info.st_blocks * 512
        after = os.fstat(pinned)
    finally:
        os.close(pinned)
    if link_state(after)[:-1] != link_state(info)[:-2] + (info.st_nlink - 1,):
        in_tree.pop(key, None)
        unlinked.pop(key, None)
        raise Refuse("recent-entry")
    remaining = in_tree.get(key, 0) - 1
    if remaining <= 0 or after.st_nlink == 0:
        in_tree.pop(key, None)
        unlinked.pop(key, None)
    else:
        in_tree[key] = remaining
        unlinked[key] = link_state(after)


def remove_stale_tree(scope, fd, uid, cutoff, activity, path, report, in_tree=None, unlinked=None, depth=0):
    # Scoped to one stale unit: a fresh record per top-level call, never shared
    # with scan_stale_tree, other units or other accounts. Without `in_tree`
    # (scan_stale_tree's in-unit link counts) no ctime exemption is granted.
    if in_tree is None:
        in_tree = Counter()
    if unlinked is None:
        unlinked = {}
    if depth > 64:
        raise Refuse("unexpected-tree-depth")
    for entry in list(entries(fd)):
        child_path = path + "/" + entry.name
        # Revalidate each name immediately before its descriptor-relative removal.
        info = stale_entry(scope, fd, entry.name, uid, cutoff, activity, child_path, unlinked=unlinked)
        if stat.S_ISDIR(info.st_mode):
            child = scope.open_child(fd, entry.name, uid)
            try:
                if identity(os.fstat(child)) != identity(info):
                    raise Refuse("artifact-replaced")
                remove_stale_tree(scope, child, uid, cutoff, activity, child_path, report, in_tree, unlinked, depth + 1)
            finally:
                os.close(child)
            os.rmdir(entry.name, dir_fd=fd)
        else:
            unlink_tracked(fd, entry.name, info, report, in_tree, unlinked)


def prune_stale(scope, parent_fd, name, uid, cutoff, activity, apply, report, path, siblings=None):
    """Remove one top-level stale unit (a directory tree or a single file),
    holding its sibling locks (see locked_siblings) throughout. With
    `siblings` the caller (process_stale_unit) already holds them; taking
    LOCK_EX again here on a new descriptor would conflict with the caller's own
    lock, so its handles are reused. Either way they are revalidated right
    before any mutation (see prune_stale_locked)."""
    if siblings is not None:
        prune_stale_locked(scope, parent_fd, name, uid, cutoff, activity, apply, report, path, siblings)
        return
    with locked_siblings(scope, parent_fd, name, uid) as held:
        prune_stale_locked(scope, parent_fd, name, uid, cutoff, activity, apply, report, path, held)


def prune_stale_locked(scope, parent_fd, name, uid, cutoff, activity, apply, report, path, siblings):
    info = stale_entry(scope, parent_fd, name, uid, cutoff, activity, path, unit=True)
    if not stat.S_ISDIR(info.st_mode):
        report["eligibleFiles"] += 1
        report["eligibleAllocatedBytes"] += info.st_blocks * 512
        if apply:
            current = stale_entry(scope, parent_fd, name, uid, cutoff, activity, path, unit=True)
            if identity(current) != identity(info):
                raise Refuse("artifact-replaced")
            revalidate_siblings(scope, parent_fd, siblings, uid)
            os.unlink(name, dir_fd=parent_fd)
            report["removedFiles"] += 1
            report["removedAllocatedBytes"] += info.st_blocks * 512
            report["removedUnits"] += 1
        return
    fd = scope.open_child(parent_fd, name, uid)
    try:
        if identity(os.fstat(fd)) != identity(info):
            raise Refuse("artifact-replaced")
        multi_links = Counter()
        count, allocated = scan_stale_tree(scope, fd, uid, cutoff, activity, path, multi_links)
        # Only inodes with two or more names inside this unit are ever revisited.
        in_tree = Counter({key: names for key, names in multi_links.items() if names > 1})
        del multi_links
        report["eligibleFiles"] += count
        report["eligibleAllocatedBytes"] += allocated
        if apply:
            current = stale_entry(scope, parent_fd, name, uid, cutoff, activity, path, unit=True)
            if identity(current) != identity(info):
                raise Refuse("artifact-replaced")
            # scan_stale_tree can take many seconds on a large tree: a sibling
            # lock created (or replaced) and taken by a starting build in that
            # window must still refuse removal.
            revalidate_siblings(scope, parent_fd, siblings, uid)
            remove_stale_tree(scope, fd, uid, cutoff, activity, path, report, in_tree)
            os.rmdir(name, dir_fd=parent_fd)
            report["removedUnits"] += 1
    finally:
        os.close(fd)


def process_stale_unit(scope, account, parts, cutoff, apply, activity_reader=process_activity):
    """Owner-dropped worker for one stale unit, mirroring process_profile's
    protocol: a read-only probe first, and a /proc scan only when the whole unit
    qualifies, so trees with recent activity cost no process inspection."""
    report = new_report(account, parts, apply)
    report["kind"] = "stale-tree"
    parent_parts, name = parts[:-1], parts[-1]
    path = scope.root + "/" + "/".join(parts)
    with scope.open_relative(parent_parts, account.uid) as parent_fd:
        parent_socket, child_socket = socket.socketpair()
        child = os.fork()
        if child == 0:
            parent_socket.close()
            try:
                with child_socket.makefile("rw", encoding="utf-8") as channel:
                    try:
                        if os.geteuid() == 0:
                            os.setgroups([])
                            os.setgid(account.gid)
                            os.setuid(account.uid)
                        elif (os.geteuid(), os.getegid()) != (account.uid, account.gid):
                            raise Refuse("cannot-drop-to-cache-owner")
                        if os.geteuid() != account.uid:
                            raise Refuse("incorrect-worker-uid")
                        # A refusal from the probe (usually recent-entry) ends
                        # here without ever asking the coordinator for a scan.
                        report["activityScanSkipped"] = True
                        # Hold the sibling locks once, from the probe through
                        # removal, as process_profile does; revalidate them (and
                        # that no absent one appeared) after the activity scan.
                        with locked_siblings(scope, parent_fd, name, account.uid) as siblings:
                            probe = new_report(account, parts, False)
                            prune_stale(scope, parent_fd, name, account.uid, cutoff, Activity(), False, probe, path,
                                        siblings=siblings)
                            report["activityScanSkipped"] = False
                            send(channel, {"ready": True})
                            response = receive(channel)
                            if not response.get("permit"):
                                raise Refuse(response.get("reason", "coordinator-refused"))
                            activity = Activity.decode(response["activity"])
                            with scope.open_relative(parent_parts, account.uid) as reparent:
                                if identity(os.fstat(reparent)) != identity(os.fstat(parent_fd)):
                                    raise Refuse("directory-replaced")
                            revalidate_siblings(scope, parent_fd, siblings, account.uid)
                            prune_stale(scope, parent_fd, name, account.uid, cutoff, activity, apply, report, path,
                                        siblings=siblings)
                        report["state"] = "cleaned" if apply else "eligible"
                    except (Refuse, OSError) as error:
                        report["reasons"][reason(error)] += 1
                        if report["removedFiles"]:
                            report["state"] = "partial"
                    send(channel, {"result": report})
                child_socket.close()
                os._exit(0)
            except BaseException:
                os._exit(1)
        child_socket.close()
        try:
            with parent_socket.makefile("rw", encoding="utf-8") as channel:
                response = receive(channel)
                if response.get("ready"):
                    try:
                        activity = activity_reader(ignored=(os.getpid(), child), cache_root=scope.root)
                        send(channel, {"permit": True, "activity": activity.encode()})
                    except (Refuse, OSError) as error:
                        send(channel, {"permit": False, "reason": reason(error)})
                    response = receive(channel)
                report = response["result"]
                report["reasons"] = Counter(report["reasons"])
        except (Refuse, OSError, KeyError, ValueError) as error:
            report["reasons"][reason(error) if isinstance(error, (Refuse, OSError)) else "invalid-worker-response"] += 1
        finally:
            parent_socket.close()
            _, status = os.waitpid(child, 0)
            if status:
                report["reasons"]["worker-failed"] += 1
                report["state"] = "partial-unknown" if apply else "skipped"
    return report


def load_accounts(path):
    with open(path, encoding="utf-8") as stream:
        raw = json.load(stream)
    accounts = []
    for item in raw:
        name, uid = item["name"], item["uid"]
        if not re.fullmatch(r"[a-z_][a-z0-9_-]*", name) or not isinstance(uid, int) or not 1000 <= uid < 60000:
            raise Refuse("invalid-account-configuration")
        entry = pwd.getpwuid(uid)
        if entry.pw_name != name or ("gid" in item and item["gid"] != entry.pw_gid):
            raise Refuse("account-configuration-mismatch")
        accounts.append(Account(name, uid, entry.pw_gid))
    if len({item.name for item in accounts}) != len(accounts) or len({item.uid for item in accounts}) != len(accounts):
        raise Refuse("duplicate-account-configuration")
    return accounts


def write_report(path, summary):
    """Atomic root-private state report; never write inside any user tree."""
    if path != "/var/lib/cargo-cache-prune/last-run.json":
        raise Refuse("invalid-report-path")
    directory = os.open("/", DIR_FLAGS)
    temporary = None
    try:
        for component in ("var", "lib", "cargo-cache-prune"):
            child = os.open(component, DIR_FLAGS, dir_fd=directory)
            os.close(directory)
            directory = child
            info = os.fstat(directory)
            if info.st_uid != 0 or info.st_mode & 0o022:
                raise Refuse("unsafe-report-directory")
        temporary = ".last-run-" + str(os.getpid()) + "-" + os.urandom(8).hex()
        fd = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC,
                     0o600, dir_fd=directory)
        with os.fdopen(fd, "w", encoding="utf-8") as stream:
            json.dump(summary, stream, sort_keys=True)
            stream.write("\n")
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temporary, "last-run.json", src_dir_fd=directory, dst_dir_fd=directory)
        temporary = None
        os.fsync(directory)
    finally:
        if temporary is not None:
            try:
                os.unlink(temporary, dir_fd=directory)
            except FileNotFoundError:
                pass
        os.close(directory)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--apply", action="store_true", help="delete eligible intermediates; default is read-only")
    mode.add_argument("--dry-run", action="store_true", help="report eligible intermediates without writing")
    parser.add_argument("--accounts", required=True, help="trusted JSON array of {name,uid[,gid]}")
    parser.add_argument("--older-than-hours", type=int, default=MIN_AGE_HOURS)
    parser.add_argument("--report", help="optional atomic summary at /var/lib/cargo-cache-prune/last-run.json")
    args = parser.parse_args()
    if args.older_than_hours < MIN_AGE_HOURS:
        parser.error("the minimum artifact age is 24 hours")
    if os.geteuid() != 0:
        parser.error("the coordinator must run as root to inspect every process and drop to each cache owner")
    cutoff = time.time_ns() - args.older_than_hours * 3600 * 10**9
    summary = {"event": "summary", "mode": "apply" if args.apply else "dry-run", "cutoffNs": cutoff,
               "olderThanHours": args.older_than_hours, "accountsConfigured": 0, "accountsVisited": 0,
               "profiles": 0, "staleUnits": 0, "staleUnitsRemoved": 0, "activityScansSkipped": 0,
               "eligibleFiles": 0, "removedFiles": 0, "removedAllocatedBytes": 0,
               "reasons": Counter(), "states": Counter()}
    scope = None
    exit_status = 0
    try:
        accounts = load_accounts(args.accounts)
        summary["accountsConfigured"] = len(accounts)
        scope = Scope()
        # A global fail-closed permission check before any compatibility locks
        # are created; refresh the snapshot after taking each profile's locks.
        process_activity(ignored=(os.getpid(),))
        for account in accounts:
            summary["accountsVisited"] += 1
            # Whole build trees go first, and only once nothing inside changed
            # for the whole age window; profiles of the trees that remain are
            # then pruned file by file. Listed up front: units get removed.
            for parts in list(stale_units(scope, account, summary["reasons"])):
                report = process_stale_unit(scope, account, parts, cutoff, args.apply)
                print(json.dumps({"event": "stale-tree", **report}, sort_keys=True), flush=True)
                summary["staleUnits"] += 1
                summary["staleUnitsRemoved"] += report["removedUnits"] > 0
                summary["states"][report["state"]] += 1
                summary["activityScansSkipped"] += bool(report.get("activityScanSkipped"))
                for name in ("eligibleFiles", "removedFiles", "removedAllocatedBytes"):
                    summary[name] += report[name]
                summary["reasons"].update(report["reasons"])
            for parts in profiles(scope, account, summary["reasons"]):
                report = process_profile(scope, account, parts, cutoff, args.apply)
                print(json.dumps({"event": "profile", **report}, sort_keys=True), flush=True)
                summary["profiles"] += 1
                summary["states"][report["state"]] += 1
                summary["activityScansSkipped"] += bool(report.get("activityScanSkipped"))
                for name in ("eligibleFiles", "removedFiles", "removedAllocatedBytes"):
                    summary[name] += report[name]
                summary["reasons"].update(report["reasons"])
    except (Refuse, OSError, ValueError, KeyError) as error:
        summary["error"] = reason(error) if isinstance(error, (Refuse, OSError)) else "invalid-configuration"
        exit_status = 1
    finally:
        if scope is not None:
            scope.close()
    if args.report:
        try:
            write_report(args.report, summary)
        except (Refuse, OSError) as error:
            summary["reportError"] = reason(error)
            exit_status = 1
    print(json.dumps(summary, sort_keys=True), flush=True)
    return exit_status


if __name__ == "__main__":
    sys.exit(main())
