#!/usr/bin/env python3
"""Integration tests for install.sh against a local mock GitHub HTTP server."""

import hashlib
from http.server import BaseHTTPRequestHandler, HTTPServer
import io
import os
from pathlib import Path
import platform
import subprocess
import tarfile
import tempfile
import threading
import unittest


REPO_ROOT = Path(__file__).resolve().parent.parent
INSTALL_SCRIPT = REPO_ROOT / "install.sh"
EXPECTED_REFS = (
    "mux.md",
    "mux-commands.md",
    "hooks.md",
    "hooks-protocol.md",
    "inbox.md",
    "inbox-protocol.md",
    "orchestration.md",
)
LEGACY_SKILLS = ("dodo-hooks", "dodo-inbox", "dodo-mux", "dodo-orchestration")


def _detect_go_os_arch():
    sys_name = platform.system().lower()
    if sys_name == "darwin":
        go_os = "darwin"
    elif sys_name == "linux":
        go_os = "linux"
    else:
        return None, None
    mach = platform.machine().lower()
    if mach in ("x86_64", "amd64"):
        go_arch = "amd64"
    elif mach in ("arm64", "aarch64"):
        go_arch = "arm64"
    else:
        return None, None
    return go_os, go_arch


def _build_release_tarball(version: str) -> bytes:
    buf = io.BytesIO()
    script = f"#!/bin/sh\necho 'dodo {version} (release)'\n".encode("utf-8")
    with tarfile.open(fileobj=buf, mode="w:gz") as tf:
        info = tarfile.TarInfo("dodo")
        info.mode = 0o755
        info.size = len(script)
        tf.addfile(info, io.BytesIO(script))
    return buf.getvalue()


def _build_source_tarball(version: str) -> bytes:
    buf = io.BytesIO()
    prefix = f"dodo-{version}"
    skills_root = REPO_ROOT / ".agents" / "skills"
    with tarfile.open(fileobj=buf, mode="w:gz") as tf:
        for path in sorted(skills_root.rglob("*")):
            if path.is_file():
                rel = path.relative_to(REPO_ROOT).as_posix()
                tf.add(path, arcname=f"{prefix}/{rel}")
    return buf.getvalue()


class _MockGitHubServer:
    def __init__(self, version: str, go_os: str, go_arch: str, corrupt_checksum: bool = False):
        self.version = version
        self.tag = f"v{version}"
        self.archive_name = f"dodo_{version}_{go_os}_{go_arch}.tar.gz"
        self.release_bytes = _build_release_tarball(version)
        self.source_bytes = _build_source_tarball(version)
        self.requested_paths = []
        digest = hashlib.sha256(self.release_bytes).hexdigest()
        if corrupt_checksum:
            digest = "0" * 64
        self.sums_bytes = f"{digest}  {self.archive_name}\n".encode("utf-8")

        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_HEAD(self):
                outer.requested_paths.append(self.path)
                if self.path == "/Sunmedalia/dodo/releases/latest":
                    self.send_response(302)
                    self.send_header("Location", f"/Sunmedalia/dodo/releases/tag/{outer.tag}")
                    self.end_headers()
                    return
                if self.path == f"/Sunmedalia/dodo/releases/tag/{outer.tag}":
                    self.send_response(200)
                    self.end_headers()
                    return
                self.send_response(404)
                self.end_headers()

            def do_GET(self):
                outer.requested_paths.append(self.path)
                if self.path == "/Sunmedalia/dodo/releases/latest":
                    self.send_response(302)
                    self.send_header("Location", f"/Sunmedalia/dodo/releases/tag/{outer.tag}")
                    self.end_headers()
                    return
                if self.path == f"/Sunmedalia/dodo/releases/tag/{outer.tag}":
                    self.send_response(200)
                    self.end_headers()
                    return
                if self.path == f"/Sunmedalia/dodo/releases/download/{outer.tag}/{outer.archive_name}":
                    self.send_response(200)
                    self.send_header("Content-Length", str(len(outer.release_bytes)))
                    self.end_headers()
                    self.wfile.write(outer.release_bytes)
                    return
                if self.path == f"/Sunmedalia/dodo/releases/download/{outer.tag}/SHA256SUMS":
                    self.send_response(200)
                    self.send_header("Content-Length", str(len(outer.sums_bytes)))
                    self.end_headers()
                    self.wfile.write(outer.sums_bytes)
                    return
                if self.path == f"/Sunmedalia/dodo/archive/refs/tags/{outer.tag}.tar.gz":
                    self.send_response(200)
                    self.send_header("Content-Length", str(len(outer.source_bytes)))
                    self.end_headers()
                    self.wfile.write(outer.source_bytes)
                    return
                self.send_response(404)
                self.end_headers()

            def log_message(self, fmt, *args):
                return

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        self.base_url = f"http://127.0.0.1:{self.server.server_port}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, exc_type, exc, tb):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=2)


