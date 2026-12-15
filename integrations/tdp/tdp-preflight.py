#!/usr/bin/env python3
"""Read-only preflight for TDP Linux amd64; does not install or start services."""
import argparse
import hashlib
import json
import platform
import re
import ipaddress
import sys
import ssl
from pathlib import Path

EXPECTED_SHA256 = "9460847a0243d8b5ec86455d454d43a88aeb9b479017aaffcb18b059a1b3b3e4"

def endpoint(value):
    if not isinstance(value, str) or ":" not in value:
        raise ValueError("expected host:port")
    host, _, port = value.rpartition(":")
    if not host or not port.isdecimal() or not 1 <= int(port) <= 65535:
        raise ValueError("invalid host:port")
    if host.startswith("[") and host.endswith("]"):
        try:
            ipaddress.IPv6Address(host[1:-1])
        except ValueError:
            raise ValueError("invalid IPv6 endpoint") from None
    elif ":" in host:
        raise ValueError("IPv6 endpoint must use brackets")
    elif not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9.-]*", host):
        raise ValueError("invalid host")
    return host, int(port)

def check(config):
    if not isinstance(config, dict):
        raise ValueError("configuration must be a JSON object")
    mode = config.get("mode")
    if mode not in ("server", "tdp-client"):
        raise ValueError("expected server or tdp-client")
    endpoint(config["listen"])
    for key in ("cert_file", "key_file", "ca_file"):
        file = Path(config[key])
        if not file.is_file() or file.stat().st_size == 0:
            raise ValueError("missing certificate or key: " + key)
    try:
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        tls.load_cert_chain(config["cert_file"], config["key_file"])
        tls.load_verify_locations(cafile=config["ca_file"])
    except (OSError, ssl.SSLError) as error:
        raise ValueError("invalid TLS certificate, key or CA: " + str(error)) from error
    if mode == "server":
        endpoint(config["tdp_listen"])
        if config["listen"] == config["tdp_listen"]:
            raise ValueError("HTTP2 and TDP listeners must differ")
        routes, acl = config.get("routes"), config.get("authorized")
        if not isinstance(routes, dict) or not routes or not isinstance(acl, dict) or not acl:
            raise ValueError("server requires routes and authorized")
        for service, backends in routes.items():
            if not service.isdecimal() or not 1 <= int(service) <= 65535 or not backends:
                raise ValueError("invalid TDP route port or backend list")
            for backend in backends:
                endpoint(backend["Address"])
        for fingerprint, services in acl.items():
            if not re.fullmatch(r"[a-fA-F0-9]{64}", fingerprint):
                raise ValueError("invalid client certificate fingerprint")
            if not services or any(service not in routes for service in services):
                raise ValueError("ACL references missing route")
    else:
        endpoint(config["remote_address"])
        if not isinstance(config.get("tdp_route_port"), int) or not config.get("server_name") or not 1 <= config["tdp_route_port"] <= 65535:
            raise ValueError("tdp-client requires server_name and tdp_route_port")
        if not isinstance(config.get("max_local_connections"), int) or config["max_local_connections"] <= 0:
            raise ValueError("tdp-client requires positive max_local_connections")

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", type=Path, required=True)
    parser.add_argument("--binary", type=Path, required=True)
    args = parser.parse_args()
    if platform.system() != "Linux" or platform.machine() != "x86_64":
        raise ValueError("Linux x86_64 required")
    if not args.binary.is_file():
        raise ValueError("binary missing")
    with args.binary.open("rb") as stream:
        digest = hashlib.file_digest(stream, "sha256").hexdigest()
    if digest != EXPECTED_SHA256:
        raise ValueError("TDP binary SHA256 mismatch: " + digest)
    check(json.loads(args.config.read_text(encoding="utf-8")))
    print("TDP_PREFLIGHT=PASS (static checks only; no installation)")

if __name__ == "__main__":
    try:
        main()
    except (OSError, KeyError, TypeError, ValueError) as error:
        print("TDP_PREFLIGHT=FAIL: " + str(error), file=sys.stderr)
        sys.exit(1)
