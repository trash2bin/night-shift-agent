#!/usr/bin/env python3
"""Storefront HTTP application backed by PostgreSQL; no admin listing endpoints."""
import html
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import psycopg2

REQUIRED_ENV = (
    "STORE_APP_LISTEN",
    "STORE_APP_DB_NAME",
    "STORE_APP_DB_USER",
)


def read_config():
    missing = [name for name in REQUIRED_ENV if not os.environ.get(name)]
    if missing:
        raise RuntimeError("missing required environment variables: " + ", ".join(missing))
    host, sep, port = os.environ["STORE_APP_LISTEN"].rpartition(":")
    if not sep or not host or not port.isdigit():
        raise RuntimeError("STORE_APP_LISTEN must be host:port")
    return host, int(port), os.environ["STORE_APP_DB_NAME"], os.environ["STORE_APP_DB_USER"]


def connect_db(db_name, db_user):
    return psycopg2.connect(host="/var/run/postgresql", dbname=db_name, user=db_user)


def render_page(title, body):
    return (
        "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">"
        f"<title>{html.escape(title)}</title></head>"
        f"<body><h1>{html.escape(title)}</h1>{body}</body></html>"
    ).encode("utf-8")


class Handler(BaseHTTPRequestHandler):
    db_name = ""
    db_user = ""

    def send_html(self, status, title, body):
        payload = render_page(title, body)
        self.send_response(status)
        self.send_header("Content-Type", "text/html; charset=utf-8")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def do_GET(self):
        path = self.path.split("?", 1)[0]
        if path == "/healthz":
            try:
                conn = connect_db(self.db_name, self.db_user)
                conn.close()
            except Exception:
                self.send_response(503)
                self.end_headers()
                self.wfile.write(b"database unavailable\n")
                return
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b"ok\n")
            return

        if path == "/":
            self.send_html(200, "Storefront", "<p>The storefront is running.</p>")
            return

        self.send_html(404, "Not found", "<p>Page not found.</p>")


def main():
    try:
        host, port, db_name, db_user = read_config()
        conn = connect_db(db_name, db_user)
        conn.close()
    except Exception as exc:
        print(f"store-app: startup failed: {exc}", file=sys.stderr, flush=True)
        return 1

    Handler.db_name = db_name
    Handler.db_user = db_user
    server = ThreadingHTTPServer((host, port), Handler)
    server.serve_forever()
    return 0


if __name__ == "__main__":
    sys.exit(main())
