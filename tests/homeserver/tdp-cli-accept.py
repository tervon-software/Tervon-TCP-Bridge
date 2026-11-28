import asyncio
import hashlib
import json
import socket
import ssl
import sys
import subprocess
import tempfile
from pathlib import Path

def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]

async def main():
    bridge = Path(sys.argv[1]).resolve(strict=True)
    with tempfile.TemporaryDirectory() as folder:
        root = Path(folder)
        cert, key = root / "test.crt", root / "test.key"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
                        "-nodes", "-days", "1", "-subj", "/CN=tdp.test", "-addext", "subjectAltName=DNS:tdp.test",
                        "-keyout", str(key), "-out", str(cert)], check=True, capture_output=True)
        fingerprint = hashlib.sha256(ssl.PEM_cert_to_DER_cert(cert.read_text())).hexdigest()
        common = dict(cert_file=str(cert), key_file=str(key), ca_file=str(cert))
        backend_count = 0

        async def relay(src, dst):
            try:
                while data := await src.read(65536):
                    dst.write(data)
                    await dst.drain()
                dst.write_eof()
            except (ConnectionError, OSError):
                pass

        async def echo(reader, writer):
            nonlocal backend_count
            backend_count += 1
            try:
                await relay(reader, writer)
            finally:
                writer.close()
                await writer.wait_closed()

        async def proxy_tcp(reader, writer):
            target_read, target_write = await asyncio.open_connection("127.0.0.2", bridge_port)
            try:
                await asyncio.gather(relay(reader, target_write), relay(target_read, writer))
            finally:
                target_write.close()
                writer.close()
                await asyncio.gather(target_write.wait_closed(), writer.wait_closed(), return_exceptions=True)

        class ProxyUDP(asyncio.DatagramProtocol):
            blocked = False
            peer = None
            def connection_made(self, transport):
                self.transport = transport
            def datagram_received(self, data, addr):
                if self.blocked:
                    return
                if addr == ("127.0.0.2", bridge_port):
                    if self.peer:
                        self.transport.sendto(data, self.peer)
                else:
                    self.peer = addr
                    self.transport.sendto(data, ("127.0.0.2", bridge_port))

        ports = set()
        while len(ports) < 3:
            ports.add(port())
        bridge_port, client_port, metrics_port = ports
        backend = await asyncio.start_server(echo, "127.0.0.1", 0)
        tcp = await asyncio.start_server(proxy_tcp, "127.0.0.1", bridge_port)
        udp, gate = await asyncio.get_running_loop().create_datagram_endpoint(ProxyUDP, local_addr=("127.0.0.1", bridge_port))
        processes = []
        async def launch(name, config):
            path = root / (name + ".json")
            path.write_text(json.dumps(config))
            logfile = root / (name + ".log")
            with logfile.open("wb") as output:
                child = await asyncio.create_subprocess_exec(str(bridge), "-config", str(path), stdout=output, stderr=output)
            processes.append((child, logfile))

        async def snapshot():
            reader, writer = await asyncio.open_connection("127.0.0.1", metrics_port)
            try:
                writer.write(b"GET /metrics/v1 HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
                await writer.drain()
                raw = await reader.read()
                return json.loads(raw.split(b"\r\n\r\n", 1)[1])
            finally:
                writer.close()
                await writer.wait_closed()

        async def until(predicate):
            for _ in range(240):
                try:
                    if predicate(await snapshot()):
                        return
                except (ConnectionError, OSError, KeyError):
                    pass
                await asyncio.sleep(.05)
            raise RuntimeError("metrics predicate timed out")

        try:
            await launch("server", dict(common, mode="tdp-server", listen=f"127.0.0.2:{bridge_port}",
                        service="fixture", max_streams=4, metrics_listen=f"127.0.0.1:{metrics_port}",
                        routes={"fixture": [{"address": f"127.0.0.1:{backend.sockets[0].getsockname()[1]}"}]},
                        authorized={fingerprint: ["fixture"]}))
            await until(lambda data: data["ready"] and "tdp" in data)
            await launch("client", dict(common, mode="tdp-client", listen=f"127.0.0.1:{client_port}",
                        remote_address=f"127.0.0.1:{bridge_port}", server_name="tdp.test", max_local_connections=4))
            for _ in range(100):
                try:
                    reader, writer = await asyncio.open_connection("127.0.0.1", client_port)
                    break
                except ConnectionRefusedError:
                    await asyncio.sleep(.05)
            else:
                raise RuntimeError("client failed to listen")

            stop = asyncio.Event()
            sent = hashlib.sha256()
            received = hashlib.sha256()
            received_bytes = 0
            async def upload():
                i = 0
                while not stop.is_set():
                    data = hashlib.sha256(i.to_bytes(8, "big")).digest() * 256
                    i += 1
                    writer.write(data)
                    await writer.drain()
                    sent.update(data)
                    await asyncio.sleep(.004)
                writer.write_eof()
            async def download():
                nonlocal received_bytes
                while data := await reader.read(65536):
                    received.update(data)
                    received_bytes += len(data)
            up, down = asyncio.create_task(upload()), asyncio.create_task(download())
            try:
                await until(lambda data: data["tdp"]["quic_udp"]["opened_total"] == 1 and received_bytes > 0)
                tcp.close()
                await tcp.wait_closed()
                before = received_bytes
                await until(lambda data: received_bytes >= before + 65536)
                check = (await snapshot())["tdp"]
                if check["quic_udp"]["opened_total"] != 1 or check["tcp"]["opened_total"] != 0:
                    raise RuntimeError("inactive TCP loss changed active QUIC path")
                print("X_TCP_ACTIVE_QUIC=PASS")
                tcp = await asyncio.start_server(proxy_tcp, "127.0.0.1", bridge_port)
                gate.blocked = True
                await until(lambda data: data["tdp"]["quic_to_tcp_total"] == 1)
                before = received_bytes
                await until(lambda data: received_bytes > before)
                gate.blocked = False
                await until(lambda data: data["tdp"]["tcp_to_quic_total"] == 1)
                before = received_bytes
                await until(lambda data: received_bytes > before)
                stop.set()
                await asyncio.wait_for(asyncio.gather(up, down), 10)
                if received.digest() != sent.digest():
                    raise RuntimeError("echo stream digest mismatch")
                if backend_count != 1:
                    raise RuntimeError(f"expected one backend dial, got {backend_count}")
                data = await snapshot()
                print(json.dumps(data["tdp"], sort_keys=True))
                print(f"TDP_CLI_ACCEPTANCE=PASS backend_dials={backend_count} bytes={received_bytes} sha256={sent.hexdigest()}")
            finally:
                for task in (up, down):
                    task.cancel()
                await asyncio.gather(up, down, return_exceptions=True)
                writer.close()
                await writer.wait_closed()
        finally:
            for child, _ in processes:
                if child.returncode is None:
                    child.terminate()
            for child, logfile in processes:
                try:
                    await asyncio.wait_for(child.wait(), 5)
                except asyncio.TimeoutError:
                    child.kill()
                    await child.wait()
                print(logfile.name, logfile.read_text().strip())
            udp.close()
            tcp.close()
            backend.close()
            await asyncio.gather(tcp.wait_closed(), backend.wait_closed())

if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit("usage: python3 tdp-cli-accept.py /path/to/bridge")
    asyncio.run(asyncio.wait_for(main(), 40))
