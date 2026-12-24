"""Walk through the three flows against a real provider, in a real browser.

Needs `make up`, `make port-forward` in another terminal, and a .env (see .env.example).
The output is safe to commit as a transcript: it shows a fingerprint, not the token.
"""

import hashlib
import json
import os
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

BASE_URL = os.environ.get("BASE_URL", "http://localhost:8080")
USER = os.environ.get("DEMO_USER", "demo-user")
# An endpoint that only answers with a valid token, to prove that ours is one.
WHOAMI = {
    "github": ("https://api.github.com/user", "login"),
    "gitlab": ("https://gitlab.com/api/v4/user", "username"),
    "google": ("https://openidconnect.googleapis.com/v1/userinfo", "sub"),
}


def call(method: str, url: str, body: dict | None = None, token: str | None = None) -> dict:
    headers = {"Content-Type": "application/json", "User-Agent": "integration-aggregator-demo"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    data = json.dumps(body).encode() if body is not None else None
    request = urllib.request.Request(url, data, headers, method=method)
    path = url.removeprefix(BASE_URL)
    try:
        with urllib.request.urlopen(request, timeout=40) as response:
            print(f"  {method} {path} -> {response.status}")
            return json.load(response)
    except urllib.error.HTTPError as error:
        sys.exit(f"  {method} {path} -> {error.code} {error.read().decode()}")
    except urllib.error.URLError as error:
        sys.exit(f"cannot reach {url}: {error.reason}. Is `make port-forward` running?")


def load_credentials(provider: str) -> tuple[str, str]:
    env_file = Path(__file__).resolve().parent.parent / ".env"
    values = dict(os.environ)
    if env_file.exists():
        for line in env_file.read_text().splitlines():
            key, separator, value = line.partition("=")
            if separator and not key.startswith("#"):
                values[key.strip()] = value.strip()
    prefix = provider.upper()
    client_id = values.get(f"{prefix}_CLIENT_ID", "")
    client_secret = values.get(f"{prefix}_CLIENT_SECRET", "")
    if not client_id or not client_secret:
        sys.exit(f"set {prefix}_CLIENT_ID and {prefix}_CLIENT_SECRET in .env")
    return client_id, client_secret


def main() -> None:
    provider = sys.argv[1]
    if provider not in WHOAMI:
        sys.exit(f"provider must be one of: {', '.join(WHOAMI)}")
    client_id, client_secret = load_credentials(provider)

    print(f"1. Register {provider}")
    body = {"name": provider, "client_id": client_id, "client_secret": client_secret}
    call("POST", f"{BASE_URL}/providers", body)

    print(f"2. Connect {USER}")
    started = call("POST", f"{BASE_URL}/providers/{provider}/users/{USER}/connect")
    print(f"\n  Open this URL and approve:\n\n  {started['auth_url']}\n")
    input('  Press Enter once the browser shows "connected"... ')

    print("3. Retrieve the token")
    result = call("GET", f"{BASE_URL}/{provider}/{USER}")
    while result["status"] == "pending":
        time.sleep(0.2)
        result = call("GET", f"{BASE_URL}/requests/{result['request_id']}")
    if result["status"] != "done":
        sys.exit(f"  failed: {result['error']}")
    token = result["token"]["access_token"]
    print(f"  token sha256 {hashlib.sha256(token.encode()).hexdigest()[:12]}...")

    print(f"4. Use the token at {provider}")
    url, field = WHOAMI[provider]
    print(f"  {provider} says this token belongs to: {call('GET', url, token=token)[field]}")


if __name__ == "__main__":
    main()
