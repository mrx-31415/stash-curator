import re
from collections import Counter
from pathlib import Path

PLUGIN = Path(__file__).resolve().parents[2] / "plugin" / "stash-curator.js"


def test_plugin_functions_are_declared_once():
    """A second function declaration in the plugin's scope silently replaces the first.

    The plugin is one outer function; its own declarations sit at two spaces.
    (Duplicate const/let declarations already fail `node --check`.)
    """
    names = re.findall(
        r"^  (?:async )?function\*?\s*([A-Za-z0-9_$]+)\s*\(", PLUGIN.read_text(), re.M
    )
    assert names, "no plugin-scope functions found: has the file's layout changed?"
    assert [name for name, count in Counter(names).items() if count > 1] == []
