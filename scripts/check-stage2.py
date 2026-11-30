#!/usr/bin/env python3
"""Read-only HTTP acceptance checks for stage 2; Python standard library only."""

import argparse
import json
import sys
import urllib.error
import urllib.parse
import urllib.request


SEEDS = {
    "region-1": "region",
    "region-2": "region",
    "technologist-1": "technologist",
    "technologist-2": "technologist",
    "expert-1": "expert",
    "investor-1": "investor",
    "investor-2": "investor",
}
ROLES = ("region", "technologist", "expert", "investor")


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def require(condition, message):
    if not condition:
        raise AssertionError(message)


class Smoke:
    def __init__(self, base_url, timeout):
        self.base_url = base_url.rstrip("/")
        self.timeout = timeout
        self.opener = urllib.request.build_opener(NoRedirect)
        self.passed = 0
        self.failed = 0

    def request(self, path, status=200, headers=None, method="GET"):
        request = urllib.request.Request(
            self.base_url + path, headers=headers or {}, method=method
        )
        try:
            response = self.opener.open(request, timeout=self.timeout)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            body = response.read(65537)
            require(response.status == status,
                    f"{method} {path}: expected HTTP {status}, got "
                    f"{response.status}; body={body[:300]!r}")
            require(len(body) <= 65536, "response exceeds 64 KiB smoke limit")
            require(response.headers.get_content_type() == "application/json",
                    f"{method} {path}: expected application/json")
            if status == 405:
                allowed = {value.strip() for value in response.headers.get("Allow", "").split(",")}
                require("GET" in allowed and method not in allowed,
                        f"{method} {path}: invalid or missing Allow header")
        payload = json.loads(body)
        require(isinstance(payload, dict), "response must be a JSON object")
        return payload

    def check(self, name, operation):
        try:
            operation()
        except (AssertionError, ValueError, OSError, urllib.error.URLError) as error:
            self.failed += 1
            print(f"FAIL {name}: {error}")
            return False
        self.passed += 1
        print(f"PASS {name}")
        return True

    def error(self, path, status, code, headers=None, method="GET"):
        payload = self.request(path, status, headers, method)
        require(set(payload) == {"error"}, "expected only error envelope")
        error = payload["error"]
        require(isinstance(error, dict) and set(error) == {"code", "message"},
                "expected error.code and error.message")
        require(error["code"] == code,
                f"expected error code {code!r}, got {error['code']!r}")
        require(isinstance(error["message"], str) and error["message"].strip(),
                "error message must be a nonempty string")

    def health(self):
        require(self.request("/healthz") == {"status": "ok"},
                "health response differs from contract")

    def users(self):
        payload = self.request("/api/users")
        require(set(payload) == {"items"}, "users response must contain only items")
        items = payload["items"]
        require(isinstance(items, list) and len(items) == 7,
                "expected exactly seven seed users")
        seen = {}
        for item in items:
            require(isinstance(item, dict) and set(item) == {"id", "name", "role"},
                    "user must contain only id, name, role")
            require(all(isinstance(item[key], str) and item[key].strip()
                        for key in ("id", "name", "role")),
                    "user fields must be nonempty strings")
            require(item["id"] not in seen, f"duplicate user {item['id']!r}")
            seen[item["id"]] = item["role"]
        require(seen == SEEDS, f"seed users/roles differ: {seen!r}")
        return {item["id"]: item for item in items}

    def me(self, user_id, role, expected, query=""):
        payload = self.request("/api/me" + query, headers=auth(user_id, role))
        require(set(payload) == {"id", "name", "role"},
                "me must contain only id, name, role")
        require(payload["id"] == user_id and payload["role"] == role,
                f"identity changed: {payload!r}")
        require(isinstance(payload["name"], str) and payload["name"].strip(),
                "name must be a nonempty string")
        if expected is not None:
            require(payload == expected, "me differs from public seed record")


