"""Repository policy must distinguish merge authority from required PR/CI checks."""
import json
from pathlib import Path
import unittest

ROOT = Path(__file__).resolve().parents[1]


class RepositoryPolicy(unittest.TestCase):
    def test_only_admins_can_bypass_update_restriction_through_pr(self):
        rule = json.loads((ROOT / '.github/rulesets/admin-only.json').read_text())
        self.assertEqual(rule['enforcement'], 'active')
        self.assertEqual(rule['conditions']['ref_name'], {'include':['~DEFAULT_BRANCH'], 'exclude':[]})
        self.assertEqual(rule['bypass_actors'], [{'actor_id':5, 'actor_type':'RepositoryRole', 'bypass_mode':'pull_request'}])
        self.assertEqual([r['type'] for r in rule['rules']], ['update'])

    def test_admins_cannot_bypass_pr_and_ci_rules(self):
        rule = json.loads((ROOT / '.github/rulesets/pr-and-ci.json').read_text())
        self.assertEqual(rule['bypass_actors'], [])
        rules = {r['type']:r for r in rule['rules']}
        self.assertEqual(set(rules), {'pull_request', 'required_status_checks', 'deletion', 'non_fast_forward'})
        self.assertFalse(rules['pull_request']['parameters']['require_extra_approval_for_unattributed_changes'])
        checks = rules['required_status_checks']['parameters']
        self.assertTrue(checks['strict_required_status_checks_policy'])
        self.assertEqual(len(checks['required_status_checks']), 5)
        self.assertTrue(all(r['integration_id']==15368 for r in checks['required_status_checks']))
