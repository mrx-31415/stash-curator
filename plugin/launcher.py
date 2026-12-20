#!/usr/bin/env python3
"""Resolve the platform's curator-core binary and exec it as the backend.

Stash's plugin `exec` list is static and platform-agnostic (one yml per
plugin), so the compiled backend goes through this tiny shim: it maps the
running platform to the shipped per-arch binary name
(curator-core-<goos>-<goarch>, built by scripts/build_plugin.py), then
execs it with the same argv contract the binary serves — argv[1] = plugin
dir, argv[2] = optional task/hook mode.

Every call pays the interpreter's startup before the binary runs, so the
shim runs with `-S` and imports nothing beyond os and sys (the platform
module alone used to cost more than the rest of the shim). If the binary is
absent for this platform (never in the shipped zip, but possible for
hand-installed plugins), the shim fails with a clear reinstall message
instead of half-running.

On Windows, os.execv hands the arguments to the C runtime, which joins them
with spaces without quoting, so a plugin folder with a space in its path
reached the binary as two arguments. The shim quotes them itself there.
"""

import os
import sys

PLUGIN_DIR = os.path.realpath(sys.argv[1] if len(sys.argv) > 1 else os.path.dirname(__file__))


def _binary_name() -> str:
    """The shipped per-arch binary name for this platform (Go GOOS/GOARCH
    naming, mirroring curator/core.py's resolver)."""
    if sys.platform == "win32":
        system = "windows"
        machine = os.environ.get("PROCESSOR_ARCHITEW6432") or os.environ.get(
            "PROCESSOR_ARCHITECTURE", ""
        )
    else:
        system = "darwin" if sys.platform == "darwin" else sys.platform.rstrip("0123456789")
        machine = os.uname().machine
    machine = machine.lower()
    arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(
        machine, machine
    )
    suffix = ".exe" if system == "windows" else ""
    return f"curator-core-{system}-{arch}{suffix}"


def _quote_windows_arg(arg: str) -> str:
    """Quote one argument for a Windows command line exactly as
    subprocess.list2cmdline does (the shim doesn't import subprocess, to keep
    startup cheap)."""
    needs_quotes = not arg or " " in arg or "\t" in arg
    out = []
    backslashes = 0
    for char in arg:
        if char == "\\":
            backslashes += 1
            continue
        if char == '"':
            out.append("\\" * (backslashes * 2 + 1) + '"')
        else:
            out.append("\\" * backslashes + char)
        backslashes = 0
    if needs_quotes:
        return '"' + "".join(out) + "\\" * (backslashes * 2) + '"'
    return "".join(out) + "\\" * backslashes


def _exec_args(binary: str) -> list[str]:
    args = [binary, PLUGIN_DIR, *sys.argv[2:]]
    if sys.platform == "win32":
        return [_quote_windows_arg(arg) for arg in args]
    return args


def main() -> None:
    binary = os.path.join(PLUGIN_DIR, _binary_name())
    if os.path.isfile(binary) and os.access(binary, os.X_OK):
        os.execv(binary, _exec_args(binary))
    sys.stderr.write(
        f"stash-curator: no curator-core binary for this platform ({_binary_name()}); "
        "reinstall the plugin from the index\n"
    )
    sys.exit(1)


if __name__ == "__main__":
    main()
