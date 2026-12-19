#!/usr/bin/env python3
"""Учебное веб-приложение: показывает пользователей и бонусы из PostgreSQL."""
import html
import os
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import psycopg2

REQUIRED_ENV = (
    "LAB_APP_LISTEN",
    "LAB_APP_DB_NAME",
    "LAB_APP_DB_USER",
)


def read_config():
    missing = [name for name in REQUIRED_ENV if not os.environ.get(name)]
    if missing:
        raise RuntimeError("missing required environment variables: " + ", ".join(missing))
    host, sep, port = os.environ["LAB_APP_LISTEN"].rpartition(":")
    if not sep or not host or not port.isdigit():
        raise RuntimeError("LAB_APP_LISTEN must be host:port")
    return host, int(port), os.environ["LAB_APP_DB_NAME"], os.environ["LAB_APP_DB_USER"]


def connect_db(db_name, db_user):
    return psycopg2.connect(
        host="/var/run/postgresql",
        dbname=db_name,
        user=db_user,
    )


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
            except Exception as exc:
                self.send_response(503)
                self.end_headers()
                self.wfile.write(f"database unavailable: {exc}\n".encode("utf-8"))
                return
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b"ok\n")
            return

        if path not in ("/", "/users", "/bonuses"):
            self.send_html(404, "Not found", "<p>Page not found.</p>")
            return

        try:
            conn = connect_db(self.db_name, self.db_user)
            try:
                with conn.cursor() as cur:
                    if path == "/":
                        cur.execute(
                            "SELECT count(*), count(*) FILTER (WHERE is_test), "
                            "coalesce(sum(bonus_balance), 0) FROM users"
                        )
                        users, test_users, bonus_total = cur.fetchone()
                        cur.execute("SELECT count(*) FROM bonus_ledger")
                        ledger_rows = cur.fetchone()[0]
                        body = (
                            "<p>Lab storefront application is running on PostgreSQL.</p>"
                            "<ul>"
                            f"<li>Users: {users}</li>"
                            f"<li>Test users: {test_users}</li>"
                            f"<li>Bonus balance total: {bonus_total}</li>"
                            f"<li>Bonus ledger rows: {ledger_rows}</li>"
                            "</ul>"
                            "<p><a href=\"users\">Users</a> | "
                            "<a href=\"bonuses\">Bonus ledger</a></p>"
                        )
                        self.send_html(200, "Lab Storefront", body)
                        return

                    if path == "/users":
                        cur.execute(
                            "SELECT id, email, display_name, is_test, bonus_balance "
                            "FROM users ORDER BY id"
                        )
                        rows = cur.fetchall()
                        body = ["<table border=\"1\"><tr>"
                                "<th>id</th><th>email</th><th>name</th>"
                                "<th>test</th><th>bonus</th></tr>"]
                        for row in rows:
                            body.append(
                                "<tr>"
                                + "".join(f"<td>{html.escape(str(value))}</td>" for value in row)
                                + "</tr>"
                            )
                        body.append("</table>")
                        self.send_html(200, "Users", "".join(body))
                        return

                    cur.execute(
                        "SELECT l.id, u.email, l.amount, l.reason, l.created_at "
                        "FROM bonus_ledger l JOIN users u ON u.id = l.user_id "
                        "ORDER BY l.id"
                    )
                    rows = cur.fetchall()
                    body = ["<table border=\"1\"><tr>"
                            "<th>id</th><th>email</th><th>amount</th>"
                            "<th>reason</th><th>created_at</th></tr>"]
                    for row in rows:
                        body.append(
                            "<tr>"
                            + "".join(f"<td>{html.escape(str(value))}</td>" for value in row)
                            + "</tr>"
                        )
                    body.append("</table>")
                    self.send_html(200, "Bonus ledger", "".join(body))
            finally:
                conn.close()
        except Exception as exc:
            self.send_html(503, "Database unavailable", f"<p>{html.escape(str(exc))}</p>")


def main():
    try:
        host, port, db_name, db_user = read_config()
        conn = connect_db(db_name, db_user)
        conn.close()
    except Exception as exc:
        print(f"lab-app: startup failed: {exc}", file=sys.stderr, flush=True)
        return 1

    Handler.db_name = db_name
    Handler.db_user = db_user
    server = ThreadingHTTPServer((host, port), Handler)
    server.serve_forever()
    return 0


if __name__ == "__main__":
    sys.exit(main())
