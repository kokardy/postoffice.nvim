#!/usr/bin/env python3
"""Local mock HTTP server for VHS demo recording."""

import json
import os
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


class DemoHandler(BaseHTTPRequestHandler):
    def log_message(self, format, *args):  # noqa: A002
        return

    def _send_json(self, status_code: int, payload: dict, extra_headers: dict | None = None) -> None:
        body = (json.dumps(payload, indent=2) + "\n").encode("utf-8")
        self.send_response(status_code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        if extra_headers:
            for k, v in extra_headers.items():
                self.send_header(k, v)
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self) -> None:  # noqa: N802
        if self.path == "/health":
            self._send_json(200, {"ok": True})
            return
        self._send_json(404, {"error": "not found"})

    def do_POST(self) -> None:  # noqa: N802
        if self.path != "/api/v1/items":
            self._send_json(404, {"error": "not found"})
            return

        try:
            length = max(0, int(self.headers.get("Content-Length", "0")))
        except ValueError:
            length = 0
        raw = self.rfile.read(length) if length > 0 else b"{}"
        try:
            req_data = json.loads(raw.decode("utf-8"))
        except Exception:
            req_data = {}
        if not isinstance(req_data, dict):
            req_data = {}

        time.sleep(0.025)

        resp_payload = {
            "id": "item_01J9X4K2",
            "name": req_data.get("name", "postoffice.nvim"),
            "status": req_data.get("status", "published"),
            "trace_id": req_data.get("trace_id", ""),
            "created_at": "2026-12-19T06:30:00Z",
        }
        self._send_json(
            201,
            resp_payload,
            extra_headers={
                "X-Request-Id": "req-9f8e7d6c",
                "X-RateLimit-Remaining": "98",
            },
        )


def main() -> None:
    port = int(os.environ.get("POSTOFFICE_MOCK_PORT", "18923"))
    server = ThreadingHTTPServer(("127.0.0.1", port), DemoHandler)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        server.server_close()


if __name__ == "__main__":
    main()
