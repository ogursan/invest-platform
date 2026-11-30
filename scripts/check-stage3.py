#!/usr/bin/env python3
"""Stage 3 HTTP checks. CREATES unique test problems, solutions and matches.

Uses Python 3 standard library; never modifies/deletes existing records. Repeated
runs are supported on a populated database. Audit delivery has a finite deadline.
"""

import argparse
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid


ROLES = {"region-1": "region", "region-2": "region",
         "technologist-1": "technologist", "technologist-2": "technologist",
         "expert-1": "expert", "investor-1": "investor"}


def require(condition, message):
    if not condition:
        raise AssertionError(message)


def timestamp(value):
    require(isinstance(value, str) and value.endswith("Z"), "expected UTC timestamp")
    datetime.fromisoformat(value[:-1] + "+00:00")


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class Checks:
    def __init__(self, base_url, timeout):
        self.base_url = base_url.rstrip("/")
        self.timeout = timeout
        self.marker = "qa-stage3-" + uuid.uuid4().hex
        self.passed = 0
        self.failed = 0

    def request(self, path, user="expert-1", method="GET", body=None,
                raw=None, content_type="application/json", status=200):
        headers = {"X-User-Id": user, "X-Role": ROLES[user]}
        if content_type is not None:
            headers["Content-Type"] = content_type
        data = raw if raw is not None else (
            json.dumps(body, ensure_ascii=False).encode() if body is not None else None)
        request = urllib.request.Request(self.base_url + path, data=data,
                                         headers=headers, method=method)
        # A separate opener per call also keeps concurrent requests independent.
        opener = urllib.request.build_opener(NoRedirect)
        try:
            response = opener.open(request, timeout=self.timeout)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            data = response.read(16 * 1024 * 1024 + 1)
            require(len(data) <= 16 * 1024 * 1024, "response exceeds 16 MiB check limit")
            require(response.headers.get_content_type() == "application/json",
                    f"{method} {path}: expected JSON response")
            require(status is None or response.status == status,
                    f"{method} {path}: expected {status}, got {response.status}: {data[:300]!r}")
            if response.status == 405:
                allowed = {v.strip() for v in response.headers.get("Allow", "").split(",")}
                require(bool(allowed - {""}) and method not in allowed, "missing/invalid Allow")
            payload = json.loads(data)
            require(isinstance(payload, dict), "expected response object")
            return (response.status, payload) if status is None else payload

    def check(self, name, operation):
        try:
            operation()
        except (AssertionError, ValueError, KeyError, TypeError, OSError,
                urllib.error.URLError) as error:
            self.failed += 1
            print(f"FAIL {name}: {error}", flush=True)
            return False
        self.passed += 1
        print(f"PASS {name}", flush=True)
        return True

    def error(self, path, status, code, **kwargs):
        payload = self.request(path, status=status, **kwargs)
        require(set(payload) == {"error"}, "expected error envelope")
        error = payload["error"]
        require(set(error) == {"code", "message"}, "expected error code/message")
        require(error["code"] == code, f"expected {code}, got {error['code']}")
        require(isinstance(error["message"], str) and error["message"].strip(),
                "expected nonempty error message")

    def items(self, path, user="expert-1", order="created_at", identifier="id"):
        payload = self.request(path, user=user)
        require(set(payload) == {"items"} and isinstance(payload["items"], list),
                "expected items array")
        items = payload["items"]
        keys = [(item[order], item[identifier]) for item in items]
        require(keys == sorted(keys), "list order differs from contract")
        require(len({item[identifier] for item in items}) == len(items), "duplicate IDs")
        return items

    def create_problem(self, suffix, user="region-1"):
        return self.request("/api/problems", user, "POST",
                            {"title": f"  {self.marker}-{suffix}  ",
                             "description": "  Очистка воды 🌊  "}, status=201)

    def solution(self, problem, user="technologist-1"):
        return self.request(f"/api/problems/{problem['id']}/solutions", user, "POST",
                            {"title": self.marker + "-solution", "description": "Фильтрация"},
                            status=201)

    def events(self, problem=None, user="expert-1"):
        path = "/api/events" + ("?problem_id=" + problem if problem else "")
        return self.items(path, user, "occurred_at", "event_id")

    def await_events(self, problem, count):
        deadline = time.monotonic() + 5
        while True:
            events = self.events(problem)
            require(len(events) <= count, f"unexpected extra events: {events!r}")
            if len(events) == count:
                return events
            require(time.monotonic() < deadline, f"audit deadline: expected {count}, got {events!r}")
            time.sleep(0.1)

    def entity(self, value, fields):
        require(set(value) == set(fields.split()), f"unexpected entity fields: {set(value)}")
        require(isinstance(value["id"], str) and value["id"] and value["id"].isascii(),
                "expected nonempty ASCII ID")
        timestamp(value["created_at"])

    def run(self):
        p = self.create_problem("main")
        q = self.create_problem("other", "region-2")
        s = self.solution(p)
        other = self.solution(p, "technologist-2")
        unrelated = self.solution(q)
        pid = p["id"]
        path = "/api/problems/" + pid
        unknown = self.marker + "-unknown"

        def initial():
            self.entity(p, "id created_at region_id title description status match_id")
            self.entity(s, "id created_at problem_id technologist_id title description status")
            require(p["status"] == "published" and p["match_id"] is None, "initial problem state")
            require(p["region_id"] == "region-1" and p["title"] == self.marker + "-main"
                    and p["description"] == "Очистка воды 🌊", "owner or text normalization")
            require(s["status"] == "proposed" and s["problem_id"] == pid
                    and s["technologist_id"] == "technologist-1", "initial solution state")
        self.check("created entities, ownership, normalization, states", initial)

        for user in ("region-1", "technologist-1", "technologist-2", "expert-1"):
            def visible(u=user):
                require(self.request(path, u) == p, "visible problem differs")
                ids = {x["id"] for x in self.items("/api/problems", u)}
                require(pid in ids, "own/visible problem omitted")
                require((q["id"] in ids) == (u != "region-1"), "problem list ownership")
                solutions = self.items(path + "/solutions", u)
                expected = {s["id"]} if u == "technologist-1" else (
                    {other["id"]} if u == "technologist-2" else {s["id"], other["id"]})
                require({x["id"] for x in solutions} == expected, "solution visibility")
            self.check("read projections " + user, visible)
        for suffix in ("", "/solutions"):
            self.check("foreign region hidden " + suffix,
                       lambda x=suffix: self.error(path + x, 404, "not_found", user="region-2"))
        for endpoint in ("/api/problems", path, path + "/solutions"):
            self.check("investor forbidden " + endpoint,
                       lambda x=endpoint: self.error(x, 403, "forbidden", user="investor-1"))
        for endpoint, owner, body in (("/api/problems", "region", {"title": "x", "description": "y"}),
                                      (path + "/solutions", "technologist", {"title": "x", "description": "y"}),
                                      (path + "/matches", "expert", {"solution_id": s["id"]})):
            for user in ("region-1", "technologist-1", "expert-1", "investor-1"):
                if ROLES[user] != owner:
                    self.check(f"write forbidden {user} {endpoint}",
                               lambda x=endpoint, u=user, b=body: self.error(
                                   x, 403, "forbidden", user=u, method="POST", body=b))
        for suffix in ("", "/solutions"):
            self.check("unknown read " + suffix, lambda x=suffix: self.error(
                "/api/problems/" + unknown + x, 404, "not_found"))
        self.check("unknown problem solution", lambda: self.error(
            "/api/problems/" + unknown + "/solutions", 404, "not_found",
            user="technologist-1", method="POST", body={"title": "x", "description": "y"}))
        self.check("unknown problem match", lambda: self.error(
            "/api/problems/" + unknown + "/matches", 404, "not_found", method="POST",
            body={"solution_id": s["id"]}))
        self.check("unknown solution match", lambda: self.error(path + "/matches", 404, "not_found",
            method="POST", body={"solution_id": unknown}))
        self.check("wrong solution relationship", lambda: self.error(
            path + "/matches", 409, "solution_problem_mismatch", method="POST",
            body={"solution_id": unrelated["id"]}))
        self.check("technologist with no own solution sees empty list", lambda: require(
            self.items("/api/problems/" + q["id"] + "/solutions", "technologist-2") == [],
            "foreign solutions leaked"))
        for endpoint in ("/api/problems", path, path + "/solutions", path + "/matches", "/api/events"):
            self.check("unsupported method " + endpoint, lambda x=endpoint:
                       self.error(x, 405, "method_not_allowed", method="DELETE"))

        def unicode_boundaries():
            title = self.marker + "я" * (200 - len(self.marker))
            body = {"title": title, "description": "🌊" * 4000}
            boundary = self.request("/api/problems", "region-1", "POST", body, status=201)
            solution = self.request("/api/problems/" + boundary["id"] + "/solutions",
                                    "technologist-1", "POST", body, status=201)
            require(all(value["title"] == title and value["description"] == body["description"]
                        for value in (boundary, solution)), "Unicode boundary text altered/rejected")
        self.check("Unicode title 200 and description 4000 accepted", unicode_boundaries)

        for endpoint, user, good in (("/api/problems", "region-1", {"title": "x", "description": "y"}),
                                     (path + "/solutions", "technologist-1", {"title": "x", "description": "y"}),
                                     (path + "/matches", "expert-1", {"solution_id": s["id"]})):
            field = next(iter(good))
            cases = [("unknown", {**good, "user_id": "region-2"}, "invalid_json"),
                     ("null", {**good, field: None}, "validation_error"),
                     ("type", {**good, field: 123}, "invalid_json"),
                     ("missing", {}, "validation_error"),
                     ("blank", {**good, field: "   "}, "validation_error")]
            if "description" in good:
                cases.extend([
                    ("description null", {**good, "description": None}, "validation_error"),
                    ("description type", {**good, "description": []}, "invalid_json"),
                    ("description blank", {**good, "description": "   "}, "validation_error"),
                ])
            for name, body, code in cases:
                self.check(f"JSON {name} {endpoint}", lambda x=endpoint, u=user, b=body, c=code:
                           self.error(x, 400, c, user=u, method="POST", body=b))
            for name, raw in (("trailing", json.dumps(good).encode() + b" {}"),
                              ("root null", b"null"), ("array", b"[]"), ("broken", b"{")):
                self.check(f"JSON {name} {endpoint}", lambda x=endpoint, u=user, b=raw:
                           self.error(x, 400, "invalid_json", user=u, method="POST", raw=b))
            for content_type in ("text/plain", None):
                self.check(f"content-type {content_type} {endpoint}", lambda x=endpoint, u=user, c=content_type:
                           self.error(x, 415, "unsupported_media_type", user=u, method="POST",
                                      body=good, content_type=c))
            self.check("body size " + endpoint, lambda x=endpoint, u=user:
                       self.error(x, 413, "body_too_large", user=u, method="POST", raw=b" " * 65537))
            if "title" in good:
                for field, length in (("title", 201), ("description", 4001)):
                    self.check(f"length {field} {endpoint}", lambda x=endpoint, u=user, f=field, n=length:
                               self.error(x, 400, "validation_error", user=u, method="POST",
                                          body={**good, f: "я" * n}))

        match = self.request(path + "/matches", "expert-1", "POST",
                             {"solution_id": s["id"]}, status=201)
        def matched():
            self.entity(match, "id created_at problem_id solution_id expert_id status")
            require(match["problem_id"] == pid and match["solution_id"] == s["id"]
                    and match["expert_id"] == "expert-1" and match["status"] == "confirmed", "match fields")
            updated = self.request(path)
            require(updated == {**p, "status": "matched", "match_id": match["id"]}, "problem transition")
            solutions = {x["id"]: x for x in self.items(path + "/solutions")}
            require(solutions[s["id"]] == {**s, "status": "matched"}, "selected transition")
            require(solutions[other["id"]] == other, "unselected changed")
        self.check("atomic match and exact states/links", matched)
        for sid in (s["id"], other["id"]):
            self.check("repeat match " + sid, lambda x=sid: self.error(path + "/matches", 409,
                "problem_already_matched", method="POST", body={"solution_id": x}))
        self.check("solution after match", lambda: self.error(path + "/solutions", 409,
            "problem_already_matched", user="technologist-1", method="POST",
            body={"title": "too late", "description": "too late"}))

        def audit():
            events = self.await_events(pid, 2)
            expected = {
                "ProblemPublished": ("region-1", {"problem_id": pid, "region_id": "region-1",
                                                    "title": p["title"], "description": p["description"]}),
                "SolutionMatched": ("expert-1", {"match_id": match["id"], "problem_id": pid,
                    "solution_id": s["id"], "technologist_id": "technologist-1", "expert_id": "expert-1"})}
            require({e["name"] for e in events} == set(expected), "unexpected event names")
            for event in events:
                require(set(event) == {"event_id", "name", "version", "occurred_at", "actor_id",
                                       "problem_id", "pool_id", "payload"}, "event envelope")
                actor, payload = expected[event["name"]]
                require(event["actor_id"] == actor and event["problem_id"] == pid
                        and event["pool_id"] is None and type(event["version"]) is int
                        and event["version"] == 1 and event["payload"] == payload, "event payload/metadata")
                require(isinstance(event["event_id"], str) and event["event_id"].isascii()
                        and event["event_id"], "event ID")
                timestamp(event["occurred_at"])
            for user in ("region-1", "expert-1", "technologist-1"):
                require(self.events(pid, user) == events, "full event projection " + user)
            require(self.events(pid, "technologist-2") == [e for e in events if e["name"] == "ProblemPublished"],
                    "other technologist received selected solution event")
            own_problem_ids = {x["id"] for x in self.items("/api/problems")
                               if x["title"].startswith(self.marker)}
            require(all(e.get("problem_id") not in own_problem_ids
                        for e in self.events(user="investor-1")),
                    "investor audit leaked this scenario’s problems")
            region_events = self.events(user="region-2")
            require(all(e["problem_id"] != pid for e in region_events), "foreign region event leak")
            all_tech = self.events(user="technologist-2")
            require(all(e["name"] == "ProblemPublished" or
                        (e["name"] == "SolutionMatched" and
                         e["payload"]["technologist_id"] == "technologist-2") for e in all_tech),
                    "technologist unfiltered audit leaked another solution")
            require(any(e["problem_id"] == pid and e["name"] == "ProblemPublished" for e in all_tech),
                    "technologist catalog event omitted")
            # Observe a second delivery cycle: rejected requests must not add success events.
            time.sleep(0.3)
            require(self.events(pid) == events, "rejected operation or retry added audit event")
        self.check("audit payloads, roles, filters, no rejected-operation events", audit)
        for query, user in (("problem_id=" + pid, "region-2"), ("problem_id=" + pid, "investor-1"),
                            ("problem_id=" + unknown, "expert-1"), ("pool_id=" + unknown, "expert-1"),
                            ("problem_id=" + pid + "&pool_id=" + unknown, "expert-1")):
            self.check("event filter hidden/unknown " + query + " " + user,
                       lambda q=query, u=user: self.error("/api/events?" + q, 404, "not_found", user=u))
        for user in ("region-1", "technologist-1", "investor-1"):
            self.check("unknown pool filter " + user, lambda u=user: self.error(
                "/api/events?pool_id=" + unknown, 404, "not_found", user=u))

        def concurrent():
            problem = self.create_problem("race")
            solutions = [self.solution(problem, u) for u in ("technologist-1", "technologist-2")]
            endpoint = "/api/problems/" + problem["id"] + "/matches"
            def attempt(solution):
                return self.request(endpoint, "expert-1", "POST", {"solution_id": solution["id"]}, status=None)
            with ThreadPoolExecutor(max_workers=2) as executor:
                results = list(executor.map(attempt, solutions))
            require(sorted(status for status, _ in results) == [201, 409], f"race results: {results!r}")
            winner = next(body for status, body in results if status == 201)
            loser = next(body for status, body in results if status == 409)
            require(loser["error"]["code"] == "problem_already_matched", "loser error code")
            current = self.request("/api/problems/" + problem["id"])
            require(current["match_id"] == winner["id"] and current["status"] == "matched", "race problem")
            rows = self.items("/api/problems/" + problem["id"] + "/solutions")
            require([r["id"] for r in rows if r["status"] == "matched"] == [winner["solution_id"]],
                    "race did not select exactly one solution")
            events = self.await_events(problem["id"], 2)
            require(sum(e["name"] == "SolutionMatched" and e["payload"]["match_id"] == winner["id"]
                        for e in events) == 1, "race audit winner count")
        self.check("concurrent matches have one winner, consistent states and audit", concurrent)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", default="http://127.0.0.1:" + os.environ.get("HOST_PORT", "8080"))
    parser.add_argument("--timeout", type=float, default=3, help="per-request timeout, 0 < seconds <= 30")
    args = parser.parse_args()
    print(f"Checking URL: {args.base_url}", flush=True)
    parsed = urllib.parse.urlsplit(args.base_url)
    if parsed.scheme not in ("http", "https") or not parsed.netloc or parsed.query or parsed.fragment:
        parser.error("--base-url must be an http(s) URL without query or fragment")
    if not 0 < args.timeout <= 30:
        parser.error("--timeout must be greater than zero and at most 30")
    checks = Checks(args.base_url, args.timeout)
    print(f"CREATES test problems, solutions and matches; marker={checks.marker}. Existing records stay unchanged.", flush=True)
    def health():
        require(checks.request("/healthz") == {"status": "ok"}, "service is not healthy")
    if not checks.check("service prerequisite", health):
        print("FAIL: remaining checks NOT_RUN; service prerequisite failed")
        return 1
    checks.check("scenario completed", checks.run)
    print(f"{'FAIL' if checks.failed else 'PASS'}: {checks.passed} passed, {checks.failed} failed")
    return int(bool(checks.failed))


if __name__ == "__main__":
    sys.exit(main())
