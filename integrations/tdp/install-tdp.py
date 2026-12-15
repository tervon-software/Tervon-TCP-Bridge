#!/usr/bin/env python3
"""Stage isolated TDP native files after static checks; never auto-start services."""
import argparse
import hashlib
import importlib.util
import json
import os
import platform
import shutil
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("tdp_preflight", HERE / "tdp-preflight.py")
preflight = importlib.util.module_from_spec(spec)
spec.loader.exec_module(preflight)

UNIT = "tervon-tdp.service"

def verify(binary, config):
    if platform.system() != "Linux" or platform.machine() != "x86_64":
        raise ValueError("Linux amd64 required")
    with binary.open("rb") as src:
        if hashlib.file_digest(src, "sha256").hexdigest() != preflight.EXPECTED_SHA256:
            raise ValueError("TDP binary SHA256 mismatch")
    preflight.check(json.loads(config.read_text(encoding="utf-8")))

def paths(prefix):
    return (prefix / "opt/tervon-tdp/tervon-bridge",
            prefix / "etc/tervon-tdp/config.json",
            prefix / "etc/systemd/system" / UNIT)

def unit_text(binary, config):
    return ("[Unit]\nDescription=Tervon TDP Bridge (isolated)\nAfter=network-online.target\n"
            "Wants=network-online.target\n[Service]\nType=simple\n"
            "User=root\nGroup=root\n"
            f"ExecStart={binary} -config {config}\n"
            "Restart=on-failure\nRestartSec=3\nNoNewPrivileges=true\n"
            "ProtectSystem=strict\nProtectHome=true\nPrivateTmp=true\n"
            "[Install]\nWantedBy=multi-user.target\n")

def stage(binary, config, prefix):
    targets = paths(prefix)
    if any(p.exists() or p.is_symlink() for p in targets):
        raise ValueError("TDP target already exists; refusing overwrite")
    created = []
    try:
        for path, source, mode in zip(targets[:2], (binary, config), (0o755, 0o600)):
            path.parent.mkdir(parents=True, exist_ok=True)
            with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as tmp:
                temp = Path(tmp.name)
                with source.open("rb") as src:
                    shutil.copyfileobj(src, tmp)
            os.chmod(temp, mode)
            os.replace(temp, path)
            created.append(path)
        targets[2].parent.mkdir(parents=True, exist_ok=True)
        targets[2].write_text(unit_text(targets[0], targets[1]), encoding="utf-8")
        os.chmod(targets[2], 0o644)
        created.append(targets[2])
    except BaseException:
        for path in reversed(created):
            path.unlink(missing_ok=True)
        raise
    return targets

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", type=Path, required=True)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--check", action="store_true")
    parser.add_argument("--install", action="store_true")
    parser.add_argument("--prefix", type=Path, default=Path("/"))
    args = parser.parse_args()
    if args.check == args.install:
        parser.error("choose exactly one of --check or --install")
    verify(args.binary, args.config)
    if args.check:
        print("TDP_INSTALL_CHECK=PASS (static only)")
        return
    if args.prefix == Path("/") and os.geteuid() != 0:
        raise ValueError("root required for system installation")
    targets = stage(args.binary, args.config, args.prefix)
    print("TDP_INSTALL=STAGED (not activated)")
    for target in targets:
        print(target)
    print("Activation requires explicit systemctl daemon-reload / enable --now tervon-tdp.service")

if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError, TypeError) as error:
        print("TDP_INSTALL=FAIL: " + str(error), file=sys.stderr)
        sys.exit(1)
