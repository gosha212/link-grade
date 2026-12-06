"""Local, deterministic probe and LibreSpeed backend endpoints."""
import http.server
import json
import socketserver
import ssl
import struct
import threading

PAYLOAD = b"0123456789abcdef" * (64 * 1024)
OFFLINE = threading.Event()


class HTTP(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def reply(self, code=200, payload=b""):
        self.send_response(code)
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def do_GET(self):
        path = self.path.split("?", 1)[0]
        if path == "/status":
            self.reply(503 if OFFLINE.is_set() else 200)
        elif path == "/empty":
            self.reply()
        elif path == "/ip":
            self.reply(payload=json.dumps({"processedString": "127.0.0.1", "rawIspInfo": ""}).encode())
        elif path == "/download":
            self.reply(payload=PAYLOAD)
        else:
            self.reply(404)

    def do_POST(self):
        path = self.path.split("?", 1)[0]
        remaining = int(self.headers.get("Content-Length", "0"))
        while remaining > 0:
            data = self.rfile.read(min(remaining, 64 * 1024))
            if not data:
                return
            remaining -= len(data)
        if path == "/offline":
            OFFLINE.set()
        elif path == "/online":
            OFFLINE.clear()
        self.reply()

    def log_message(self, *_):
        pass


class DNS(socketserver.BaseRequestHandler):
    def handle(self):
        query, sock = self.request
        if len(query) < 17:
            return
        end = 12
        while end < len(query) and query[end]:
            end += query[end] + 1
        end += 5  # Terminator, type and class.
        if end > len(query):
            return
        header = query[:2] + struct.pack("!HHHHH", 0x8180, 1, 1, 0, 0)
        answer = struct.pack("!HHHIH4B", 0xC00C, 1, 1, 60, 4, 192, 0, 2, 10)
        sock.sendto(header + query[12:end] + answer, self.client_address)


if __name__ == "__main__":
    http_server = http.server.ThreadingHTTPServer(("0.0.0.0", 8000), HTTP)
    https = http.server.ThreadingHTTPServer(("0.0.0.0", 8443), HTTP)
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain("/tls/cert.pem", "/tls/key.pem")
    https.socket = context.wrap_socket(https.socket, server_side=True)
    dns = socketserver.UDPServer(("0.0.0.0", 5353), DNS)
    for server in (https, dns):
        threading.Thread(target=server.serve_forever, daemon=True).start()
    http_server.serve_forever()
