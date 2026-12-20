import importlib.util
import os
import subprocess
import sys
from pathlib import Path
from types import SimpleNamespace

import pytest

LAUNCHER = Path(__file__).parents[2] / "plugin" / "launcher.py"


def _load_launcher():
    spec = importlib.util.spec_from_file_location("curator_launcher", LAUNCHER)
    assert spec and spec.loader
    launcher = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(launcher)
    return launcher


@pytest.mark.parametrize(
    ("platform", "machine", "environ", "expected"),
    [
        ("linux", "x86_64", {}, "curator-core-linux-amd64"),
        ("linux", "aarch64", {}, "curator-core-linux-arm64"),
        ("darwin", "arm64", {}, "curator-core-darwin-arm64"),
        ("darwin", "x86_64", {}, "curator-core-darwin-amd64"),
        ("win32", None, {"PROCESSOR_ARCHITECTURE": "AMD64"}, "curator-core-windows-amd64.exe"),
        (
            "win32",
            None,
            {"PROCESSOR_ARCHITECTURE": "x86", "PROCESSOR_ARCHITEW6432": "AMD64"},
            "curator-core-windows-amd64.exe",
        ),
    ],
)
def test_launcher_names_every_shipped_binary(
    monkeypatch: pytest.MonkeyPatch,
    platform: str,
    machine: str | None,
    environ: dict[str, str],
    expected: str,
) -> None:
    # The launcher avoids the platform module to keep Python startup cheap,
    # so its os/sys detection must still match build_plugin.py's names.
    launcher = _load_launcher()
    monkeypatch.setattr(sys, "platform", platform)
    for name in ("PROCESSOR_ARCHITECTURE", "PROCESSOR_ARCHITEW6432"):
        monkeypatch.delenv(name, raising=False)
    for name, value in environ.items():
        monkeypatch.setenv(name, value)
    if machine is not None:
        monkeypatch.setattr(os, "uname", lambda: SimpleNamespace(machine=machine))
    assert launcher._binary_name() == expected


@pytest.mark.parametrize(
    "arg",
    [
        r"C:\Users\Jane Doe\.stash\plugins\stash-curator",
        r"C:\Users\Jane\.stash\plugins\stash-curator",
        r"C:\Program Files\Stash\plugins\stash curator\\",
        "tab\there",
        'say "hi"',
        r'back\\"slash',
        "",
        "plain",
    ],
)
def test_windows_quoting_matches_list2cmdline(arg: str) -> None:
    launcher = _load_launcher()
    assert launcher._quote_windows_arg(arg) == subprocess.list2cmdline([arg])


def test_windows_exec_args_keep_a_plugin_dir_with_spaces_whole(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    # os.execv on Windows joins its arguments with spaces without quoting, so
    # an unquoted "C:\Users\Jane Doe\..." reached curator-core as two
    # arguments and the second one was taken as the task name.
    launcher = _load_launcher()
    plugin_dir = r"C:\Users\Jane Doe\.stash\plugins\stash-curator"
    binary = plugin_dir + r"\curator-core-windows-amd64.exe"
    monkeypatch.setattr(launcher, "PLUGIN_DIR", plugin_dir)
    monkeypatch.setattr(sys, "argv", ["launcher.py", plugin_dir, "sync_build"])
    monkeypatch.setattr(sys, "platform", "win32")
    args = launcher._exec_args(binary)
    assert args == [f'"{binary}"', f'"{plugin_dir}"', "sync_build"]
    monkeypatch.setattr(sys, "platform", "linux")
    assert launcher._exec_args(binary) == [binary, plugin_dir, "sync_build"]
