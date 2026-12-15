"""Filesystem-only tests for isolated TDP staging. No systemctl calls."""
import importlib.util
import tempfile
import socket
import unittest
from pathlib import Path

spec = importlib.util.spec_from_file_location("install_tdp", Path(__file__).with_name("install-tdp.py"))
installer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(installer)

class InstallTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.binary = self.root / "bridge"
        self.binary.write_bytes(b"bridge")
        self.config = self.root / "config.json"
        self.config.write_text("{}")

    def test_stage_and_no_overwrite(self):
        binary, config, unit = installer.stage(self.binary, self.config, self.root)
        self.assertEqual(binary.read_bytes(), b"bridge")
        self.assertEqual(config.read_text(), "{}")
        self.assertEqual(config.stat().st_mode & 0o777, 0o600)
        self.assertIn("ExecStart=", unit.read_text())
        with self.assertRaises(ValueError):
            installer.stage(self.binary, self.config, self.root)

    def test_occupied_tcp_listener(self):
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
            listener.bind(("127.0.0.1", 0))
            listener.listen(1)
            port = listener.getsockname()[1]
            with self.assertRaises(ValueError):
                installer.check_ports({"mode": "tdp-client", "listen": f"127.0.0.1:{port}"})

    def test_occupied_udp_listener(self):
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
            with self.assertRaises(ValueError):
                installer.check_ports({"mode": "server", "listen": "127.0.0.1:0",
                                       "tdp_listen": f"127.0.0.1:{port}"})

    def test_unit_is_isolated(self):
        self.assertEqual(installer.UNIT, "tervon-tdp.service")
        self.assertNotIn("enable --now", installer.unit_text(Path("/bin/bridge"), Path("/etc/config.json")))

if __name__ == "__main__":
    unittest.main()
