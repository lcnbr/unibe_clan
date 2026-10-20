"""Offline schema/invariant regression tests; no network or policy deployment."""

from copy import deepcopy
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location("tailnet_validate", ROOT / "validate.py")
validator = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(validator)


class PolicyTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.canonical = validator.load_json(ROOT / "policy.json")

    def setUp(self):
        self.policy = deepcopy(self.canonical)

    def invalid(self, message=None):
        with self.assertRaises(validator.ValidationError) as caught:
            validator.validate(self.policy)
        if message:
            self.assertIn(message, str(caught.exception))

    def tagged(self, source, users):
        self.policy["ssh"].append({"action": "accept", "src": [source],
                                   "dst": [validator.TAG], "users": users})

    def test_canonical(self):
        validator.validate(self.policy)

    def test_configured_users(self):
        users = sorted({user for rule in self.policy["ssh"] if validator.TAG in rule["dst"]
                        for user in rule["users"]} | {"mercury"})
        validator.validate(self.policy, users)

    def test_configured_unknown_grant(self):
        with self.assertRaisesRegex(validator.ValidationError, "nonexistent"):
            validator.validate(self.policy, ["anders"])

    def test_missing_anders_configured_user(self):
        with self.assertRaisesRegex(validator.ValidationError, "include anders"):
            validator.validate(self.policy, ["lcnbr"])

    def test_invalid_configured_user(self):
        with self.assertRaisesRegex(validator.ValidationError, "invalid configured"):
            validator.validate(self.policy, ["anders", "../root"])

    def test_new_configured_account_requires_anders_denial(self):
        users = sorted({user for rule in self.policy["ssh"] if validator.TAG in rule["dst"]
                        for user in rule["users"]} | {"new-account"})
        with self.assertRaisesRegex(validator.ValidationError, "all other normal accounts"):
            validator.validate(self.policy, users)

    def test_unknown_top_level_semantics(self):
        self.policy["grants"] = []
        self.invalid("unsupported fields")

    def test_unknown_ssh_field(self):
        self.policy["ssh"][0]["checkPeriod"] = "1h"
        self.invalid("unsupported fields")

    def test_unknown_acl_field(self):
        self.policy["acls"][0]["proto"] = "tcp"
        self.invalid("unsupported fields")

    def test_unknown_node_attribute_field(self):
        self.policy["nodeAttrs"][0]["app"] = {}
        self.invalid("unsupported fields")

    def test_unknown_fixture_field(self):
        self.policy["sshTests"][0]["check"] = ["lcnbr"]
        self.invalid("unsupported fields")

    def test_missing_section(self):
        del self.policy["ssh"]
        self.invalid("missing required")

    def test_ssh_check_action_is_unsupported(self):
        self.policy["ssh"][0]["action"] = "check"
        self.invalid("only accept")

    def test_own_device_exception_not_shared_server_access(self):
        self.assertEqual(validator.allowed_users(self.policy, "unlisted@example.com"), set())
        self.assertIn("root", self.policy["ssh"][0]["users"])

    def test_modified_own_device_exception_is_unsupported(self):
        self.policy["ssh"][0]["src"] = ["anyone@example.com"]
        self.invalid("own-device exception")

    def test_new_target_is_not_silently_skipped(self):
        self.policy["ssh"][1]["dst"] = ["tag:other"]
        self.invalid("only tag:itppeach")

    def test_mixed_self_and_tag_target_is_not_silently_skipped(self):
        self.policy["ssh"][0]["dst"].append(validator.TAG)
        self.invalid("only tag:itppeach")

    def test_wildcard_tagged_source_rejected(self):
        self.tagged("*", ["external"])
        self.invalid("named identities")

    def test_members_tagged_source_rejected(self):
        self.tagged("autogroup:members", ["external"])
        self.invalid("named identities")

    def test_unmodeled_group_selector_rejected(self):
        self.tagged("group:students", ["external"])
        self.invalid("named identities")

    def test_domain_glob_is_not_misread_as_named_identity(self):
        self.tagged("*@example.com", ["external"])
        self.invalid("named identities")

    def test_nonroot_on_tagged_server_rejected(self):
        self.tagged("lcnbr@github", ["autogroup:nonroot"])
        self.invalid("explicit Unix users")

    def test_root_tagged_login_forbidden(self):
        self.tagged("lcnbr@github", ["root"])
        self.invalid("privileged login")

    def test_mercury_tagged_login_forbidden(self):
        self.tagged("lcnbr@github", ["mercury"])
        self.invalid("privileged login")

    def test_dummy_named_user_forbidden_even_if_human_might_be_admin(self):
        self.tagged("lcnbr@github", ["codex-dummy-0"])
        self.invalid("administrator-only")

    def test_dummy_billing_role_forbidden(self):
        self.tagged("autogroup:billing-admin", ["codex-dummy-0"])
        self.invalid("named identities")

    def test_dummy_network_role_forbidden(self):
        self.tagged("autogroup:network-admin", ["codex-dummy-0"])
        self.invalid("named identities")

    def test_missing_admin_dummy_grant(self):
        for rule in self.policy["ssh"]:
            if "codex-dummy-0" in rule["users"]:
                rule["users"].remove("codex-dummy-0")
        self.invalid("incorrect dummy access")

    def test_role_matrix(self):
        for role in ("admin", "owner"):
            self.assertEqual(validator.allowed_users(self.policy, "unlisted@example.com", role),
                             validator.DUMMY_USERS)
        for role in ("member", "network-admin", "billing-admin"):
            self.assertEqual(validator.allowed_users(self.policy, "unlisted@example.com", role), set())

    def test_shared_codex_unlisted_identity_forbidden(self):
        self.tagged("unlisted@example.com", ["codex"])
        self.invalid("outside allowlist")

    def test_shared_codex_admin_role_forbidden(self):
        self.tagged("autogroup:admin", ["codex"])
        self.invalid("outside allowlist")

    def test_missing_shared_codex_account(self):
        for rule in self.policy["ssh"]:
            if "codex" in rule["users"]:
                rule["users"].remove("codex")
        self.invalid("accepted users are not granted")

    def test_other_identity_cannot_get_anders(self):
        self.tagged("benruijl@github", ["anders"])
        self.invalid("anders is restricted")

    def test_admin_role_cannot_get_anders(self):
        self.tagged("autogroup:admin", ["anders"])
        self.invalid("anders is restricted")

    def test_owner_role_cannot_get_anders(self):
        self.tagged("autogroup:owner", ["anders"])
        self.invalid("anders is restricted")

    def test_anders_has_own_account_grant(self):
        self.assertEqual(validator.allowed_users(self.policy, validator.ANDERS), {"anders"})
        validator.validate(self.policy)

    def test_lucien_has_anders_grant(self):
        self.assertIn("anders", validator.allowed_users(self.policy, "lcnbr@github"))
        validator.validate(self.policy)

    def test_valentin_has_anders_grant(self):
        self.assertIn("anders", validator.allowed_users(self.policy, "valentin.hirschi@gmail.com"))
        validator.validate(self.policy)

    def remove_anders_grant_and_adjust_fixture(self, source):
        # Regression fixtures alone must not let an edited fixture silently
        # revoke one of the three explicitly required Anders grants.
        self.policy["ssh"] = [
            {**rule, "src": [item for item in rule["src"] if item != source]}
            if "anders" in rule["users"] else rule
            for rule in self.policy["ssh"]
        ]
        self.policy["ssh"] = [rule for rule in self.policy["ssh"] if rule["src"]]
        fixture = next(item for item in self.policy["sshTests"] if item["src"] == source)
        fixture["accept"].remove("anders")
        fixture.setdefault("deny", []).append("anders")

    def test_anders_grant_removal_not_hidden_by_fixture_change(self):
        self.remove_anders_grant_and_adjust_fixture(validator.ANDERS)
        self.invalid()

    def test_lucien_anders_grant_removal_not_hidden_by_fixture_change(self):
        self.remove_anders_grant_and_adjust_fixture("lcnbr@github")
        self.invalid("missing anders grant")

    def test_valentin_anders_grant_removal_not_hidden_by_fixture_change(self):
        self.remove_anders_grant_and_adjust_fixture("valentin.hirschi@gmail.com")
        self.invalid("missing anders grant")

    def test_anders_cannot_get_other_account(self):
        self.tagged(validator.ANDERS, ["external"])
        self.invalid("only use anders")

    def test_anders_rule_missing(self):
        self.policy["ssh"] = [rule for rule in self.policy["ssh"] if validator.ANDERS not in rule["src"]]
        self.invalid()

    def test_personal_grant_regression_caught_by_fixtures(self):
        self.tagged("n.fink@bluewin.ch", ["ben"])
        self.invalid("denied users are granted")

    def test_remove_pasted_cross_account_grant_caught(self):
        for rule in self.policy["ssh"]:
            if rule["src"] == ["benruijl@github"]:
                rule["users"].remove("vhirschi")
        self.invalid("accepted users are not granted")

    def test_missing_fixture(self):
        self.policy["sshTests"].pop()
        self.invalid("missing sources")

    def test_new_personal_identity_needs_fixture(self):
        self.tagged("newperson@example.com", ["external"])
        self.invalid("missing sources")

    def test_incomplete_fixture(self):
        self.policy["sshTests"][0]["deny"].remove("lattice")
        self.invalid("incomplete account coverage")

    def test_fixture_accept_deny_overlap(self):
        self.policy["sshTests"][0]["deny"].append("codex")
        self.invalid("overlapping")

    def test_duplicate_source_fixture(self):
        self.policy["sshTests"].append(deepcopy(self.policy["sshTests"][0]))
        self.invalid("duplicate source fixture")

    def test_group_fixture_not_falsely_modeled(self):
        self.policy["sshTests"][0]["src"] = "autogroup:admin"
        self.invalid("named member identity")

    def test_invalid_fixture_username(self):
        self.policy["sshTests"][0]["deny"].append("../root")
        self.invalid("invalid Unix username")

    def test_duplicate_list_entry(self):
        self.policy["ssh"][1]["users"].append("codex")
        self.invalid("duplicate entries")

    def test_missing_tag_declaration(self):
        self.policy["tagOwners"] = {"tag:other": ["autogroup:admin"]}
        self.invalid("missing tag:itppeach")

    def test_tag_ownership_cannot_be_broad(self):
        self.policy["tagOwners"][validator.TAG] = ["autogroup:members"]
        self.invalid("unsupported owner selector")

    def test_tag_ownership_cannot_be_personal(self):
        self.policy["tagOwners"][validator.TAG] = ["lcnbr@github"]
        self.invalid("ownership must remain administrative")

    def test_undeclared_network_tag(self):
        self.policy["acls"][0]["dst"] = ["tag:missing:22"]
        self.invalid("undeclared tag")

    def test_invalid_network_port(self):
        self.policy["acls"][0]["dst"] = ["*:99999"]
        self.invalid("invalid port")

    def test_network_acl_is_not_forced_unrestricted(self):
        self.policy["acls"][0]["src"] = ["100.64.0.0/10"]
        self.policy["acls"][0]["dst"] = ["tag:itppeach:22"]
        validator.validate(self.policy)

    def test_unknown_node_attribute(self):
        self.policy["nodeAttrs"][0]["attr"] = ["ssh"]
        self.invalid("only the existing funnel")

    def test_malformed_object_is_validation_error(self):
        self.policy["ssh"][0] = []
        self.invalid("expected an object")


