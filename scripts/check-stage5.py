#!/usr/bin/env python3
"""Stage 5 HTTP acceptance; CREATES test data, never changes existing records.

Python 3 stdlib only; imports the adjacent stage 4 HTTP helpers.
Unique fixtures allow repeat runs on populated databases. Requests are bounded.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
import importlib.util
import json
import os
from pathlib import Path
import re
import sys
from threading import Barrier
import time
import urllib.parse
import uuid

spec = importlib.util.spec_from_file_location("stage4", Path(__file__).with_name("check-stage4.py"))
stage4 = importlib.util.module_from_spec(spec)
spec.loader.exec_module(stage4)
require = stage4.require
MAX = stage4.MAX
DISTRIBUTION = set("id created_at pool_id profit_amount total_invested status payouts".split())
OWN_DISTRIBUTION = set("id created_at pool_id status my_invested_amount my_amount".split())
OWN_EVENT = stage4.EVENT - {"actor_id", "problem_id"}
OWN_PAYLOAD = set("distribution_id pool_id investor_id invested_amount amount".split())


class Checks(stage4.Checks):
    def __init__(self, base_url, timeout=3):
        super().__init__(base_url, timeout)
        self.marker = "qa-stage5-" + uuid.uuid4().hex

    def profit(self, pool, amount, key, user="region-1", status=201):
        return self.request(f"/api/pools/{pool['id']}/profits", user, "POST", {"amount": amount}, key=key, status=status)

    def funded(self, amounts=("600000", "400000")):
        _, _, _, pool = self.setup(str(sum(map(int, amounts))))
        for index, amount in enumerate(amounts):
            self.invest(pool, amount, "fund-" + str(index), "investor-" + str(index % 2 + 1))
        return pool

    def distribution(self, value, pool, profit, payouts):
        require(set(value) == DISTRIBUTION, "full distribution fields")
        require(value["pool_id"] == pool["id"] and value["status"] == "completed", "distribution identity/status")
        require(value["profit_amount"] == profit and value["total_invested"] == pool["target_amount"], "distribution totals")
        expected = [dict(zip(("investor_id", "invested_amount", "amount"), p)) for p in payouts]
        require(value["payouts"] == expected, f"payouts: {value['payouts']}, expected {expected}")
        require(sum(int(p["amount"]) for p in value["payouts"]) == int(profit), "conservation of profit")

    def projections(self, pool, total, own):
        for user in ("region-1", "expert-1", "technologist-1", "investor-1", "investor-2"):
            value = self.request("/api/pools/" + pool["id"], user)
            if user in own:
                require(set(value) == stage4.OWN, "own pool field leak")
                require((value["my_invested_amount"], value["my_payout_amount"]) == own[user], "own cumulative totals")
            else:
                require(set(value) == stage4.FULL and value["total_profit_amount"] == total, "aggregate pool totals")
            require(value["status"] == "funded" and value["funded_amount"] == pool["target_amount"], "profit changed funded state")
            require([v for v in self.items("/api/pools", user) if v["id"] == pool["id"]] == [value], "catalog/detail mismatch")

    def privacy(self, pool, distributions, investment_count):
        path = "/api/pools/" + pool["id"] + "/distributions"
        events = self.await_audit(pool["id"], investment_count + len(distributions))
        profit_events = [e for e in events if e["name"] == "ProfitDistributed"]
        require(len(profit_events) == len(distributions), "profit event count")
        for user in ("region-1", "expert-1"):
            require(self.items(path, user) == distributions, "owner/expert distributions")
            require(self.audit(pool["id"], user=user) == events, "full event visibility")
        for event, distribution in zip(profit_events, distributions):
            require(set(event) == stage4.EVENT and event["actor_id"] == "region-1"
                    and event["problem_id"] == pool["problem_id"] and event["pool_id"] == pool["id"]
                    and type(event["version"]) is int and event["version"] == 1, "full profit envelope")
            require(event["payload"] == {"distribution_id": distribution["id"], **{k: distribution[k] for k in ("pool_id", "profit_amount", "total_invested", "payouts")}}, "full profit payload")
        for user in ("investor-1", "investor-2"):
            expected = []
            own_events = []
            for d in distributions:
                payout = next(p for p in d["payouts"] if p["investor_id"] == user)
                expected.append({k: d[k] for k in ("id", "pool_id", "created_at", "status")} | {"my_invested_amount": payout["invested_amount"], "my_amount": payout["amount"]})
            require(self.items(path, user) == expected and all(set(d) == OWN_DISTRIBUTION for d in expected), "own distribution leak")
            require(self.items(path + "?user_id=region-1", user) == expected, "query spoof")
            for event in events:
                if event["name"] == "InvestmentAccepted":
                    if event["actor_id"] == user:
                        own_events.append(event)
                else:
                    payout = next(p for p in event["payload"]["payouts"] if p["investor_id"] == user)
                    own_events.append({k: event[k] for k in OWN_EVENT - {"payload"}} | {"payload": {"distribution_id": event["payload"]["distribution_id"], "pool_id": pool["id"], **payout}})
            require(self.audit(pool["id"], user=user) == own_events, "pool audit projection")
            require(self.audit(problem=pool["problem_id"], user=user) == own_events, "problem audit projection")
            require(self.audit(pool["id"], pool["problem_id"], user) == own_events, "audit intersection projection")
            global_events = self.audit(user=user)
            for event in global_events:
                if event["name"] == "InvestmentAccepted":
                    require(set(event) == stage4.EVENT and event["actor_id"] == user and event["payload"]["investor_id"] == user, "global foreign investment")
                else:
                    require(event["name"] == "ProfitDistributed" and set(event) == OWN_EVENT
                            and set(event["payload"]) == OWN_PAYLOAD and event["payload"]["investor_id"] == user
                            and event["pool_id"] == event["payload"]["pool_id"], "global financial leak")
                    for key in ("amount", "invested_amount"):
                        amount = event["payload"][key]
                        require(isinstance(amount, str) and re.fullmatch(r"0|[1-9][0-9]*", amount) and int(amount) <= int(MAX), "audit money encoding")
            require([e for e in global_events if e["pool_id"] == pool["id"]] == own_events, "global/filtered mismatch")
        require(self.audit(pool["id"], user="technologist-1") == [], "technologist financial audit")
        require(all(e["name"] in ("ProblemPublished", "SolutionMatched") for e in self.audit(user="technologist-1")), "global technologist audit")
        require(all(e["pool_id"] != pool["id"] for e in self.audit(user="region-2")), "foreign region audit")
        for user in ("technologist-1", "technologist-2"):
            self.error(path, 403, "forbidden", user=user)
        self.error(path, 404, "not_found", user="region-2")

    def run(self):
        _, _, _, pool = self.setup()
        path = "/api/pools/" + pool["id"] + "/profits"
        for user in ("investor-1", "investor-2"):
            require(self.items(path.replace("profits", "distributions"), user) == [], "open nonparticipant distribution")
        self.check("profit requires funded pool and failed key remains reusable", lambda: self.error(path, 409, "pool_not_funded", user="region-1", method="POST", body={"amount": "100000"}, key="happy"))
        for user, role in stage4.ROLES.items():
            if role != "region":
                self.check("role before format " + user, lambda u=user: self.error(path, 403, "forbidden", user=u, method="POST", raw=b"{", content_type=None))
        invalid = [None, 1, 1.0, True, [], {}, "", "0", "00", "01", "-1", "+1", " 1", "1 ", "1.0", "1e3", "１", "9223372036854775808"]
        for value in invalid:
            self.check("invalid Money " + repr(value), lambda v=value: self.error(path, 400, "invalid_amount", user="region-1", method="POST", body={"amount": v}, key="invalid"))
        self.check("missing Money", lambda: self.error(path, 400, "invalid_amount", user="region-1", method="POST", body={}, key="invalid"))
        for raw in (b"null", b"[]", b"1", b"{", b'{"amount":"1"} {}', b'{"amount":"1","investor_id":"investor-2"}'):
            self.check("invalid JSON " + repr(raw), lambda r=raw: self.error(path, 400, "invalid_json", user="region-1", method="POST", raw=r, key="invalid"))
        for ct in (None, "text/plain"):
            self.check("media type " + repr(ct), lambda v=ct: self.error(path, 415, "unsupported_media_type", user="region-1", method="POST", body={"amount": "1"}, key="invalid", content_type=v))
        self.check("body limit", lambda: self.error(path, 413, "body_too_large", user="region-1", method="POST", raw=b" " * 65537, key="invalid"))
        for key, code in ((None, "idempotency_key_required"), ("", "idempotency_key_required"), ("x" * 129, "invalid_idempotency_key"), ("bad/key", "invalid_idempotency_key"), ("bad key", "invalid_idempotency_key"), ("é", "invalid_idempotency_key")):
            self.check("invalid key " + repr(key), lambda k=key,c=code: self.error(path, 400, c, user="region-1", method="POST", body={"amount": "1"}, key=k))
        self.invest(pool, "600000", "happy")
        self.invest(pool, "400000", "happy", "investor-2")
        a = self.profit(pool, "100000", "happy")
        self.check("automatic 60/40 distribution, investment/profit key independence", lambda: self.distribution(a, pool, "100000", [("investor-1", "600000", "60000"), ("investor-2", "400000", "40000")]))
        self.check("replay original", lambda: require(self.profit(pool, "100000", "happy", status=200) == a, "replay differs"))
        self.check("key conflict", lambda: self.error(path, 409, "idempotency_conflict", user="region-1", method="POST", body={"amount": "1"}, key="happy"))
        self.check("foreign region cannot replay", lambda: self.error(path, 404, "not_found", user="region-2", method="POST", body={"amount": "100000"}, key="happy"))
        b = self.profit(pool, "100000", "new-key")
        self.check("new key makes new distribution", lambda: require(a["id"] != b["id"], "new key reused result"))
        self.check("replay still original after later profit", lambda: require(self.profit(pool, "100000", "happy", status=200) == a, "replay selected latest distribution"))
        self.check("cumulative projections", lambda: self.projections(pool, "200000", {"investor-1": ("600000", "120000"), "investor-2": ("400000", "80000")}))
        self.check("full audit and exact private projections", lambda: self.privacy(pool, [a, b], 2))
        self.check("key scope and hidden nonparticipant", lambda: self.scope(pool))
        self.check("rounding, zero payout, multiple contributions and ASCII tie", self.rounding)
        self.check("MaxInt64 exact big product, overflow rollback and original replay", self.maximum)
        self.check("same key concurrency", lambda: self.race(True))
        self.check("different key concurrency cannot overflow", lambda: self.race(False))

    def scope(self, previous):
        pool = self.funded(("1",))
        records = [self.profit(pool, "1", key) for key in ("happy", "A", "a", "._:-", "x" * 128)]
        require(len({d["id"] for d in records}) == 5, "scope/case collision")
        require(self.profit(pool, "1", "A", status=200) == records[1], "case replay")
        self.await_audit(pool["id"], 6)
        for endpoint in ("/api/pools/" + pool["id"], "/api/pools/" + pool["id"] + "/distributions", "/api/events?pool_id=" + pool["id"], "/api/events?problem_id=" + pool["problem_id"]):
            self.error(endpoint, 404, "not_found", user="investor-2")
        require(all(e["pool_id"] != pool["id"] for e in self.audit(user="investor-2")), "global hidden profit leak")
        require(self.audit(pool["id"], previous["problem_id"], "investor-1") == [], "unrelated filter intersection")
        require(pool["id"] not in {p["id"] for p in self.items("/api/pools", "investor-2")}, "hidden pool catalog")

    def rounding(self):
        pool = self.funded(("1", "1", "1"))
        d = self.profit(pool, "2", "aggregate")
        self.distribution(d, pool, "2", [("investor-1", "2", "1"), ("investor-2", "1", "1")])
        self.privacy(pool, [d], 3)
        pool = self.funded(("1", "1"))
        d = self.profit(pool, "1", "tie")
        self.distribution(d, pool, "1", [("investor-1", "1", "1"), ("investor-2", "1", "0")])
        self.privacy(pool, [d], 2)

    def maximum(self):
        pool = self.funded((str(int(MAX) - 1), "1"))
        d = self.profit(pool, MAX, "max")
        self.distribution(d, pool, MAX, [("investor-1", str(int(MAX) - 1), str(int(MAX) - 1)), ("investor-2", "1", "1")])
        path = "/api/pools/" + pool["id"] + "/profits"
        self.error(path, 409, "amount_overflow", user="region-1", method="POST", body={"amount": "1"}, key="overflow")
        require(self.items(path.replace("profits", "distributions")) == [d], "overflow persisted distribution")
        require(self.profit(pool, MAX, "max", status=200) == d, "max replay checked overflow first")
        self.projections(pool, MAX, {"investor-1": (str(int(MAX) - 1), str(int(MAX) - 1)), "investor-2": ("1", "1")})
        self.privacy(pool, [d], 2)

    def race(self, same_key):
        pool = self.funded(("1",))
        barrier = Barrier(2)
        def post(index):
            barrier.wait(timeout=5)
            for _ in range(4):
                result = self.profit(pool, MAX, "shared" if same_key else "race-" + str(index), status=None)
                if result[0] != 503:
                    return result
                require(result[1]["error"]["code"] == "temporarily_unavailable", "503 schema")
                time.sleep(.1)
            raise AssertionError("bounded race retries exhausted")
        with ThreadPoolExecutor(max_workers=2) as workers:
            results = list(workers.map(post, range(2)))
        require(sorted(s for s, _ in results) == ([200, 201] if same_key else [201, 409]), f"race results {results}")
        if same_key:
            require(results[0][1] == results[1][1], "race differs")
        else:
            require(next(d for s, d in results if s == 409)["error"]["code"] == "amount_overflow", "race overflow code")
        records = self.items("/api/pools/" + pool["id"] + "/distributions")
        require(len(records) == 1 and records[0]["profit_amount"] == MAX, "race duplicate/lost money")
        require(self.request("/api/pools/" + pool["id"], "investor-1")["my_payout_amount"] == MAX, "race own total")
        self.await_audit(pool["id"], 2)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url", default="http://127.0.0.1:" + os.environ.get("HOST_PORT", "8080"))
    parser.add_argument("--timeout", type=float, default=3)
    args = parser.parse_args()
    url = urllib.parse.urlsplit(args.base_url)
    if url.scheme not in ("http", "https") or not url.netloc or url.query or url.fragment:
        parser.error("--base-url must be an http(s) URL without query or fragment")
    if not 0 < args.timeout <= 30:
        parser.error("--timeout must be greater than zero and at most 30")
    checks = Checks(args.base_url, args.timeout)
    print("Checking URL: " + args.base_url, flush=True)
    print(f"CREATES problems, solutions, matches, pools, investments and distributions; marker={checks.marker}. Existing records stay unchanged.", flush=True)
    if not checks.check("service prerequisite", lambda: require(checks.request("/healthz") == {"status": "ok"}, "unhealthy")):
        print("FAIL: remaining checks NOT_RUN; service prerequisite failed")
        return 1
    if not checks.check("scenario completed", checks.run):
        print("NOT_RUN: checks after failed scenario prerequisite")
    print(f"{'FAIL' if checks.failed else 'PASS'}: {checks.passed} passed, {checks.failed} failed")
    return int(bool(checks.failed))


if __name__ == "__main__":
    sys.exit(main())
