#!/usr/bin/env python3
"""Private synthetic fixtures only; accepts a separate Nix-store helper path."""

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
    else Path(__file__).resolve().parent.parent / "configure-agent-limit.py"
)
spec = importlib.util.spec_from_file_location("configure_agent_limit", helper_path)
helper = importlib.util.module_from_spec(spec)
spec.loader.exec_module(helper)


class AgentLimitTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="codex-agent-limit-tests-")
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.directory = self.root / ".codex"
        self.config = self.directory / helper.CONFIG_NAME
        self.backup = self.directory / helper.BACKUP_NAME

    def existing(self, contents, mode=0o600):
        self.directory.mkdir(mode=0o700)
        self.config.write_bytes(contents.encode() if isinstance(contents, str) else contents)
        self.config.chmod(mode)
        return self.config.read_bytes()

    def parsed(self):
        return tomllib.loads(self.config.read_text(encoding="utf-8"))

    def assert_limit(self):
        agents = self.parsed()["agents"]
        self.assertIs(type(agents[helper.LIMIT_KEY]), int)
        self.assertEqual(agents[helper.LIMIT_KEY], 12)
        self.assertNotIn(helper.LEGACY_LIMIT_KEY, agents)

    def assert_rejected(self):
        with self.assertRaises(helper.ConfigError):
            helper.configure(self.directory)

    def assert_no_staging_files(self):
        self.assertEqual(list(self.directory.glob(".config.toml.agent-limit-*")), [])

    def test_missing_configuration_is_private_and_mutable_without_backup(self):
        self.assertTrue(helper.configure(self.directory))
        self.assert_limit()
        self.assertEqual(stat.S_IMODE(self.directory.stat().st_mode), 0o700)
        self.assertEqual(stat.S_IMODE(self.config.stat().st_mode), 0o600)
        self.assertFalse(self.config.is_symlink())
        self.assertFalse(self.backup.exists())
        self.assert_no_staging_files()

    def test_empty_configuration_gets_exact_private_backup(self):
        original = self.existing("", mode=0o644)
        self.assertTrue(helper.configure(self.directory))
        self.assert_limit()
        self.assertEqual(self.backup.read_bytes(), original)
        for path in (self.config, self.backup):
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)

    def test_preserves_comments_models_features_roles_profiles_and_strings(self):
        original = self.existing('''# Account preferences remain writable.
model = "synthetic-model" # Model comment.
model_context_window = 1000000
note = """[agents]
max_threads = 99
"""
[agents]
max_concurrent_threads_per_session = 6 # Limit comment.
max_depth = 4
[agents.reviewer]
description = "Synthetic reviewer"
config_file = "reviewer.toml"
[profiles.special.agents]
max_threads = 3
[features]
multi_agent = false # Keep this disabled.
code_mode_host = true
[mcp_servers.example]
command = "synthetic-command"
args = ["fixture"]
''')
        expected = tomllib.loads(original.decode())
        expected["agents"][helper.LIMIT_KEY] = 12
        self.assertTrue(helper.configure(self.directory))
        self.assertEqual(self.parsed(), expected)
        for comment in (
            "# Account preferences remain writable.", "# Model comment.",
            "# Limit comment.", "# Keep this disabled.",
        ):
            self.assertIn(comment, self.config.read_text())
        self.assertEqual(self.backup.read_bytes(), original)
        self.assert_limit()

    def test_missing_agent_table_is_not_added_inside_last_table(self):
        self.existing('[features]\nmulti_agent = false\n[agents.reviewer]\nconfig_file = "x.toml"\n')
        helper.configure(self.directory)
        self.assert_limit()
        self.assertEqual(self.parsed()["features"], {"multi_agent": False})
        self.assertEqual(self.parsed()["agents"]["reviewer"], {"config_file": "x.toml"})

    def test_inline_table_is_preserved(self):
        self.existing('agents = { max_threads = 4, max_depth = 3, reviewer = { config_file = "r.toml" } } # Inline comment.\n')
        helper.configure(self.directory)
        self.assert_limit()
        self.assertEqual(self.parsed()["agents"]["reviewer"], {"config_file": "r.toml"})
        self.assertEqual(self.parsed()["agents"]["max_depth"], 3)
        self.assertIn("# Inline comment.", self.config.read_text())
        self.assertIn("agents = {", self.config.read_text())

    def test_inline_variants_preserve_every_unrelated_value(self):
        self.directory.mkdir(mode=0o700)
        for contents in (
            'agents = {}\n',
            'agents = { max_threads = 6 }\n',
            'agents = { max_concurrent_threads_per_session = 6 }\n',
            'agents = { max_threads = 4, max_concurrent_threads_per_session = 8, max_depth = 3 }\n',
            'agents = { reviewer.config_file = "role.toml", max_threads = 6 }\n',
            'agents = { reviewer = { description = "role", config_file = "role.toml" } }\n',
        ):
            with self.subTest(contents=contents):
                self.config.write_text(contents)
                expected = tomllib.loads(contents)
                expected["agents"].pop(helper.LEGACY_LIMIT_KEY, None)
                expected["agents"][helper.LIMIT_KEY] = 12
                helper.configure(self.directory)
                self.assertEqual(self.parsed(), expected)
                self.assert_limit()

    def test_dotted_agent_keys_and_roles_are_preserved(self):
        self.existing('agents.max_threads = 6 # Legacy limit.\nagents.reviewer.config_file = "review.toml"\nagents.max_depth = 3\n')
        helper.configure(self.directory)
        self.assert_limit()
        self.assertEqual(self.parsed()["agents"]["reviewer"]["config_file"], "review.toml")
        self.assertEqual(self.parsed()["agents"]["max_depth"], 3)
        self.assertIn("# Legacy limit.", self.config.read_text())

    def test_out_of_order_agent_tables_preserve_all_roles(self):
        self.existing('''[agents.reviewer]
config_file = "review.toml"
[features]
multi_agent = true
[agents]
max_threads = 6
max_depth = 2
[agents.explorer]
config_file = "explore.toml"
''')
        helper.configure(self.directory)
        self.assert_limit()
        self.assertEqual(self.parsed()["agents"]["reviewer"]["config_file"], "review.toml")
        self.assertEqual(self.parsed()["agents"]["explorer"]["config_file"], "explore.toml")
        self.assertEqual(self.parsed()["agents"]["max_depth"], 2)
        self.assertEqual(self.parsed()["features"], {"multi_agent": True})

    def test_out_of_order_legacy_only_table_is_safely_replaced(self):
        self.existing('''[agents.reviewer]
config_file = "review.toml"
[features]
multi_agent = false
[agents]
max_threads = 6 # Legacy-only parent table.
''')
        helper.configure(self.directory)
        self.assert_limit()
        self.assertEqual(self.parsed()["agents"]["reviewer"], {"config_file": "review.toml"})
        self.assertEqual(self.parsed()["features"], {"multi_agent": False})
        self.assertIn("# Legacy-only parent table.", self.config.read_text())

    def test_legacy_limit_comment_survives_canonicalization(self):
        self.existing('[agents]\nmax_threads = 6 # Previously selected limit.\n')
        helper.configure(self.directory)
        self.assert_limit()
        self.assertIn("# Previously selected limit.", self.config.read_text())

    def test_both_aliases_are_deduplicated_even_when_already_twelve(self):
        self.existing('[agents]\nmax_threads = 12\nmax_concurrent_threads_per_session = 12 # Canonical comment.\n')
        self.assertTrue(helper.configure(self.directory))
        self.assert_limit()
        self.assertIn("# Canonical comment.", self.config.read_text())

    def test_different_alias_values_are_replaced_with_one_limit(self):
        self.existing('[agents]\nmax_threads = 4\nmax_concurrent_threads_per_session = 8\n')
        helper.configure(self.directory)
        self.assert_limit()

    def test_noninteger_limits_are_repaired_to_schema_valid_integer(self):
        self.directory.mkdir(mode=0o700)
        for key in (helper.LIMIT_KEY, helper.LEGACY_LIMIT_KEY):
            for value in ("12.0", "true", '"12"', "false", "-4", "0"):
                with self.subTest(key=key, value=value):
                    self.config.write_text(f"[agents]\n{key} = {value}\n")
                    self.assertTrue(helper.configure(self.directory))
                    self.assert_limit()

    def test_non_table_agents_are_rejected_untouched(self):
        self.directory.mkdir(mode=0o700)
        for value in ('"private-sentinel"', "false", "12", "12.0", "[]", "[{}]"):
            with self.subTest(value=value):
                original = f"agents = {value}\n".encode()
                self.config.write_bytes(original)
                original_stat = helper._identity(self.config.stat())
                self.assert_rejected()
                self.assertEqual(self.config.read_bytes(), original)
                self.assertEqual(helper._identity(self.config.stat()), original_stat)
                self.assertFalse(self.backup.exists())
                self.assert_no_staging_files()

    def test_agent_array_of_tables_is_rejected_untouched(self):
        original = self.existing('[[agents]]\nprivate_sentinel = "unchanged"\n')
        self.assert_rejected()
        self.assertEqual(self.config.read_bytes(), original)
        self.assertFalse(self.backup.exists())

    def test_absent_features_remain_absent(self):
        self.existing('model = "synthetic-model"\n')
        helper.configure(self.directory)
        self.assertNotIn("features", self.parsed())

    def test_repeated_activation_does_not_rewrite_config_or_first_backup(self):
        self.existing('model = "first-model"\n')
        helper.configure(self.directory)
        config_stat = helper._identity(self.config.stat())
        backup_stat = helper._identity(self.backup.stat())
        contents = self.config.read_bytes()
        self.assertFalse(helper.configure(self.directory))
        self.assertEqual(helper._identity(self.config.stat()), config_stat)
        self.assertEqual(helper._identity(self.backup.stat()), backup_stat)
        self.assertEqual(self.config.read_bytes(), contents)

    def test_matching_settings_need_no_backup_or_permission_change(self):
        original = self.existing('[agents]\nmax_concurrent_threads_per_session = 12\n', mode=0o640)
        original_stat = helper._identity(self.config.stat())
        self.assertFalse(helper.configure(self.directory))
        self.assertEqual(helper._identity(self.config.stat()), original_stat)
        self.assertEqual(self.config.read_bytes(), original)
        self.assertFalse(self.backup.exists())

    def test_matching_inline_and_dotted_limits_are_byte_identical(self):
        self.directory.mkdir(mode=0o700)
        for contents in (
            b'agents = { max_concurrent_threads_per_session = 12 } # Keep formatting.\n',
            b'agents.max_concurrent_threads_per_session = 12 # Keep dotted form.\n',
        ):
            with self.subTest(contents=contents):
                self.config.write_bytes(contents)
                original_stat = helper._identity(self.config.stat())
                self.assertFalse(helper.configure(self.directory))
                self.assertEqual(self.config.read_bytes(), contents)
                self.assertEqual(helper._identity(self.config.stat()), original_stat)
                self.assertFalse(self.backup.exists())

    def test_later_changes_keep_the_first_exact_backup(self):
        original = self.existing('model = "first-model"\n')
        helper.configure(self.directory)
        backup_stat = helper._identity(self.backup.stat())
        self.config.write_text('model = "new-user-choice"\n[agents]\nmax_threads = 3\n')
        helper.configure(self.directory)
        self.assertEqual(self.backup.read_bytes(), original)
        self.assertEqual(helper._identity(self.backup.stat()), backup_stat)
        self.assertEqual(self.parsed()["model"], "new-user-choice")
        self.assert_limit()

    def test_invalid_toml_utf8_and_duplicate_keys_are_private_failures(self):
        self.directory.mkdir(mode=0o700)
        for contents in (
            b'private_sentinel = "unfinished',
            b"duplicate = 1\nduplicate = 2\n",
            b"[broken\nprivate_sentinel = 1\n",
            b"private_sentinel = \xff\n",
        ):
            with self.subTest(contents=contents):
                self.config.write_bytes(contents)
                original_stat = helper._identity(self.config.stat())
                self.assert_rejected()
                self.assertEqual(self.config.read_bytes(), contents)
                self.assertEqual(helper._identity(self.config.stat()), original_stat)
                result = subprocess.run(
                    [sys.executable, str(helper_path), str(self.directory)],
                    text=True, capture_output=True, check=False,
                )
                self.assertEqual(result.returncode, 1)
                self.assertEqual(result.stdout, "")
                self.assertNotIn("private_sentinel", result.stderr)
                self.assertNotIn(str(self.directory), result.stderr)
                self.assertFalse(self.backup.exists())
                self.assert_no_staging_files()

    def test_directory_symlink_and_non_directory_are_rejected(self):
        target = self.root / "real-directory"
        target.mkdir()
        self.directory.symlink_to(target, target_is_directory=True)
        self.assert_rejected()
        self.assertEqual(list(target.iterdir()), [])
        self.directory.unlink()
        self.directory.write_text("preserve-file")
        self.assert_rejected()
        self.assertEqual(self.directory.read_text(), "preserve-file")

    def test_config_symlink_directory_and_fifo_are_rejected(self):
        self.directory.mkdir(mode=0o700)
        target = self.root / "config-target"
        target.write_text('model = "unchanged"\n')
        self.config.symlink_to(target)
        self.assert_rejected()
        self.assertEqual(target.read_text(), 'model = "unchanged"\n')
        self.config.unlink()
        self.config.mkdir()
        self.assert_rejected()
        self.config.rmdir()
        os.mkfifo(self.config)
        self.assert_rejected()
        self.assertFalse(self.backup.exists())

    def test_backup_symlink_directory_and_public_file_are_rejected(self):
        original = self.existing('model = "preserved"\n')
        target = self.root / "backup-target"
        target.write_text("untouched backup target")
        self.backup.symlink_to(target)
        self.assert_rejected()
        self.assertEqual(target.read_text(), "untouched backup target")
        self.backup.unlink()
        self.backup.mkdir()
        self.assert_rejected()
        self.backup.rmdir()
        self.backup.write_text("retain existing backup")
        self.backup.chmod(0o644)
        self.assert_rejected()
        self.assertEqual(self.config.read_bytes(), original)
        self.assert_no_staging_files()

    def test_unsafe_backup_rejected_even_when_limit_matches(self):
        original = self.existing('[agents]\nmax_concurrent_threads_per_session = 12\n')
        self.backup.symlink_to(self.root / "missing-backup-target")
        self.assert_rejected()
        self.assertEqual(self.config.read_bytes(), original)

    def test_foreign_owners_are_rejected(self):
        self.existing('model = "untouched"\n')
        metadata = self.config.stat()
        with mock.patch.object(helper.os, "geteuid", return_value=metadata.st_uid + 1):
            with self.assertRaises(helper.ConfigError):
                helper._owned_regular(metadata, "synthetic regular file")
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

    def test_concurrent_same_content_inode_replacement_is_not_overwritten(self):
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

    def test_concurrently_created_config_is_not_overwritten(self):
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

    def test_concurrent_edit_during_backup_creation_is_caught(self):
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

    def test_concurrent_directory_replacement_is_not_modified(self):
        original = self.existing('model = "initial"\n')
        stage_file = helper._stage_file
        old_directory = self.root / "original-codex"

        def replace_directory_after_staging(directory_fd, contents):
            staged = stage_file(directory_fd, contents)
            self.directory.rename(old_directory)
            self.directory.mkdir(mode=0o700)
            self.config.write_text('model = "replacement-directory"\n')
            return staged

        with mock.patch.object(helper, "_stage_file", side_effect=replace_directory_after_staging):
            self.assert_rejected()
        self.assertEqual((old_directory / helper.CONFIG_NAME).read_bytes(), original)
        self.assertEqual(self.config.read_text(), 'model = "replacement-directory"\n')
        self.assertEqual(list(old_directory.glob(".config.toml.agent-limit-*")), [])
        self.assertFalse(self.backup.exists())

    def test_authentication_history_sessions_and_model_cache_are_untouched(self):
        self.existing('model = "synthetic-model"\n')
        paths = [self.directory / name for name in (
            "auth.json", "models_cache.json", "sessions.jsonl", "history.sqlite",
        )]
        for path in paths:
            path.write_bytes(b"synthetic-untouched-sentinel")
            path.chmod(0o600)
        snapshots = {path: (path.read_bytes(), helper._identity(path.stat())) for path in paths}
        helper.configure(self.directory)
        self.assertEqual({path: (path.read_bytes(), helper._identity(path.stat())) for path in paths}, snapshots)

    def test_failed_atomic_replacement_leaves_original_and_private_backup(self):
        original = self.existing('model = "synthetic-model"\n')
        with mock.patch.object(helper.os, "replace", side_effect=OSError("synthetic-failure")):
            with self.assertRaises(OSError):
                helper.configure(self.directory)
        self.assertEqual(self.config.read_bytes(), original)
        self.assertEqual(self.backup.read_bytes(), original)
        self.assertEqual(stat.S_IMODE(self.backup.stat().st_mode), 0o600)
        self.assert_no_staging_files()

    def test_bad_invocation_and_io_errors_have_content_free_diagnostics(self):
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