class JsonTests(unittest.TestCase):
    def load_text(self, text):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "policy.json"
            path.write_text(text, encoding="utf-8")
            return validator.load_json(path)

    def test_duplicate_keys_rejected(self):
        with self.assertRaisesRegex(validator.ValidationError, "duplicate JSON key"):
            self.load_text('{"ssh": [], "ssh": []}')

    def test_nested_duplicate_keys_rejected(self):
        with self.assertRaisesRegex(validator.ValidationError, "duplicate JSON key"):
            self.load_text('{"ssh": [{"src": [], "src": []}]}')

    def test_nonfinite_numbers_rejected(self):
        for constant in ("NaN", "Infinity", "-Infinity"):
            with self.subTest(constant=constant), self.assertRaises(validator.ValidationError):
                self.load_text('{"value": ' + constant + '}')

    def test_comments_are_not_strict_json(self):
        with self.assertRaises(validator.ValidationError):
            self.load_text('{/* comment */ "ssh": []}')

    def test_valid_json(self):
        self.assertEqual(self.load_text(json.dumps({"ssh": []})), {"ssh": []})

    def test_missing_file(self):
        with self.assertRaises(validator.ValidationError):
            validator.load_json("/path/that/does/not/exist/policy.json")


if __name__ == "__main__":
    unittest.main()
