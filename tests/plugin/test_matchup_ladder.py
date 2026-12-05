import subprocess
from pathlib import Path


def test_matchup_ladder():
    subprocess.run(
        ["node", str(Path(__file__).with_suffix(".cjs"))],
        check=True,
        capture_output=True,
        text=True,
    )


def test_placed_means_the_same_to_the_page_and_the_picker():
    """The progress boxes and the pair picker share one rule for placed."""
    import re

    root = Path(__file__).resolve().parents[2]
    plugin = (root / "plugin" / "stash-curator.js").read_text()
    core = (root / "core" / "performermatchup.go").read_text()

    def number(pattern, text):
        found = re.search(pattern, text)
        assert found, pattern
        return float(found.group(1))

    assert number(r"const MATCHUP_PLACED_ANSWERS = ([\d.]+);", plugin) == number(
        r"performerMatchupPlacedAnswers\s*=\s*([\d.]+)", core
    )
    assert number(r"const MATCHUP_SETTLED_BY_VIEWING = ([\d.]+);", plugin) == number(
        r"performerMatchupSettledByViewing\s*=\s*([\d.]+)", core
    )
