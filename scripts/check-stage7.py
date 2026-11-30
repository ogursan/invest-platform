#!/usr/bin/env python3
"""Persistence acceptance through public HTTP API; use only an isolated test DB.

Run prepare, restart the service without deleting its volume, then run verify
with the same state file and URL. Python stdlib; reuses stage 4 HTTP assertions.
"""
import argparse
import importlib.util
import json
from pathlib import Path
import sys
import time
import uuid

spec = importlib.util.spec_from_file_location("stage4", Path(__file__).with_name("check-stage4.py"))
stage4 = importlib.util.module_from_spec(spec)
spec.loader.exec_module(stage4)
require = stage4.require


def views(checks, state):
    problem, pool = state["problem_id"], state["pool_id"]
    result = {
        "problem": checks.request(f"/api/problems/{problem}", "region-1"),
        "solutions": checks.items(f"/api/problems/{problem}/solutions", "region-1"),
        "events": checks.audit(problem=problem, user="region-1"),
    }
    for user in ("region-1", "expert-1", "technologist-1", "investor-1", "investor-2"):
        result[f"pool:{user}"] = checks.request(f"/api/pools/{pool}", user)
    for user in ("region-1", "expert-1", "investor-1", "investor-2"):
        for resource in ("investments", "distributions"):
            result[f"{resource}:{user}"] = checks.items(f"/api/pools/{pool}/{resource}", user)
    for user in ("investor-1", "investor-2"):
        result[f"events:{user}"] = checks.audit(pool=pool, user=user)
    return result


def prepare(checks, path):
    require(not path.exists(), "state file already exists; choose a new path")
    require(path.parent.is_dir(), "state file parent directory does not exist")
    checks.marker = "qa-stage7-" + uuid.uuid4().hex
    problem, _, _, pool = checks.setup()
    state = {"version": 1, "base_url": checks.base_url,
             "problem_id": problem["id"], "pool_id": pool["id"], "commands": []}
    for user, amount in (("investor-1", "600000"), ("investor-2", "400000"), ("region-1", "100000")):
        resource = "profits" if user == "region-1" else "investments"
        endpoint = f"/api/pools/{pool['id']}/{resource}"
        key = checks.marker + "-" + user
        value = checks.request(endpoint, user, "POST", {"amount": amount}, key=key, status=201)
        state["commands"].append({"path": endpoint, "user": user, "amount": amount, "key": key, "result": value})
    distribution = state["commands"][-1]["result"]
    require(distribution["status"] == "completed" and distribution["profit_amount"] == "100000",
            "profit was not automatically distributed")
    require(distribution["payouts"] == [
        {"investor_id": "investor-1", "invested_amount": "600000", "amount": "60000"},
        {"investor_id": "investor-2", "invested_amount": "400000", "amount": "40000"},
    ], "incorrect payouts")
    deadline = time.monotonic() + 6
    while True:
        events = checks.audit(problem=problem["id"], user="region-1")
        require(len(events) <= 5, "duplicate success events")
        if len(events) == 5:
            break
        require(time.monotonic() < deadline, "audit delivery timeout")
        time.sleep(0.1)
    require(sorted(event["name"] for event in events) == sorted([
        "ProblemPublished", "SolutionMatched", "InvestmentAccepted", "InvestmentAccepted", "ProfitDistributed"
    ]), "incorrect event names")
    state["views"] = views(checks, state)
    require(state["views"]["pool:region-1"]["status"] == "funded", "pool is not funded")
    for user, amount in (("investor-1", "60000"), ("investor-2", "40000")):
        own = state["views"][f"distributions:{user}"]
        require(len(own) == 1 and own[0]["my_amount"] == amount, "incorrect own payout")
    with path.open("x", encoding="utf-8") as output:
        json.dump(state, output, ensure_ascii=False, indent=2)
        output.write("\n")
    print(f"PASS prepare: 60000/40000, 5 events, {len(state['views'])} views saved to {path}")
    print("Restart the isolated service without deleting its volume, then run verify.")


def verify(checks, path):
    state = json.loads(path.read_text(encoding="utf-8"))
    require(state["version"] == 1 and state["base_url"] == checks.base_url,
            "state version or base URL mismatch")
    require(views(checks, state) == state["views"], "persisted entities, projections or audit changed")
    for command in state["commands"]:
        result = checks.request(command["path"], command["user"], "POST",
                                {"amount": command["amount"]}, key=command["key"], status=200)
        require(result == command["result"], "replay returned a different result")
        checks.error(command["path"], 409, "idempotency_conflict", user=command["user"],
                     method="POST", body={"amount": "1"}, key=command["key"])
    # Allow asynchronous audit delivery to expose accidental events from replays.
    time.sleep(1)
    require(views(checks, state) == state["views"], "replay changed entities, projections or audit")
    print(f"PASS verify: {len(state['views'])} persisted views, 3 identical replays, 3 conflicts, no duplicates")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("phase", choices=("prepare", "verify"))
    parser.add_argument("--base-url", required=True, help="explicit URL of an isolated test service")
    parser.add_argument("--state-file", required=True, type=Path)
    args = parser.parse_args()
    checks = stage4.Checks(args.base_url)
    try:
        (prepare if args.phase == "prepare" else verify)(checks, args.state_file)
    except (AssertionError, OSError, ValueError, KeyError, TypeError) as error:
        print(f"FAIL {args.phase}: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
