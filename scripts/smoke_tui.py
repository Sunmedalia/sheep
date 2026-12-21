#!/usr/bin/env python3
"""Exercise the current Settings and theme pickers in an isolated foreground PTY."""
import errno
import fcntl
import json
import os
from pathlib import Path
import pty
import select
import struct
import subprocess
import sys
import tempfile
import termios
import time

from ansi_screen import Screen


def main():
    binary = str(Path(sys.argv[1] if len(sys.argv) > 1 else "./dodo").resolve())
    with tempfile.TemporaryDirectory(prefix="dodo-smoke-") as workspace:
        config = Path(workspace) / "config.json"
        original = {"name": "nightfox", "dark": "nord", "light": "dodo-paper"}
        config.write_text(json.dumps({"theme": original, "shell": "/bin/sh",
                                      "keybindings": {"f9": "app.settings"}}), encoding="utf-8")
        env = dict(os.environ, HOME=workspace, XDG_CONFIG_HOME=workspace,
                   TERM="xterm-256color", COLORTERM="truecolor", NO_COLOR="",
                   LANG="en_US.UTF-8", LC_ALL="en_US.UTF-8", TCELL_TRUECOLOR="enable",
                   TCELL_KEYBOARD_PROTOCOL="legacy", TCELL_NEGOTIATE="disable")
        master, slave = pty.openpty()
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 36, 120, 0, 0))
        proc = subprocess.Popen([binary, "--no-daemon", "--config", str(config), workspace],
                                stdin=slave, stdout=slave, stderr=slave, cwd=workspace,
                                env=env, start_new_session=True,
                                preexec_fn=lambda: fcntl.ioctl(0, termios.TIOCSCTTY, 0))
        os.close(slave)
        screen = Screen()

        def send(keys):
            os.write(master, keys)

        def wait_for(predicate, description):
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                if predicate():
                    return
                if proc.poll() is not None:
                    break
                if select.select([master], [], [], .05)[0]:
                    try:
                        screen.feed(os.read(master, 65536))
                    except OSError as exc:
                        if exc.errno != errno.EIO:
                            raise
                        proc.wait(timeout=2)
                        break
            if predicate():
                return
            raise AssertionError(f"Waiting for {description}\n{screen.text}")

        def expect(*labels):
            wait_for(lambda: all(s in screen.text for s in labels), labels)

        def open_row(label):
            rows = screen.text.splitlines()
            current = next(i for i, line in enumerate(rows) if "▸ " in line)
            target = next(i for i, line in enumerate(rows) if label in line)
            send((b"j" if target >= current else b"k") * abs(target - current) + b"\r")

        try:
            expect("dodo", "Spaces")
            send(b"\x1b[20~")
            expect("Settings", "Hooks", "MCP", "Providers", "Theme")
            open_row("Providers")
            expect("+ Add Provider")
            open_row("+ Add Provider")
            expect("openai-chat", "API Protocol", "Base URL", "Save Provider")
            send(b"\x1b")
            expect("+ Add Provider")
            send(b"\x1b")
            expect("Hooks", "MCP", "Providers")
            open_row("Theme")
            expect("* Nightfox", "Auto Light")
            open_row("Auto Light")
            expect("* dodo Paper")
            send(b"\r")
            expect("* Nightfox", "Auto Light")
            if json.loads(config.read_text())["theme"] != original:
                raise AssertionError("Confirming the active light theme changed the saved pair")
            send(b"\x1b")
            expect("Hooks", "MCP", "Providers")
            send(b"\x0b")
            expect("Type a command")
            send(b"switch theme\r")
            expect("Search themes", "* Nightfox")
            send(b"dodo mint")
            wait_for(lambda: ("rgb", 24, 35, 32) in screen.bgs.values(), "Mint preview")
            send(b"\x1b")
            wait_for(lambda: ("rgb", 25, 35, 48) in screen.bgs.values() and
                     "live preview" not in screen.text, "restore Nightfox")
            expect("Command Palette")
            if json.loads(config.read_text())["theme"] != original:
                raise AssertionError("Preview changed the saved theme")

            send(b"\r")
            expect("Search themes", "* Nightfox")
            send(b"dodo frost")
            wait_for(lambda: ("rgb", 20, 33, 45) in screen.bgs.values(), "Frost preview")
            send(b"\r")
            wait_for(lambda: "live preview" not in screen.text and
                     json.loads(config.read_text())["theme"]["name"] == "dodo-frost", "Frost saved")
            saved = json.loads(config.read_text())
            if saved["theme"] != dict(original, name="dodo-frost") or saved["shell"] != "/bin/sh":
                raise AssertionError("Switching themes changed unrelated settings")
            send(b"\x11")
            wait_for(lambda: proc.poll() is not None, "clean exit")
            if proc.returncode != 0:
                raise AssertionError("Workbench failed to quit cleanly")
            print("PTY smoke passed: Settings, legacy Auto pair, live preview, Esc, save, quit")
        finally:
            os.close(master)
            if proc.poll() is None:
                proc.kill()
            proc.wait(timeout=5)


if __name__ == "__main__":
    main()