def auth(user_id, role):
    return {"X-User-Id": user_id, "X-Role": role}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", default="http://127.0.0.1:8080")
    parser.add_argument("--timeout", type=float, default=3.0,
                        help="per-request timeout in seconds (0 < value <= 30)")
    args = parser.parse_args()
    parsed = urllib.parse.urlsplit(args.base_url)
    if parsed.scheme not in ("http", "https") or not parsed.netloc or parsed.query or parsed.fragment:
        parser.error("--base-url must be an http(s) URL without query or fragment")
    if not 0 < args.timeout <= 30:
        parser.error("--timeout must be greater than zero and at most 30")
    smoke = Smoke(args.base_url, args.timeout)
    if not smoke.check("public health", smoke.health):
        print("FAIL: service prerequisite failed; remaining checks NOT_RUN")
        return 1

    users = {}
    smoke.check("exact seven public seed users", lambda: users.update(smoke.users()))
    for user_id, role in SEEDS.items():
        smoke.check(f"authenticated identity {user_id}",
                    lambda u=user_id, r=role: smoke.me(u, r, users.get(u)))
        for wrong_role in ROLES:
            if wrong_role != role:
                smoke.check(f"reject role spoof {user_id} as {wrong_role}",
                            lambda u=user_id, r=wrong_role: smoke.error(
                                "/api/me", 403, "role_mismatch", auth(u, r)))

    invalid_identities = (
        ("missing both headers", {}),
        ("missing role", {"X-User-Id": "region-1"}),
        ("missing user", {"X-Role": "region"}),
        ("empty user", auth("", "region")),
        ("empty role", auth("region-1", "")),
        ("unknown user", auth("qa-unknown-user", "region")),
        ("case-sensitive user", auth("REGION-1", "region")),
    )
    for name, headers in invalid_identities:
        smoke.check(name, lambda h=headers: smoke.error(
            "/api/me", 401, "unauthenticated", h))
    for role in ("admin", "Region"):
        smoke.check(f"reject unsupported/case-changed role {role}",
                    lambda r=role: smoke.error(
                        "/api/me", 403, "role_mismatch", auth("region-1", r)))

    query = "?user_id=region-1&role=region"
    smoke.check("query cannot authenticate", lambda: smoke.error(
        "/api/me" + query, 401, "unauthenticated"))
    smoke.check("query cannot replace unknown user", lambda: smoke.error(
        "/api/me" + query, 401, "unauthenticated", auth("qa-unknown-user", "region")))
    smoke.check("query cannot repair role mismatch", lambda: smoke.error(
        "/api/me" + query, 403, "role_mismatch", auth("investor-1", "region")))
    smoke.check("query cannot replace authenticated identity", lambda: smoke.me(
        "investor-1", "investor", users.get("investor-1"), query))

    valid = auth("region-1", "region")
    smoke.check("unknown protected route authenticates first", lambda: smoke.error(
        "/api/qa-unknown-route", 401, "unauthenticated"))
    smoke.check("unknown protected route checks role first", lambda: smoke.error(
        "/api/qa-unknown-route", 403, "role_mismatch", auth("region-1", "expert")))
    smoke.check("unknown protected route returns JSON 404", lambda: smoke.error(
        "/api/qa-unknown-route", 404, "not_found", valid))
    for method in ("POST", "PUT", "PATCH", "DELETE", "OPTIONS"):
        smoke.check(f"{method} authenticates before method rejection", lambda m=method: smoke.error(
            "/api/me", 401, "unauthenticated", method=m))
        smoke.check(f"{method} returns JSON 405", lambda m=method: smoke.error(
            "/api/me", 405, "method_not_allowed", valid, m))
    for path in ("/healthz", "/api/users"):
        smoke.check(f"POST {path} is not public", lambda p=path: smoke.error(
            p, 401, "unauthenticated", method="POST"))
        smoke.check(f"POST {path} returns JSON 405", lambda p=path: smoke.error(
            p, 405, "method_not_allowed", valid, "POST"))
    print(f"{'FAIL' if smoke.failed else 'PASS'}: {smoke.passed} passed, {smoke.failed} failed")
    return 1 if smoke.failed else 0


if __name__ == "__main__":
    sys.exit(main())