@unittest.skipIf(_detect_go_os_arch()[0] is None, "install.sh targets macOS/Linux only")
class InstallScriptTests(unittest.TestCase):
    def setUp(self):
        self.go_os, self.go_arch = _detect_go_os_arch()

    def _run_install(
        self,
        home: Path,
        base_url: str,
        args=(),
        extra_env=None,
        shell="/bin/zsh",
        stdin_text=None,
    ):
        env = {
            "HOME": str(home),
            "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
            "SHELL": shell,
            "DODO_GITHUB_URL": base_url,
            "NO_COLOR": "1",
        }
        if extra_env:
            env.update(extra_env)
        return subprocess.run(
            ["sh", str(INSTALL_SCRIPT), *args],
            env=env,
            input=stdin_text,
            capture_output=True,
            text=True,
            check=False,
        )

    def test_full_install_path_and_skills_idempotent_and_legacy_cleanup(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            # Pre-create ~/.claude so installer also populates ~/.claude/skills.
            (home / ".claude").mkdir()
            # Pre-create an unrelated user skill and legacy split skills.
            unrelated = home / ".agents" / "skills" / "my-custom-skill"
            unrelated.mkdir(parents=True)
            (unrelated / "SKILL.md").write_text("keep me\n", encoding="utf-8")
            for legacy in LEGACY_SKILLS:
                legacy_dir = home / ".agents" / "skills" / legacy
                legacy_dir.mkdir(parents=True)
                (legacy_dir / "SKILL.md").write_text("old\n", encoding="utf-8")

            with _MockGitHubServer("0.1.6", self.go_os, self.go_arch) as srv:
                res = self._run_install(home, srv.base_url)
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)

                bin_path = home / ".local" / "bin" / "dodo"
                self.assertTrue(bin_path.is_file())
                self.assertTrue(os.access(bin_path, os.X_OK))
                ver = subprocess.check_output([str(bin_path), "--version"], text=True).strip()
                self.assertEqual(ver, "dodo 0.1.6 (release)")

                zshrc = (home / ".zshrc").read_text(encoding="utf-8")
                self.assertIn('export PATH="$HOME/.local/bin:$PATH"', zshrc)

                for base in (home / ".agents" / "skills", home / ".claude" / "skills"):
                    self.assertTrue((base / "dodo" / "SKILL.md").is_file(), f"missing {base / 'dodo'}")
                    for ref in EXPECTED_REFS:
                        self.assertTrue((base / "dodo" / "references" / ref).is_file(), f"missing {ref}")
                    for legacy in LEGACY_SKILLS:
                        self.assertFalse((base / legacy).exists(), f"legacy {legacy} not cleaned up")
                self.assertEqual((unrelated / "SKILL.md").read_text(encoding="utf-8"), "keep me\n")

                backups = list(unrelated.parent.glob(".dodo-backup.*"))
                self.assertEqual(len(backups), 1)
                for legacy in LEGACY_SKILLS:
                    self.assertEqual((backups[0] / legacy / "SKILL.md").read_text(), "old\n")

                # Re-running must be idempotent and not duplicate PATH export.
                res2 = self._run_install(home, srv.base_url, args=("--version", "0.1.6"))
                self.assertEqual(res2.returncode, 0, msg=res2.stdout + res2.stderr)
                zshrc2 = (home / ".zshrc").read_text(encoding="utf-8")
                self.assertEqual(zshrc2.count('export PATH="$HOME/.local/bin:$PATH"'), 1)

                self.assertEqual(list(unrelated.parent.glob(".dodo-backup.*")), backups)

    def test_split_release_preserves_unified_and_backs_up_local_edits(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            target = home / ".agents" / "skills"
            for name in ("dodo", "dodo-mux"):
                (target / name).mkdir(parents=True)
                (target / name / "SKILL.md").write_text("local edits")
            source = io.BytesIO()
            with tarfile.open(fileobj=source, mode="w:gz") as archive:
                for name in LEGACY_SKILLS:
                    entry = tarfile.TarInfo(f"dodo-0.1.1/.agents/skills/{name}/SKILL.md")
                    entry.size = len(name)
                    archive.addfile(entry, io.BytesIO(name.encode()))
            with _MockGitHubServer("0.1.1", self.go_os, self.go_arch) as srv:
                srv.source_bytes = source.getvalue()
                res = self._run_install(home, srv.base_url, args=("-y",))
                self.assertEqual(res.returncode, 0, res.stderr)
            for name in LEGACY_SKILLS:
                self.assertEqual((target / name / "SKILL.md").read_text(), name)
            self.assertEqual((target / "dodo" / "SKILL.md").read_text(), "local edits")
            backup, = target.glob(".dodo-backup.*/dodo-mux/SKILL.md")
            self.assertEqual(backup.read_text(), "local edits")

    def test_skip_skills_survives_directory_selection(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            target = home / "custom"
            with _MockGitHubServer("0.1.6", self.go_os, self.go_arch) as srv:
                for args in (("--skip-skills", "--skills-dir", str(target)),
                             ("--no-skills", f"--skills-dir={target}")):
                    res = self._run_install(home, srv.base_url, args=args)
                    self.assertEqual(res.returncode, 0, res.stderr)
                    self.assertFalse(target.exists())
                self.assertFalse(any("/archive/" in path for path in srv.requested_paths))

    def test_interactive_eof_aborts_before_download(self):
        with tempfile.TemporaryDirectory() as tmp:
            with _MockGitHubServer("0.1.6", self.go_os, self.go_arch) as srv:
                res = self._run_install(Path(tmp), srv.base_url, args=("-i", "--version", "0.1.6"),
                                        stdin_text="n\n")
                self.assertNotEqual(res.returncode, 0)
                self.assertIn("interactive input ended", res.stderr)
                self.assertEqual(srv.requested_paths, [])

    def test_checksum_mismatch_aborts(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            with _MockGitHubServer("0.1.6", self.go_os, self.go_arch, corrupt_checksum=True) as srv:
                res = self._run_install(home, srv.base_url)
                self.assertNotEqual(res.returncode, 0)
                self.assertIn("SHA-256 mismatch", res.stderr)
                self.assertFalse((home / ".local" / "bin" / "dodo").exists())

    def test_skip_skills_and_no_modify_path_and_fish(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            custom_bin = home / "custom-bin"
            with _MockGitHubServer("0.1.6", self.go_os, self.go_arch) as srv:
                res = self._run_install(
                    home,
                    srv.base_url,
                    args=("--bin-dir", str(custom_bin), "--skip-skills", "--no-modify-path"),
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
                self.assertTrue((custom_bin / "dodo").is_file())
                self.assertFalse((home / ".zshrc").exists())
                self.assertFalse((home / ".agents" / "skills").exists())
                self.assertNotIn("/Sunmedalia/dodo/archive/refs/tags/v0.1.6.tar.gz", srv.requested_paths)

                # Fish shell PATH configuration + custom skills dir with space
                skills_space = home / "my skills"
                res_fish = self._run_install(
                    home,
                    srv.base_url,
                    args=("--skills-dir", str(skills_space)),
                    shell="/usr/bin/fish",
                )
                self.assertEqual(res_fish.returncode, 0, msg=res_fish.stdout + res_fish.stderr)
                fish_conf = home / ".config" / "fish" / "conf.d" / "dodo.fish"
                self.assertTrue(fish_conf.is_file())
                self.assertIn('fish_add_path "$HOME/.local/bin"', fish_conf.read_text(encoding="utf-8"))
                self.assertTrue((skills_space / "dodo" / "SKILL.md").is_file())

    def test_interactive_prompts_decline_both(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            with _MockGitHubServer("0.1.6", self.go_os, self.go_arch) as srv:
                res = self._run_install(
                    home,
                    srv.base_url,
                    args=("--interactive",),
                    stdin_text="  No \r\n n \n",
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
                self.assertTrue((home / ".local" / "bin" / "dodo").is_file())
                self.assertIn("Modify shell profile", res.stdout)
                self.assertIn("Install Dodo Agent Skills from v0.1.6", res.stdout)
                self.assertFalse((home / ".zshrc").exists())
                self.assertFalse((home / ".agents" / "skills").exists())
                self.assertNotIn("/Sunmedalia/dodo/archive/refs/tags/v0.1.6.tar.gz", srv.requested_paths)

    def test_help_and_unset_home_handling(self):
        env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "NO_COLOR": "1"}
        res_help = subprocess.run(
            ["sh", str(INSTALL_SCRIPT), "--help"],
            env=env,
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(res_help.returncode, 0, msg=res_help.stdout + res_help.stderr)
        self.assertIn("--install-skills", res_help.stdout)

        res_no_home = subprocess.run(
            ["sh", str(INSTALL_SCRIPT)],
            env=env,
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertNotEqual(res_no_home.returncode, 0)
        self.assertIn("HOME environment variable is not set", res_no_home.stderr)

    def test_interactive_prompts_partial_explicit_and_yes(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            with _MockGitHubServer("0.1.6", self.go_os, self.go_arch) as srv:
                # Explicit --no-modify-path skips PATH prompt and only asks about skills.
                res = self._run_install(
                    home,
                    srv.base_url,
                    args=("--interactive", "--no-modify-path"),
                    stdin_text="y\n",
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
                self.assertNotIn("Modify shell profile", res.stdout)
                self.assertIn("Install Dodo Agent Skills from v0.1.6", res.stdout)
                self.assertFalse((home / ".zshrc").exists())
                self.assertTrue((home / ".agents" / "skills" / "dodo" / "SKILL.md").is_file())

                # --yes disables prompts even if --interactive appeared earlier.
                res_yes = self._run_install(
                    home,
                    srv.base_url,
                    args=("--interactive", "--yes"),
                    stdin_text="",
                )
                self.assertEqual(res_yes.returncode, 0, msg=res_yes.stdout + res_yes.stderr)
                self.assertNotIn("Modify shell profile", res_yes.stdout)
                self.assertNotIn("Install Dodo Agent Skills from v0.1.6", res_yes.stdout)
                self.assertTrue((home / ".zshrc").is_file())

    def test_env_var_toggles_and_cli_override(self):
        with tempfile.TemporaryDirectory() as tmp:
            home = Path(tmp)
            with _MockGitHubServer("0.1.6", self.go_os, self.go_arch) as srv:
                res = self._run_install(
                    home,
                    srv.base_url,
                    extra_env={"DODO_MODIFY_PATH": "0", "DODO_INSTALL_SKILLS": "0"},
                )
                self.assertEqual(res.returncode, 0, msg=res.stdout + res.stderr)
                self.assertFalse((home / ".zshrc").exists())
                self.assertFalse((home / ".agents" / "skills").exists())

                # CLI positive flags override disabling env vars.
                res2 = self._run_install(
                    home,
                    srv.base_url,
                    args=("--modify-path", "--install-skills"),
                    extra_env={"DODO_NO_MODIFY_PATH": "1", "DODO_SKIP_SKILLS": "1"},
                )
                self.assertEqual(res2.returncode, 0, msg=res2.stdout + res2.stderr)
                self.assertTrue((home / ".zshrc").is_file())
                self.assertTrue((home / ".agents" / "skills" / "dodo" / "SKILL.md").is_file())


if __name__ == "__main__":
    unittest.main()
