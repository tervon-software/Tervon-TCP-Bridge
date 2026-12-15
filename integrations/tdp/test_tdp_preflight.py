"""Isolated unit tests for the read-only TDP preflight."""
import importlib.util
import tempfile
import subprocess
import shutil
import unittest
from pathlib import Path

SOURCE = Path(__file__).with_name("tdp-preflight.py")
spec = importlib.util.spec_from_file_location("tdp_preflight", SOURCE)
preflight = importlib.util.module_from_spec(spec)
spec.loader.exec_module(preflight)


class PreflightTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.pki = tempfile.TemporaryDirectory()
        root = Path(cls.pki.name)
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                        "-keyout", str(root / "server.key"), "-out", str(root / "server.pem"),
                        "-days", "1", "-subj", "/CN=tdp-test"],
                       check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        shutil.copyfile(root / "server.pem", root / "ca.pem")

    @classmethod
    def tearDownClass(cls):
        cls.pki.cleanup()

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        root = Path(self.temp.name)
        for name in ("server.pem", "server.key", "ca.pem"):
            shutil.copyfile(Path(self.pki.name) / name, root / name)
        self.base = {
            "mode": "server",
            "listen": "127.0.0.1:18443",
            "tdp_listen": "127.0.0.1:19443",
            "cert_file": str(root / "server.pem"),
            "key_file": str(root / "server.key"),
            "ca_file": str(root / "ca.pem"),
            "routes": {"19000": [{"Name": "echo", "Address": "127.0.0.1:19000"}]},
            "authorized": {"a" * 64: ["19000"]},
        }

    def test_server_valid(self):
        preflight.check(self.base)

    def test_client_valid(self):
        self.base.update(mode="tdp-client", remote_address="127.0.0.1:19443",
                         server_name="bridge.example.org", tdp_route_port=19000,
                         max_local_connections=16)
        preflight.check(self.base)

    def test_invalid_certificate_content(self):
        Path(self.base["cert_file"]).write_text("not a PEM")
        with self.assertRaises(ValueError):
            preflight.check(self.base)

    def test_invalid_private_key(self):
        Path(self.base["key_file"]).write_text("not a key")
        with self.assertRaises(ValueError):
            preflight.check(self.base)

    def test_invalid_ca(self):
        Path(self.base["ca_file"]).write_text("not a CA")
        with self.assertRaises(ValueError):
            preflight.check(self.base)

    def test_missing_certificate(self):
        self.base["ca_file"] = "/missing/ca.pem"
        with self.assertRaises(ValueError):
            preflight.check(self.base)

    def test_acl_missing_route(self):
        self.base["authorized"] = {"a" * 64: ["19001"]}
        with self.assertRaises(ValueError):
            preflight.check(self.base)

    def test_invalid_fingerprint(self):
        self.base["authorized"] = {"bad": ["19000"]}
        with self.assertRaises(ValueError):
            preflight.check(self.base)

    def test_invalid_backend(self):
        self.base["routes"]["19000"][0]["Address"] = "bad"
        with self.assertRaises(ValueError):
            preflight.check(self.base)

    def test_listener_collision(self):
        self.base["tdp_listen"] = self.base["listen"]
        with self.assertRaises(ValueError):
            preflight.check(self.base)

    def test_malformed_json_types(self):
        for invalid in (None, [], "server"):
            with self.subTest(invalid=invalid), self.assertRaises(ValueError):
                preflight.check(invalid)

    def test_client_invalid_route_port_type(self):
        self.base.update(mode="tdp-client", remote_address="127.0.0.1:19443",
                         server_name="bridge.example.org", tdp_route_port="19000",
                         max_local_connections=16)
        with self.assertRaises(ValueError):
            preflight.check(self.base)

    def test_ipv6_endpoint(self):
        self.assertEqual(preflight.endpoint("[::1]:19443"), ("[::1]", 19443))
        with self.assertRaises(ValueError):
            preflight.endpoint("::1:19443")

    def test_invalid_ports(self):
        for value in ("127.0.0.1:0", "127.0.0.1:65536", "bad"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                preflight.endpoint(value)


if __name__ == "__main__":
    unittest.main()
