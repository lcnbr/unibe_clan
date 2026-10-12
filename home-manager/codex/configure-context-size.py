#!/usr/bin/env python3
"""Merge only the requested context defaults into one account's writable TOML."""

import os
import secrets
import stat
import sys
from typing import NamedTuple

import tomlkit


CONTEXT_SETTINGS = {
    "model_context_window": 1_000_000,
    "model_auto_compact_token_limit": 900_000,
}
CONFIG_NAME = "config.toml"
BACKUP_NAME = "config.toml.before-context-size"


class ConfigError(Exception):
    """A deliberately content-free diagnostic suitable for service logs."""


class Snapshot(NamedTuple):
    contents: bytes
    identity: tuple


def _identity(metadata):
    return (
        metadata.st_dev,
        metadata.st_ino,
        metadata.st_mode,
        metadata.st_uid,
        metadata.st_gid,
        metadata.st_nlink,
        metadata.st_size,
        metadata.st_mtime_ns,
        metadata.st_ctime_ns,
    )


def _owned_regular(metadata, description):
    if not stat.S_ISREG(metadata.st_mode) or metadata.st_uid != os.geteuid():
        raise ConfigError(f"Refusing {description}: expected an owned regular file")


def _stat_optional(directory_fd, filename):
    try:
        return os.stat(filename, dir_fd=directory_fd, follow_symlinks=False)
    except FileNotFoundError:
        return None


def _read_config(directory_fd):
    metadata = _stat_optional(directory_fd, CONFIG_NAME)
    if metadata is None:
        return None
    _owned_regular(metadata, "Codex config")
    file_fd = os.open(
        CONFIG_NAME, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=directory_fd
    )
    with os.fdopen(file_fd, "rb") as config_file:
        before = os.fstat(config_file.fileno())
        _owned_regular(before, "Codex config")
        if _identity(before) != _identity(metadata):
            raise ConfigError("Codex config changed during inspection; left unchanged")
        contents = config_file.read()
        if _identity(os.fstat(config_file.fileno())) != _identity(before):
            raise ConfigError("Codex config changed during inspection; left unchanged")
    return Snapshot(contents, _identity(before))


def _check_backup(directory_fd):
    metadata = _stat_optional(directory_fd, BACKUP_NAME)
    if metadata is not None:
        _owned_regular(metadata, "Codex config backup")
        if stat.S_IMODE(metadata.st_mode) & 0o077:
            raise ConfigError("Refusing Codex config backup: expected private permissions")
    return metadata


def _verify_directory(directory, directory_fd):
    metadata = os.lstat(directory)
    opened = os.fstat(directory_fd)
    if (
        not stat.S_ISDIR(metadata.st_mode)
        or metadata.st_uid != os.geteuid()
        or (metadata.st_dev, metadata.st_ino) != (opened.st_dev, opened.st_ino)
    ):
        raise ConfigError("Codex settings directory changed; left unchanged")


def _assert_unchanged(directory, directory_fd, original):
    _verify_directory(directory, directory_fd)
    if _read_config(directory_fd) != original:
        raise ConfigError("Codex config changed concurrently; left unchanged")
    _check_backup(directory_fd)


def _stage_file(directory_fd, contents):
    staged_name = f".config.toml.context-size-{secrets.token_hex(12)}"
    file_fd = os.open(
        staged_name,
        os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW,
        0o600,
        dir_fd=directory_fd,
    )
    try:
        with os.fdopen(file_fd, "wb") as staged_file:
            os.fchmod(staged_file.fileno(), 0o600)
            staged_file.write(contents)
            staged_file.flush()
            os.fsync(staged_file.fileno())
    except BaseException:
        os.unlink(staged_name, dir_fd=directory_fd)
        raise
    return staged_name


def _retain_first_backup(directory_fd, original):
    if original is None or _check_backup(directory_fd) is not None:
        return
    staged_name = _stage_file(directory_fd, original.contents)
    try:
        # Linking a complete private staged file is atomic and never replaces
        # an existing backup, even if another activation creates it first.
        try:
            os.link(
                staged_name,
                BACKUP_NAME,
                src_dir_fd=directory_fd,
                dst_dir_fd=directory_fd,
                follow_symlinks=False,
            )
        except FileExistsError:
            _check_backup(directory_fd)
    finally:
        os.unlink(staged_name, dir_fd=directory_fd)


def configure(directory):
    """Return whether the account's config changed; never inspect auth/history."""
    directory = os.fspath(directory)
    try:
        os.mkdir(directory, mode=0o700)
    except FileExistsError:
        pass
    metadata = os.lstat(directory)
    if not stat.S_ISDIR(metadata.st_mode) or metadata.st_uid != os.geteuid():
        raise ConfigError("Codex settings directory must be an owned real directory")

    directory_fd = os.open(directory, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    staged_name = None
    try:
        _verify_directory(directory, directory_fd)
        original = _read_config(directory_fd)
        try:
            document = (
                tomlkit.document()
                if original is None
                else tomlkit.parse(original.contents.decode("utf-8"))
            )
        except (tomlkit.exceptions.TOMLKitError, UnicodeDecodeError):
            # Parser diagnostics may include user settings, so never log them.
            raise ConfigError("Codex config must contain valid UTF-8 TOML; left unchanged") from None

        _check_backup(directory_fd)
        changed = any(
            not isinstance(document.get(key), tomlkit.items.Integer)
            or document[key] != value
            for key, value in CONTEXT_SETTINGS.items()
        )
        if not changed:
            return False
        for key, value in CONTEXT_SETTINGS.items():
            document[key] = value

        staged_name = _stage_file(directory_fd, tomlkit.dumps(document).encode("utf-8"))
        _assert_unchanged(directory, directory_fd, original)
        _retain_first_backup(directory_fd, original)
        # Re-read immediately before replacement, including contents and inode
        # metadata, instead of silently overwriting edits made while we worked.
        _assert_unchanged(directory, directory_fd, original)
        os.replace(staged_name, CONFIG_NAME, src_dir_fd=directory_fd, dst_dir_fd=directory_fd)
        staged_name = None
        os.fsync(directory_fd)
        return True
    finally:
        if staged_name is not None:
            os.unlink(staged_name, dir_fd=directory_fd)
        os.close(directory_fd)


def main(arguments=None):
    arguments = sys.argv[1:] if arguments is None else arguments
    if len(arguments) != 1:
        print("Expected one explicit Codex settings directory", file=sys.stderr)
        return 1
    try:
        configure(arguments[0])
    except ConfigError as error:
        print(error, file=sys.stderr)
        return 1
    except OSError:
        # Do not expose file contents, paths, or credentials in service errors.
        print("Cannot safely update Codex context settings; no unsafe replacement attempted", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
