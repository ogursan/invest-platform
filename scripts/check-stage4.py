#!/usr/bin/env python3
"""Stage 4 HTTP acceptance. CREATES problems, solutions, matches, pools and investments.

Python 3 stdlib only. Unique markers make repeat runs safe on populated databases.
Existing records are never changed/deleted. Requests and audit polling are bounded.
"""

import argparse
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
import json
import os
import re
import sys
from threading import Barrier
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

ROLES = {"region-1": "region", "region-2": "region", "expert-1": "expert",
         "technologist-1": "technologist", "technologist-2": "technologist",
         "investor-1": "investor", "investor-2": "investor"}
MAX = "9223372036854775807"
CARD = set("id problem_title solution_title target_amount funded_amount status created_at".split())
FULL = CARD | set("match_id problem_id solution_id region_id total_profit_amount".split())
OWN = CARD | {"my_invested_amount", "my_payout_amount"}
INVESTMENT = set("id created_at pool_id investor_id amount status".split())
EVENT = set("event_id name version occurred_at actor_id problem_id pool_id payload".split())


def require(value, message):
    if not value:
        raise AssertionError(message)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class Checks:
    def __init__(self, base_url, timeout=3):
        self.base_url = base_url.rstrip("/")
        self.timeout = timeout
        self.marker = "qa-stage4-" + uuid.uuid4().hex
        self.passed = self.failed = 0

    def request(self, path, user="expert-1", method="GET", body=None, *, raw=None,
                key=None, content_type="application/json", status=200):
        headers = {"X-User-Id": user, "X-Role": ROLES[user]}
        if content_type is not None:
            headers["Content-Type"] = content_type
        if key is not None:
            headers["Idempotency-Key"] = key
        data = raw if raw is not None else (json.dumps(body).encode() if body is not None else None)
        req = urllib.request.Request(self.base_url + path, data=data, headers=headers, method=method)
        try:
            response = urllib.request.build_opener(NoRedirect).open(req, timeout=self.timeout)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            data = response.read(16 * 1024 * 1024 + 1)
            require(len(data) <= 16 * 1024 * 1024, "response exceeds 16 MiB check limit")
            require(response.headers.get_content_type() == "application/json", "response is not JSON")
            require(status is None or response.status == status,
                    f"{method} {path} as {user}: expected {status}, got {response.status}: {data[:300]!r}")
            value = json.loads(data)
            require(isinstance(value, dict), "response is not object")
            return (response.status, value) if status is None else value

    def check(self, name, operation):
        try:
            operation()
        except (AssertionError, ValueError, KeyError, TypeError, OSError, urllib.error.URLError) as error:
            self.failed += 1
            print(f"FAIL {name}: {error}", flush=True)
            return False
        self.passed += 1
        print(f"PASS {name}", flush=True)
        return True

    def error(self, path, status, code, **kwargs):
        result = self.request(path, status=status, **kwargs)
        require(set(result) == {"error"} and set(result["error"]) == {"code", "message"}, "error schema")
        require(result["error"]["code"] == code, f"expected {code}, got {result}")
        require(isinstance(result["error"]["message"], str) and result["error"]["message"].strip(), "error message")

    def items(self, path, user="expert-1"):
        value = self.request(path, user)
        require(set(value) == {"items"} and isinstance(value["items"], list), "list schema")
        values = value["items"]
        event = path.startswith("/api/events")
        id_key, time_key = ("event_id", "occurred_at") if event else ("id", "created_at")
        keys = [(v[time_key], v[id_key]) for v in values]
        require(keys == sorted(keys) and len({v[id_key] for v in values}) == len(values), "list order/duplicates")
        return values

    def setup(self, target="1000000", region="region-1", tech="technologist-1", create=True, unselected=False):
        p = self.request("/api/problems", region, "POST",
                         {"title": self.marker, "description": "Очистка воды"}, status=201)
        s = self.request(f"/api/problems/{p['id']}/solutions", tech, "POST",
                         {"title": self.marker + " solution", "description": "Фильтрация"}, status=201)
        if unselected:
            self.request(f"/api/problems/{p['id']}/solutions", "technologist-2", "POST",
                         {"title": self.marker + " unselected", "description": "Другое решение"}, status=201)
        m = self.request(f"/api/problems/{p['id']}/matches", "expert-1", "POST",
                         {"solution_id": s["id"]}, status=201)
        pool = self.request("/api/pools", region, "POST", {"match_id": m["id"], "target_amount": target}, status=201) if create else None
        return p, s, m, pool

    def invest(self, pool, amount, key, user="investor-1", status=201):
        return self.request(f"/api/pools/{pool['id']}/investments", user, "POST", {"amount": amount}, key=key, status=status)

    def audit(self, pool=None, problem=None, user="expert-1"):
        query = urllib.parse.urlencode({k: v for k, v in (("pool_id", pool), ("problem_id", problem)) if v})
        return self.items("/api/events" + ("?" + query if query else ""), user)

    def await_audit(self, pool, count):
        deadline = time.monotonic() + 6
        while True:
            events = self.audit(pool)
            require(len(events) <= count, "extra success events")
            if len(events) == count:
                return events
            require(time.monotonic() < deadline, f"audit deadline: expected {count}, got {len(events)}")
            time.sleep(.1)

    def projection(self, pool, user, fields, funded, invested=None):
        value = self.request("/api/pools/" + pool["id"], user)
        require(set(value) == fields, f"pool fields as {user}: {set(value)}")
        require(value["funded_amount"] == funded and value["target_amount"] == pool["target_amount"], "pool money/state")
        require(value["status"] == ("funded" if funded == pool["target_amount"] else "open"), "pool status")
        for k, v in value.items():
            if k.endswith("_amount"):
                require(isinstance(v, str) and re.fullmatch(r"0|[1-9][0-9]*", v) and int(v) <= int(MAX), "noncanonical money")
        if invested is not None:
            require(value["my_invested_amount"] == invested and value["my_payout_amount"] == "0", "own totals")
        if "total_profit_amount" in fields:
            require(value["total_profit_amount"] == "0", "profit before stage 5")
        listed = [v for v in self.items("/api/pools", user) if v["id"] == pool["id"]]
        require(listed == [value], "list/detail projection differ")
        return value

    def run(self):
        p, s, m, pool = self.setup(unselected=True)
        q, _, _, other_pool = self.setup("100", "region-2", "technologist-2")
        path = "/api/pools/" + pool["id"]
        ipath = path + "/investments"
        unknown = self.marker + "-unknown"
        require(set(pool) == FULL and pool["region_id"] == "region-1"
                and pool["problem_id"] == p["id"] and pool["solution_id"] == s["id"]
                and pool["match_id"] == m["id"] and pool["funded_amount"] == "0", "created pool links")
        datetime.fromisoformat(pool["created_at"].replace("Z", "+00:00"))
        self.check("one pool per confirmed match", lambda: self.error("/api/pools", 409, "pool_already_exists",
                   user="region-1", method="POST", body={"match_id": m["id"], "target_amount": "1"}))
        self.check("foreign match hidden", lambda: self.error("/api/pools", 404, "not_found", user="region-2",
                   method="POST", body={"match_id": m["id"], "target_amount": "1"}))
        self.check("unknown/pre-match identifier rejected", lambda: self.error("/api/pools", 404, "not_found", user="region-1",
                   method="POST", body={"match_id": unknown, "target_amount": "1"}))
        for endpoint, allowed in (("/api/pools", "region"), (ipath, "investor")):
            for user, role in ROLES.items():
                if role != allowed:
                    self.check(f"role guard before format {endpoint} {user}", lambda e=endpoint,u=user:
                               self.error(e, 403, "forbidden", user=u, method="POST", raw=b"{", content_type=None))
        for user in ("region-2", "technologist-2"):
            self.check("hidden pool " + user, lambda u=user: self.error(path, 404, "not_found", user=u))
            self.check("hidden pool omitted from catalog " + user, lambda u=user: require(
                pool["id"] not in {v["id"] for v in self.items("/api/pools", u)}, "hidden list entry"))
        for user in ("region-1", "expert-1", "technologist-1", "investor-1", "investor-2"):
            self.check("open projection " + user, lambda u=user:
                       self.projection(pool, u, CARD if ROLES[u] == "investor" else FULL, "0"))
        for user in ("investor-1", "investor-2"):
            self.check("nonparticipant open investments empty " + user, lambda u=user: require(self.items(ipath,u) == [], "other investments"))
            self.check("open problem audit filter " + user, lambda u=user: require(self.audit(problem=p["id"],user=u) == [], "prefunding audit leak"))
        for user in ("technologist-1", "technologist-2"):
            self.check("technologist investments forbidden " + user, lambda u=user: self.error(ipath,403,"forbidden",user=u))
        self.check("region foreign investments hidden", lambda: self.error(ipath,404,"not_found",user="region-2"))
        self.check("investor direct problem forbidden", lambda: self.error("/api/problems/"+p["id"],403,"forbidden",user="investor-1"))

        for endpoint, user, field, valid in (("/api/pools","region-1","target_amount",{"match_id":m["id"],"target_amount":"1"}),
                                            (ipath,"investor-1","amount",{"amount":"1"})):
            invalid = [None, 1, 1.0, True, [], {}, "", "0", "00", "01", "-1", "+1", " 1", "1 ", "1.0", "1e3", "１", "9223372036854775808"]
            for value in invalid:
                self.check(f"invalid Money {field} {value!r}", lambda e=endpoint,u=user,f=field,b=valid,v=value:
                    self.error(e,400,"invalid_amount",user=u,method="POST",body={**b,f:v},key="invalid-money"))
            self.check("missing Money " + field, lambda e=endpoint,u=user,f=field,b=valid:
                self.error(e,400,"invalid_amount",user=u,method="POST",body={k:v for k,v in b.items() if k!=f},key="missing-money"))
            for raw in (b"null",b"[]",b"1",b"{",json.dumps(valid).encode()+b" {}",json.dumps({**valid,"investor_id":"investor-2"}).encode()):
                self.check(f"invalid JSON {endpoint} {raw[:25]!r}",lambda e=endpoint,u=user,r=raw:
                    self.error(e,400,"invalid_json",user=u,method="POST",raw=r,key="bad-json"))
            for ct in (None,"text/plain"):
                self.check(f"media type {endpoint} {ct}",lambda e=endpoint,u=user,c=ct,b=valid:
                    self.error(e,415,"unsupported_media_type",user=u,method="POST",body=b,key="media",content_type=c))
            self.check("body limit " + endpoint,lambda e=endpoint,u=user:
                self.error(e,413,"body_too_large",user=u,method="POST",raw=b" "*65537,key="size"))
        for body, code in (({"target_amount":"1"},"validation_error"),({"match_id":None,"target_amount":"1"},"validation_error"),
                           ({"match_id":"  ","target_amount":"1"},"validation_error"),({"match_id":5,"target_amount":"1"},"invalid_json")):
            self.check("match ID " + repr(body),lambda b=body,c=code:self.error("/api/pools",400,c,user="region-1",method="POST",body=b))
        for key,code in ((None,"idempotency_key_required"),("","idempotency_key_required"),("x"*129,"invalid_idempotency_key"),("bad/key","invalid_idempotency_key"),("bad key","invalid_idempotency_key")):
            self.check("invalid idempotency key " + repr(key),lambda k=key,c=code:self.error(ipath,400,c,user="investor-1",method="POST",body={"amount":"1"},key=k))
        self.check("overfund leaves failed key reusable",lambda:self.error(ipath,409,"pool_target_exceeded",user="investor-1",method="POST",body={"amount":"1000001"},key="happy"))
        a = self.invest(pool,"600000","happy")
        self.check("investment exact entity",lambda:require(set(a)==INVESTMENT and a["amount"]=="600000" and a["investor_id"]=="investor-1" and a["pool_id"]==pool["id"] and a["status"]=="accepted","investment schema"))
        self.check("same key identical replay",lambda:require(self.invest(pool,"600000","happy",status=200)==a,"replay changed"))
        self.check("same key different amount conflicts",lambda:self.error(ipath,409,"idempotency_conflict",user="investor-1",method="POST",body={"amount":"1"},key="happy"))
        self.check("own partial projection",lambda:self.projection(pool,"investor-1",OWN,"600000","600000"))
        self.check("other investor partial projection",lambda:self.projection(pool,"investor-2",CARD,"600000"))
        self.check("other investor cannot read contribution",lambda:require(self.items(ipath,"investor-2")==[],"contribution leaked"))
        self.check("over remaining target",lambda:self.error(ipath,409,"pool_target_exceeded",user="investor-2",method="POST",body={"amount":"400001"},key="happy"))
        b = self.invest(pool,"400000","happy","investor-2")
        self.check("happy funding equality",lambda:self.projection(pool,"region-1",FULL,"1000000"))
        for user,amount,item in (("investor-1","600000",a),("investor-2","400000",b)):
            self.check("funded own projection " + user,lambda u=user,v=amount:self.projection(pool,u,OWN,"1000000",v))
            self.check("own investment only " + user,lambda u=user,i=item:require(self.items(ipath,u)==[i],"foreign investment leak"))
            self.check("query cannot replace investment owner " + user,lambda u=user,i=item:require(self.items(ipath+"?user_id="+("investor-2" if u=="investor-1" else "investor-1"),u)==[i],"query owner spoof"))
            self.check("replay after funded " + user,lambda u=user,v=amount,i=item:require(self.invest(pool,v,"happy",u,200)==i,"closed replay changed"))
            self.check("new key after funded " + user,lambda u=user:self.error(ipath,409,"pool_closed",user=u,method="POST",body={"amount":"1"},key="new"))
        for user in ("region-1","expert-1"):
            self.check("all investments " + user,lambda u=user:require(self.items(ipath,u)==[a,b],"owner/expert missing investments"))

        def audit_privacy():
            events=self.await_audit(pool["id"],2)
            require({e["payload"]["investment_id"] for e in events}=={a["id"],b["id"]},"audit IDs")
            for event in events:
                who=event["actor_id"]
                first=who=="investor-1"
                require(set(event)==EVENT and type(event["version"]) is int and event["version"]==1 and event["name"]=="InvestmentAccepted" and event["problem_id"]==p["id"] and event["pool_id"]==pool["id"],"audit envelope")
                require(event["payload"]=={"investment_id":a["id"] if first else b["id"],"pool_id":pool["id"],"investor_id":who,"amount":"600000" if first else "400000","funded_amount":"600000" if first else "1000000","pool_status":"open" if first else "funded"},"audit payload")
            require(self.audit(pool["id"],user="region-1")==events,"region audit")
            for user in ("investor-1","investor-2"):
                own=[e for e in events if e["actor_id"]==user]
                require(self.audit(pool["id"],user=user)==own and self.audit(problem=p["id"],user=user)==own,"investor filtered audit leak")
                require(self.audit(pool["id"],p["id"],user)==own,"audit intersection")
                global_events=self.audit(user=user)
                require(all(
                    (e["name"]=="InvestmentAccepted" and set(e)==EVENT and e["actor_id"]==user
                     and e["payload"]["investor_id"]==user)
                    or (e["name"]=="ProfitDistributed" and set(e)==EVENT-{"actor_id","problem_id"}
                        and set(e["payload"])=={"distribution_id","pool_id","investor_id","invested_amount","amount"}
                        and e["payload"]["investor_id"]==user and e["payload"]["pool_id"]==e["pool_id"])
                    for e in global_events),"global investor audit leak")
            require(self.audit(pool["id"],user="technologist-1")==[],"technologist financial leak")
            require(all(e["name"] in ("ProblemPublished","SolutionMatched") for e in self.audit(user="technologist-1")),"global technologist financial leak")
            require(all(e["problem_id"]!=p["id"] for e in self.audit(user="region-2")),"global region leak")
            require(self.audit(pool["id"],q["id"])==[],"unrelated visible filters not intersection")
            require(self.audit(other_pool["id"],p["id"],"investor-1")==[],"investor visible unrelated filters")
            time.sleep(.3)
            require(self.audit(pool["id"])==events,"duplicate/failed operation event")
        self.check("audit exact payload, filters, global privacy and no duplicates",audit_privacy)
        for user in ("region-2","technologist-2"):
            self.check("hidden audit pool " + user,lambda u=user:self.error("/api/events?pool_id="+pool["id"],404,"not_found",user=u))
        for user in ROLES:
            self.check("unknown audit pool " + user,lambda u=user:self.error("/api/events?pool_id="+unknown,404,"not_found",user=u))

        def scope():
            _,_,_,v=self.setup("4")
            records=[self.invest(v,"1",k) for k in ("happy","A","a","x"*128)]
            require(len({r["id"] for r in records})==4,"distinct keys merged")
            self.projection(v,"investor-1",OWN,"4","4")
            require(self.invest(v,"1","A",status=200)==records[1],"case-sensitive scope replay")
            for endpoint in ("/api/pools/"+v["id"],"/api/pools/"+v["id"]+"/investments","/api/events?pool_id="+v["id"]):
                self.error(endpoint,404,"not_found",user="investor-2")
            self.error("/api/events?problem_id="+v["problem_id"],404,"not_found",user="investor-2")
            self.error("/api/pools/"+v["id"]+"/investments",404,"not_found",user="investor-2",method="POST",body={"amount":"1"},key="A")
            require(v["id"] not in {i["id"] for i in self.items("/api/pools","investor-2")},"funded nonparticipant catalog leak")
            self.await_audit(v["id"],4)
        self.check("key scope, case, 128 boundary, multiple investments, funded nonparticipant privacy",scope)

        def maximum():
            _,_,_,v=self.setup(MAX)
            self.invest(v,"9223372036854775806","max")
            self.error("/api/pools/"+v["id"]+"/investments",409,"pool_target_exceeded",user="investor-1",method="POST",body={"amount":MAX},key="overflow")
            self.invest(v,"1","last")
            self.projection(v,"investor-1",OWN,MAX,MAX)
            require(len(self.items("/api/pools/"+v["id"]+"/investments"))==2,"overflow inserted row")
            self.await_audit(v["id"],2)
        self.check("MaxInt64 target, exact accumulation, safe oversubscription",maximum)
        self.check("concurrent oversubscription transactional safety",lambda:self.race(False))
        self.check("concurrent same-key exactly one creation and one replay",lambda:self.race(True))

    def race(self, same_key):
        _,_,_,pool=self.setup("100")
        barrier = Barrier(2)
        def post(index):
            barrier.wait(timeout=5)
            key="shared" if same_key else "race-"+str(index)
            for attempt in range(4):
                status,payload=self.invest(pool,"60",key,status=None)
                if status!=503:
                    return status,payload
                require(payload["error"]["code"]=="temporarily_unavailable","503 error")
                time.sleep(.1)
            raise AssertionError("race retries exhausted")
        with ThreadPoolExecutor(max_workers=2) as workers:
            results=list(workers.map(post,range(2)))
        require(sorted(s for s,_ in results)==([200,201] if same_key else [201,409]),f"race results: {results}")
        if same_key:
            require(results[0][1]==results[1][1],"race replay not original")
        else:
            require(next(v for s,v in results if s==409)["error"]["code"]=="pool_target_exceeded","race loser code")
        records=self.items("/api/pools/"+pool["id"]+"/investments")
        require(len(records)==1 and records[0]["amount"]=="60","race duplicate investment")
        self.projection(pool,"investor-1",OWN,"60","60")
        self.await_audit(pool["id"],1)


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-url",default="http://127.0.0.1:"+os.environ.get("HOST_PORT","8080"))
    parser.add_argument("--timeout",type=float,default=3,help="per-request timeout, 0 < seconds <= 30")
    args=parser.parse_args()
    print("Checking URL: "+args.base_url,flush=True)
    url=urllib.parse.urlsplit(args.base_url)
    if url.scheme not in ("http","https") or not url.netloc or url.query or url.fragment:
        parser.error("--base-url must be an http(s) URL without query or fragment")
    if not 0<args.timeout<=30:
        parser.error("--timeout must be greater than zero and at most 30")
    checks=Checks(args.base_url,args.timeout)
    print(f"CREATES test problems, solutions, matches, pools and investments; marker={checks.marker}. Existing records stay unchanged.",flush=True)
    if not checks.check("service prerequisite",lambda:require(checks.request("/healthz")=={"status":"ok"},"unhealthy")):
        print("FAIL: remaining checks NOT_RUN; service prerequisite failed")
        return 1
    checks.check("scenario completed",checks.run)
    print(f"{'FAIL' if checks.failed else 'PASS'}: {checks.passed} passed, {checks.failed} failed")
    return int(bool(checks.failed))


if __name__=="__main__":
    sys.exit(main())
