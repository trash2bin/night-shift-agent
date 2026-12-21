import html
import json
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

DEFAULT_DATA = "/var/lib/inventory/shipments.json"


def read_listen():
    value = os.environ.get("INVENTORY_LISTEN", "")
    if not value:
        raise RuntimeError("INVENTORY_LISTEN is not set")
    host, sep, port = value.rpartition(":")
    if not sep or not host or not port.isdigit():
        raise RuntimeError("INVENTORY_LISTEN must be host:port")
    return host, int(port)


def load_shipments(path):
    with open(path, "r", encoding="utf-8") as handle:
        data = json.load(handle)
    if not isinstance(data, list):
        raise RuntimeError("shipments data must be a list")
    return data


class Handler(BaseHTTPRequestHandler):
    data_path = DEFAULT_DATA
    site = "default"

    def respond(self, status, body, content_type):
        if isinstance(body, str):
            body = body.encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def send_json(self, status, payload):
        self.respond(status, json.dumps(payload) + "\n", "application/json")

    def do_GET(self):
        path = self.path.split("?", 1)[0]
        if path == "/healthz":
            self.respond(200, "ok\n", "text/plain; charset=utf-8")
            return
        if path == "/":
            body = (
                "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">"
                "<title>Inventory API</title></head><body>"
                "<h1>Inventory API</h1>"
                f"<p>Site: {html.escape(self.site)}</p>"
                "<ul><li><a href=\"api/shipments\">Shipments</a></li></ul>"
                "</body></html>"
            )
            self.respond(200, body, "text/html; charset=utf-8")
            return
        if path == "/api/shipments":
            try:
                items = load_shipments(self.data_path)
            except Exception as exc:
                self.send_json(500, {"error": str(exc)})
                return
            self.send_json(200, items)
            return
        if path.startswith("/api/shipments/"):
            tail = path.rsplit("/", 1)[-1]
            try:
                items = load_shipments(self.data_path)
            except Exception as exc:
                self.send_json(500, {"error": str(exc)})
                return
            for item in items:
                if str(item.get("id")) == tail:
                    self.send_json(200, item)
                    return
            self.send_json(404, {"error": "not found"})
            return
        self.send_json(404, {"error": "not found"})


def check_runtime():
    runtime = os.environ.get("INVENTORY_RUNTIME", "/run/inventory")
    if not os.path.isdir(runtime):
        raise RuntimeError(f"runtime directory {runtime} is missing")
    return runtime


def main():
    try:
        check_runtime()
        host, port = read_listen()
    except Exception as exc:
        print(f"inventory-api: startup failed: {exc}", file=sys.stderr, flush=True)
        return 1
    data_path = os.environ.get("INVENTORY_DATA", DEFAULT_DATA)
    try:
        load_shipments(data_path)
    except Exception as exc:
        print(f"inventory-api: startup failed: shipments {data_path}: {exc}", file=sys.stderr, flush=True)
        return 1
    Handler.data_path = data_path
    Handler.site = os.environ.get("INVENTORY_SITE", "default")
    server = ThreadingHTTPServer((host, port), Handler)
    print(f"inventory-api listening on {host}:{port}", flush=True)
    print(f"inventory-api site {Handler.site}", flush=True)
    print(f"inventory-api data {data_path}", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    return 0


if __name__ == "__main__":
    sys.exit(main())
