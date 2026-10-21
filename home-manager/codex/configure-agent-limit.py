#!/usr/bin/env python3
"""Merge only the shared subagent limit into one account's writable TOML."""

import os
import secrets
import stat
import sys
from typing import NamedTuple

import tomlkit
from tomlkit.container import OutOfOrderTableProxy


LIMIT = 12
LIMIT_KEY = "max_concurrent_threads_per_session"
LEGACY_LIMIT_KEY = "max_threads"
CONFIG_NAME = "config.toml"
BACKUP_NAME = "config.toml.before-agent-limit"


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
    staged_name = f".config.toml.agent-limit-{secrets.token_hex(12)}"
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
        # An atomic hard link publishes the complete private backup without
        # replacing another activation's existing first backup.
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


def _merge_limit(document):
    if "agents" not in document:
        document["agents"] = tomlkit.table()
    agents = document["agents"]
    if not isinstance(agents, (tomlkit.items.Table, tomlkit.items.InlineTable, OutOfOrderTableProxy)):
        raise ConfigError("Codex agents settings must be a TOML table; left unchanged")

    current = agents.get(LIMIT_KEY)
    legacy = agents.get(LEGACY_LIMIT_KEY)
    if isinstance(current, tomlkit.items.Integer) and current == LIMIT and LEGACY_LIMIT_KEY not in agents:
        return False

    if isinstance(agents, tomlkit.items.InlineTable):
        # Rebuild this inline table with the same values. Editing a parsed
        # InlineTable's explicit commas in place can omit a separator when
        # deleting the legacy key and appending its replacement (tomlkit 0.15).
        replacement_table = tomlkit.inline_table()
        for key in agents:
            if key not in (LIMIT_KEY, LEGACY_LIMIT_KEY):
                value = agents.item(key)
                # Parsed inline dotted keys expose implicit Table objects;
                # rebuild those as valid nested inline tables, not headers.
                if isinstance(value, (tomlkit.items.Table, OutOfOrderTableProxy)):
                    value = value.unwrap()
                replacement_table[key] = value
        replacement_table[LIMIT_KEY] = LIMIT
        document["agents"] = replacement_table
        return True

    # Never emit both serde aliases: Codex rejects duplicate values even when
    # both happen to be equal. Keep the old limit's comment when renaming it.
    replacement = tomlkit.item(LIMIT)
    if LIMIT_KEY not in agents and legacy is not None:
        # Table lookup unwraps boolean values; item() retains their trivia.
        legacy_item = agents.item(LEGACY_LIMIT_KEY) if isinstance(agents, tomlkit.items.Table) else legacy
        trivia = getattr(legacy_item, "trivia", None)
        if trivia is not None:
            replacement.trivia.comment = trivia.comment
            replacement.trivia.comment_ws = trivia.comment_ws
    if LEGACY_LIMIT_KEY in agents:
        del agents[LEGACY_LIMIT_KEY]
    agents[LIMIT_KEY] = replacement
    return True


def configure(directory):
    """Return whether config changed; never inspect authentication or history."""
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
            raise ConfigError("Codex config must contain valid UTF-8 TOML; left unchanged") from None

        _check_backup(directory_fd)
        if not _merge_limit(document):
            return False

        contents = tomlkit.dumps(document)
        try:
            tomlkit.parse(contents)
        except tomlkit.exceptions.TOMLKitError:
            raise ConfigError("Cannot safely render Codex agent settings; left unchanged") from None
        staged_name = _stage_file(directory_fd, contents.encode("utf-8"))
        _assert_unchanged(directory, directory_fd, original)
        _retain_first_backup(directory_fd, original)
        # Recheck contents and inode metadata immediately before replacement;
        # this avoids silently overwriting concurrent user edits.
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
    except (OSError, tomlkit.exceptions.TOMLKitError):
        print("Cannot safely update Codex agent limit; no unsafe replacement attempted", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
