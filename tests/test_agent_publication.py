"""Release publication tests never contact GitHub."""
import json
import pathlib
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "scripts"))
import publish_agent_release as m

REV = "a" * 40
TAG = "agent-v0.2.0-preview.171.1"


class AgentPublication(unittest.TestCase):
    def test_stale_master(self):
        with patch.object(m, "current_master", return_value="b" * 40):
            with self.assertRaisesRegex(RuntimeError, "Stale master"):
                m.master_guard(REV)

    def test_complete_draft(self):
        assets = {name: 42 for name in m.NAMES}
        view = {"tagName": TAG, "isDraft": True, "isPrerelease": True,
                "targetCommitish": REV,
                "assets": [{"name": k, "size": v} for k, v in assets.items()]}
        m.verify_view(view, TAG, assets, True)
        with self.assertRaisesRegex(RuntimeError, "identity"):
            m.verify_view(view, TAG, assets, False)
        view["assets"].pop()
        with self.assertRaisesRegex(RuntimeError, "Incomplete"):
            m.verify_view(view, TAG, assets, True)

    def test_stable_release_category(self):
        tag = "agent-v0.2.1"
        assets = {name: 42 for name in m.NAMES}
        view = {"tagName": tag, "isDraft": False, "isPrerelease": False,
                "targetCommitish": REV,
                "assets": [{"name": k, "size": v} for k, v in assets.items()]}
        m.verify_view(view, tag, assets, False)
        view["isPrerelease"] = True
        with self.assertRaisesRegex(RuntimeError, "identity"):
            m.verify_view(view, tag, assets, False)

    def test_tag_must_match_revision(self):
        value = {"ref": "refs/tags/" + TAG, "object": {"type": "commit", "sha": REV}}
        with patch.object(m, "gh", return_value=json.dumps(value)):
            m.verify_tag(TAG, REV)
        value["object"]["sha"] = "b" * 40
        with patch.object(m, "gh", return_value=json.dumps(value)):
            with self.assertRaisesRegex(RuntimeError, "tested commit"):
                m.verify_tag(TAG, REV)


if __name__ == "__main__":
    unittest.main()
