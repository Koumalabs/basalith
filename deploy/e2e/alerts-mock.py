#!/usr/bin/env python3
# alerts-mock.py: runs inside the VM. Fake Telegram and fake Discord on
# 127.0.0.1:18089, for BASALITH_ALERTS_API_URL (docs/verify-modules.md).
#
# Each request adds a line to JOURNAL (default
# /var/lib/e2e-alertes/requetes.log):
#   <epoch> <channel> <path digest> <type> <title digest>
# - channel: telegram (/bot…/sendMessage) or discord (/api/webhooks/…);
# - path digest: 12 characters of sha256, never the path (it contains the
#   token or the webhook);
# - type: test, problem, reminder or resolved, deduced from the text;
# - title digest: 8 characters of sha256 of the problem's title, to tell two
#   problems apart without writing the message.
#   A "problem" and its "resolved" have the same title digest.
# The body is never written. Answer: 200 {"ok":true}, or the code given in
# the STATUS file (default /var/lib/e2e-alertes/status) if it exists.
import hashlib
import json
import os
import time
from http.server import BaseHTTPRequestHandler, HTTPServer

JOURNAL = os.environ.get("JOURNAL", "/var/lib/e2e-alertes/requetes.log")
STATUS = os.environ.get("STATUS", "/var/lib/e2e-alertes/status")


def h(s, n):
    return hashlib.sha256(s.encode()).hexdigest()[:n]


def kind(text):
    if "\nTest message:" in text:
        return "test"
    if "\nReminder (" in text:
        return "reminder"
    if "\nResolved:" in text:
        return "resolved"
    return "problem"


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(n)
        path = self.path.split("?", 1)[0]
        if path.startswith("/bot") and path.endswith("/sendMessage"):
            channel, field = "telegram", "text"
        elif path.startswith("/api/webhooks/"):
            channel, field = "discord", "content"
        else:
            channel, field = "unknown", ""
        try:
            text = json.loads(raw).get(field, "") if field else ""
        except ValueError:
            text = ""
        lines = text.split("\n")
        line = lines[1] if len(lines) > 1 else ""
        # "Problem: <title> - ...", "Reminder (for ...): <title> - ...",
        # "Resolved: <title>": only the title is hashed.
        title = line.split(": ", 1)[-1].split(" - ", 1)[0]
        with open(JOURNAL, "a") as f:
            f.write(f"{int(time.time())} {channel} {h(path, 12)} {kind(text)} {h(title, 8)}\n")
        code = 200
        try:
            with open(STATUS) as f:
                code = int(f.read().strip() or 200)
        except (OSError, ValueError):
            pass
        body = b'{"ok":true}'
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        # The default log would write the path (token, webhook).
        pass


if __name__ == "__main__":
    os.makedirs(os.path.dirname(JOURNAL), exist_ok=True)
    HTTPServer(("127.0.0.1", 18089), Handler).serve_forever()
