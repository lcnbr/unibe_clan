#!/usr/bin/env python3
"""Synthetic, private fixtures only; accepts a separate Nix-store helper path."""

import contextlib
import importlib.util
import io
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import tomllib
import unittest
from unittest import mock


sys.dont_write_bytecode = True


helper_path = (
    Path(sys.argv.pop(1))
    if len(sys.argv) > 1 and not sys.argv[1].startswith("-")
    else Path(__file__).resolve().parent.parent / "configure-context-size.py"
)
spec = importlib.util.spec_from_file_location("configure_context_size", helper_path)
helper = importlib.util.module_from_spec(spec)
spec.loader.exec_module(helper)


class ContextSettingsTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="codex-context-tests-")
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.directory = self.root / ".codex"
        self.config = self.directory / helper.CONFIG_NAME
        self.backup = self.directory / helper.BACKUP_NAME

    def existing(self, contents, mode=0o600):
        self.directory.mkdir(mode=0o700)
        self.config.write_bytes(contents.encode("utf-8") if isinstance(contents, str) else contents)
        self.config.chmod(mode)
        return self.config.read_bytes()

    def parsed(self):
        return tomllib.loads(self.config.read_text(encoding="utf-8"))

    def assert_context(self):
        settings = self.parsed()
        for key, value in helper.CONTEXT_SETTINGS.items():
            self.assertEqual(settings[key], value)
            self.assertIs(type(settings[key]), int)

    def assert_rejected(self):
        with self.assertRaises(helper.ConfigError):
            helper.configure(self.directory)

    def assert_no_staging_files(self):
        self.assertEqual(list(self.directory.glob(".config.toml.context-size-*")), [])

    def test_missing_configuration_is_private_mutable_and_has_no_backup(self):
        self.assertTrue(helper.configure(self.directory))
        self.assert_context()
        self.assertEqual(stat.S_IMODE(self.directory.stat().st_mode), 0o700)
        self.assertEqual(stat.S_IMODE(self.config.stat().st_mode), 0o600)
        self.assertFalse(self.config.is_symlink())
        self.assertFalse(self.backup.exists())
        self.assert_no_staging_files()

    def test_existing_empty_configuration_gets_a_private_exact_backup(self):
        original = self.existing("", mode=0o644)
        self.assertTrue(helper.configure(self.directory))
        self.assert_context()
        self.assertEqual(self.backup.read_bytes(), original)
        self.assertEqual(stat.S_IMODE(self.backup.stat().st_mode), 0o600)
        self.assertEqual(stat.S_IMODE(self.config.stat().st_mode), 0o600)

    def test_preserves_models_comments_profiles_tables_and_multiline_strings(self):
        original = self.existing('''# Account preferences stay writable.
model = "gpt-6-astra" # Keep the model comment.
model_context_window = 272_000 # Preserve context commentary.
model_auto_compact_token_limit = 245_000 # Preserve compaction commentary.
approval_policy = "on-request"
literal_note = ''' + "'''first line\nmodel_context_window = 17\nlast line'''" + '''
note = """second note
model_auto_compact_token_limit = 19
"""

[profiles.small]
model = "different-model"
model_context_window = 8192
model_auto_compact_token_limit = 7000

[projects."/synthetic/project"]
trust_level = "trusted" # Preserve project preference.

[features]
code_mode_host = true

[mcp_servers.synthetic]
command = "example"
args = ["--no-secret", "fixture"]
''')
        expected = tomllib.loads(original.decode())
        self.assertTrue(helper.configure(self.directory))
        actual = self.parsed()
        self.assert_context()
        for key in helper.CONTEXT_SETTINGS:
            expected.pop(key)
            actual.pop(key)
        self.assertEqual(actual, expected)
        output = self.config.read_text()
        for comment in (
            "# Account preferences stay writable.",
            "# Keep the model comment.",
            "# Preserve context commentary.",
            "# Preserve compaction commentary.",
            "# Preserve project preference.",
        ):
            self.assertIn(comment, output)
        self.assertIn("model_context_window = 17", output)
        self.assertIn("model_auto_compact_token_limit = 19", output)
        self.assertEqual(self.backup.read_bytes(), original)

    def test_adds_keys_at_top_level_not_inside_last_table(self):
        self.existing('''# Existing configuration without these keys.
model = "gpt-6-astra"
[profiles.special]
model_context_window = 7000
[features]
code_mode_host = true
''')
        helper.configure(self.directory)
        self.assert_context()
        self.assertEqual(self.parsed()["profiles"]["special"]["model_context_window"], 7000)
        self.assertEqual(self.parsed()["features"], {"code_mode_host": True})

    def test_table_only_configuration_gets_top_level_keys(self):
        self.existing('[features]\ncode_mode_host = true\n')
        helper.configure(self.directory)
        self.assert_context()
        self.assertEqual(self.parsed()["features"], {"code_mode_host": True})

    def test_equal_floats_are_replaced_with_schema_valid_integers(self):
        self.existing("model_context_window = 1000000.0\nmodel_auto_compact_token_limit = 900000.0\n")
        helper.configure(self.directory)
        self.assert_context()

    def test_repeated_activation_does_not_rewrite_config_or_backup(self):
        self.existing('model = "gpt-6-astra"\n')
        helper.configure(self.directory)
        config_stat = helper._identity(self.config.stat())
        backup_stat = helper._identity(self.backup.stat())
        contents = self.config.read_bytes()
        self.assertFalse(helper.configure(self.directory))
        self.assertEqual(helper._identity(self.config.stat()), config_stat)
        self.assertEqual(helper._identity(self.backup.stat()), backup_stat)
        self.assertEqual(self.config.read_bytes(), contents)

    def test_already_matching_configuration_needs_no_backup(self):
        original = self.existing("model_context_window = 1000000\nmodel_auto_compact_token_limit = 900000\n")
        original_stat = helper._identity(self.config.stat())
        self.assertFalse(helper.configure(self.directory))
        self.assertEqual(helper._identity(self.config.stat()), original_stat)
        self.assertEqual(self.config.read_bytes(), original)
        self.assertFalse(self.backup.exists())

    def test_later_changes_retain_the_first_backup(self):
        original = self.existing('model = "first-model"\n')
        helper.configure(self.directory)
        backup_stat = helper._identity(self.backup.stat())
        self.config.write_text('model = "new-user-choice"\nmodel_context_window = 42\n')
        helper.configure(self.directory)
        self.assertEqual(self.backup.read_bytes(), original)
        self.assertEqual(helper._identity(self.backup.stat()), backup_stat)
        self.assertEqual(self.parsed()["model"], "new-user-choice")
        self.assert_context()

    def test_invalid_toml_and_utf8_are_untouched_without_backup_or_content_logs(self):
        invalid = (
            b'private_sentinel = "unfinished',
            b"duplicate = 1\nduplicate = 2\n",
            b"[broken\nprivate_sentinel = 1\n",
            b"private_sentinel = \xff\n",
        )
        self.directory.mkdir(mode=0o700)
        for contents in invalid:
            with self.subTest(contents=contents):
                self.config.write_bytes(contents)
                old_stat = helper._identity(self.config.stat())
                self.assert_rejected()
                self.assertEqual(self.config.read_bytes(), contents)
                self.assertEqual(helper._identity(self.config.stat()), old_stat)
                self.assertFalse(self.backup.exists())
                result = subprocess.run(
                    [sys.executable, str(helper_path), str(self.directory)],
                    text=True, capture_output=True, check=False,
                )
                self.assertEqual(result.returncode, 1)
                self.assertEqual(result.stdout, "")
                self.assertNotIn("private_sentinel", result.stderr)
                self.assertNotIn(str(self.directory), result.stderr)
                self.assert_no_staging_files()

    def test_settings_directory_symlink_is_rejected(self):
        target = self.root / "real-directory"
        target.mkdir()
        self.directory.symlink_to(target, target_is_directory=True)
        self.assert_rejected()
        self.assertEqual(list(target.iterdir()), [])
        self.assertTrue(self.directory.is_symlink())

    def test_non_directory_settings_path_is_rejected(self):
        self.directory.write_text("preserve-file")
        self.assert_rejected()
        self.assertEqual(self.directory.read_text(), "preserve-file")

    def test_config_symlink_and_nonregular_config_are_rejected(self):
        self.directory.mkdir(mode=0o700)
        target = self.root / "config-target"
        target.write_text('model = "unchanged"\n')
        self.config.symlink_to(target)
        self.assert_rejected()
        self.assertTrue(self.config.is_symlink())
        self.assertEqual(target.read_text(), 'model = "unchanged"\n')
        self.config.unlink()
        self.config.mkdir()
        self.assert_rejected()
        self.assertTrue(self.config.is_dir())
        self.assertFalse(self.backup.exists())

    def test_backup_symlink_directory_or_public_file_are_rejected(self):
        original = self.existing('model = "preserved"\n')
        target = self.root / "backup-target"
        target.write_text("unchanged backup target")
        self.backup.symlink_to(target)
        self.assert_rejected()
        self.assertEqual(target.read_text(), "unchanged backup target")
        self.assertTrue(self.backup.is_symlink())
        self.backup.unlink()
        self.backup.mkdir()
        self.assert_rejected()
        self.assertTrue(self.backup.is_dir())
        self.backup.rmdir()
        self.backup.write_text("keep existing backup")
        self.backup.chmod(0o644)
        self.assert_rejected()
        self.assertEqual(self.backup.read_text(), "keep existing backup")
        self.assertEqual(self.config.read_bytes(), original)
        self.assert_no_staging_files()

    def test_unsafe_backup_is_rejected_even_for_matching_settings(self):
        original = self.existing("model_context_window = 1000000\nmodel_auto_compact_token_limit = 900000\n")
        self.backup.symlink_to(self.root / "missing-backup-target")
        self.assert_rejected()
        self.assertEqual(self.config.read_bytes(), original)
        self.assertTrue(self.backup.is_symlink())

    def test_owned_file_checks_reject_foreign_owners(self):
        metadata = self.root.stat()
        with mock.patch.object(helper.os, "geteuid", return_value=metadata.st_uid + 1):
            with self.assertRaises(helper.ConfigError):
                helper._owned_regular(metadata, "test file")
            self.directory.mkdir()
            self.assert_rejected()

    def test_concurrent_content_edit_is_not_overwritten(self):
        self.existing('model = "initial"\n')
        edited = b'model = "concurrent-user-edit"\n'
        stage_file = helper._stage_file

        def edit_after_staging(directory_fd, contents):
            staged = stage_file(directory_fd, contents)
            self.config.write_bytes(edited)
            return staged

        with mock.patch.object(helper, "_stage_file", side_effect=edit_after_staging):
            self.assert_rejected()
        self.assertEqual(self.config.read_bytes(), edited)
        self.assertFalse(self.backup.exists())
        self.assert_no_staging_files()

    def test_concurrent_inode_replacement_is_not_overwritten(self):
        original = self.existing('model = "initial"\n')
        stage_file = helper._stage_file

        def replace_after_staging(directory_fd, contents):
            staged = stage_file(directory_fd, contents)
            replacement = self.directory / "concurrent-replacement"
            replacement.write_bytes(original)
            replacement.chmod(0o600)
            replacement.replace(self.config)
            return staged

        with mock.patch.object(helper, "_stage_file", side_effect=replace_after_staging):
            self.assert_rejected()
        self.assertEqual(self.config.read_bytes(), original)
        self.assertFalse(self.backup.exists())
        self.assert_no_staging_files()

    def test_config_created_concurrently_is_not_overwritten(self):
        stage_file = helper._stage_file
        edited = b'model = "created-concurrently"\n'

        def create_after_staging(directory_fd, contents):
            staged = stage_file(directory_fd, contents)
            self.config.write_bytes(edited)
            return staged

        with mock.patch.object(helper, "_stage_file", side_effect=create_after_staging):
            self.assert_rejected()
        self.assertEqual(self.config.read_bytes(), edited)
        self.assertFalse(self.backup.exists())
        self.assert_no_staging_files()

    def test_edit_during_backup_creation_is_caught_by_final_check(self):
        original = self.existing('model = "initial"\n')
        edited = b'model = "edited-during-backup"\n'
        retain_backup = helper._retain_first_backup

        def edit_after_backup(directory_fd, snapshot):
            retain_backup(directory_fd, snapshot)
            self.config.write_bytes(edited)

        with mock.patch.object(helper, "_retain_first_backup", side_effect=edit_after_backup):
            self.assert_rejected()
        self.assertEqual(self.config.read_bytes(), edited)
        self.assertEqual(self.backup.read_bytes(), original)
        self.assert_no_staging_files()

    def test_authentication_sessions_and_model_cache_are_never_changed(self):
        self.existing('model = "gpt-6-astra"\n')
        paths = (
            self.directory / "auth.json",
            self.directory / "models_cache.json",
            self.directory / "sessions.jsonl",
            self.directory / "history.sqlite",
        )
        for path in paths:
            path.write_bytes(b"synthetic-untouched-sentinel")
            path.chmod(0o600)
        snapshots = {path: (path.read_bytes(), helper._identity(path.stat())) for path in paths}
        helper.configure(self.directory)
        self.assertEqual({path: (path.read_bytes(), helper._identity(path.stat())) for path in paths}, snapshots)

    def test_invalid_invocation_and_io_errors_have_content_free_diagnostics(self):
        for arguments in ([], [str(self.directory), "extra"]):
            output = io.StringIO()
            with contextlib.redirect_stderr(output):
                self.assertEqual(helper.main(arguments), 1)
            self.assertNotIn(str(self.directory), output.getvalue())
        self.assertFalse(self.directory.exists())
        output = io.StringIO()
        with mock.patch.object(helper, "configure", side_effect=OSError("private-sentinel-content")):
            with contextlib.redirect_stderr(output):
                self.assertEqual(helper.main([str(self.directory)]), 1)
        self.assertNotIn("private-sentinel-content", output.getvalue())


if __name__ == "__main__":
    unittest.main()
