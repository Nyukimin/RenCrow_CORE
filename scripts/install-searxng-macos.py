#!/usr/bin/env python3
"""Install the loopback-only RenCrow SearXNG LaunchAgent."""

import argparse
import json
import os
from pathlib import Path
import plistlib
import secrets
import subprocess
import sys


LABEL = "com.rencrow.searxng"
ADDRESS = "127.0.0.1"
PORT = 8080
SEARXNG_REVISION = "41017942909eb759cf3f0ed820d7b8001582ef0a"
SEARXNG = f"git+https://github.com/searxng/searxng.git@{SEARXNG_REVISION}"
REQUIREMENTS = f"https://raw.githubusercontent.com/searxng/searxng/{SEARXNG_REVISION}/requirements.txt"
GRANIAN = "granian==2.8.10"
ENGINES = ["bing", "duckduckgo", "brave", "mojeek"]


def write_new(path, content):
    with open(path, "xb", opener=private_file) as stream:
        stream.write(content)


def private_file(path, flags):
    return os.open(path, flags, 0o600)


def install(root):
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    runtime = root / "venv"
    if not (runtime / "pyvenv.cfg").is_file():
        subprocess.run(["uv", "venv", "--no-project", "--python", "3.12", str(runtime)], check=True)
    pip_install = ["uv", "pip", "install", "--python", str(runtime / "bin" / "python")]
    # SearXNG's setuptools metadata imports its runtime dependencies.
    subprocess.run([*pip_install, "-r", REQUIREMENTS, "setuptools", "wheel", GRANIAN], check=True)
    subprocess.run([*pip_install, "--no-build-isolation", SEARXNG], check=True)
    settings = root / "settings.yml"
    if not settings.exists():
        config = {
            "use_default_settings": {"engines": {"keep_only": ENGINES}},
            "search": {"formats": ["html", "json"], "default_lang": "ja"},
            "server": {
                "bind_address": ADDRESS,
                "port": PORT,
                "limiter": False,
                "secret_key": secrets.token_hex(32),
            },
            "engines": [{"name": engine, "disabled": False} for engine in ENGINES],
        }
        # JSON is valid YAML and keeps this installer free of YAML dependencies.
        write_new(settings, (json.dumps(config, indent=2) + "\n").encode())
    return {
        "Label": LABEL,
        "ProgramArguments": [
            str(runtime / "bin" / "granian"),
            "--interface", "wsgi", "--host", ADDRESS, "--port", str(PORT), "searx.webapp:app",
        ],
        "EnvironmentVariables": {"SEARXNG_SETTINGS_PATH": str(settings)},
        "WorkingDirectory": str(root),
        "RunAtLoad": True,
        "KeepAlive": True,
        "StandardOutPath": str(root / "stdout.log"),
        "StandardErrorPath": str(root / "stderr.log"),
    }


def activate(agent):
    domain = f"gui/{os.getuid()}"
    target = f"{domain}/{LABEL}"
    plist = Path.home() / "Library" / "LaunchAgents" / f"{LABEL}.plist"
    loaded = subprocess.run(["launchctl", "print", target], capture_output=True).returncode == 0
    if plist.exists():
        with plist.open("rb") as stream:
            if plistlib.load(stream) != agent:
                raise SystemExit(f"Existing LaunchAgent has different settings: {plist}")
    elif loaded:
        raise SystemExit(f"Existing launchd service needs inspection: {target}")
    else:
        plist.parent.mkdir(parents=True, exist_ok=True)
        write_new(plist, plistlib.dumps(agent))
    subprocess.run(["plutil", "-lint", str(plist)], check=True)
    if not loaded:
        subprocess.run(["launchctl", "bootstrap", domain, str(plist)], check=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=Path.home() / "Library" / "Application Support" / "RenCrow" / "SearXNG")
    parser.add_argument("--prepare-only", action="store_true", help="install and write settings without registering a LaunchAgent")
    args = parser.parse_args()
    if sys.platform != "darwin":
        parser.error("this installer requires macOS")
    root = args.root.expanduser().resolve()
    agent = install(root)
    if not args.prepare_only:
        activate(agent)
    print(f"SearXNG configuration: {root / 'settings.yml'}")
    print(f"RenCrow web_gather.searxng_base_url: http://{ADDRESS}:{PORT}")


if __name__ == "__main__":
    main()
