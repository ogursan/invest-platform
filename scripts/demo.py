#!/usr/bin/env python3
"""Run one complete example against an explicitly selected service (Python stdlib).

Every invocation creates a new problem and its related records, without cleanup.
Use a separate demonstration database; a failed run may leave partial demo data.
"""

import argparse
from collections import Counter
import json
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid


ROLES = {
    "region-1": "region", "technologist-1": "technologist", "expert-1": "expert",
    "investor-1": "investor", "investor-2": "investor",
}


def require(condition, message):
    if not condition:
        raise ValueError(message)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class Demo:
    def __init__(self, base_url):
        self.base_url = base_url.rstrip("/")
        self.client = urllib.request.build_opener(NoRedirect)

    def request(self, path, user="region-1", body=None, key=None):
        method = "GET" if body is None else "POST"
        expected = 200 if body is None else 201
        headers = {"X-User-Id": user, "X-Role": ROLES[user]}
        data = None
        if body is not None:
            headers["Content-Type"] = "application/json"
            data = json.dumps(body).encode("utf-8")
        if key is not None:
            headers["Idempotency-Key"] = key
        request = urllib.request.Request(self.base_url + path, data, headers, method=method)
        try:
            response = self.client.open(request, timeout=3)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            raw = response.read(1024 * 1024 + 1)
            require(len(raw) <= 1024 * 1024, f"{method} {path}: ответ больше 1 MiB")
            require(response.status == expected,
                    f"{method} {path}: ожидался HTTP {expected}, получен {response.status}: "
                    + raw[:300].decode("utf-8", errors="replace"))
            value = json.loads(raw)
            require(isinstance(value, dict), f"{method} {path}: ожидался JSON-объект")
            return value

    def run(self):
        marker = uuid.uuid4().hex[:8]
        problem = self.request("/api/problems", body={
            "title": f"Томская область, очистка воды — демо {marker}",
            "description": "Нужна технология очистки воды для региона.",
        })
        problem_id = problem["id"]
        print(f"1. Регион опубликовал проблему: {problem_id}", flush=True)

        solution = self.request(f"/api/problems/{problem_id}/solutions", "technologist-1", {
            "title": "Модульная очистка воды", "description": "Предлагаем пилотную установку.",
        })
        print(f"2. Технолог предложил решение: {solution['id']}", flush=True)
        match = self.request(f"/api/problems/{problem_id}/matches", "expert-1",
                             {"solution_id": solution["id"]})
        require(match["status"] == "confirmed", "Матч не подтверждён")
        print(f"3. Эксперт подтвердил матч: {match['id']}", flush=True)

        pool = self.request("/api/pools", body={"match_id": match["id"], "target_amount": "1000000"})
        pool_id = pool["id"]
        pool_path = f"/api/pools/{pool_id}"
        print(f"4. Создан пул на 1000000: {pool_id}", flush=True)
        investments = []
        for user, amount in (("investor-1", "600000"), ("investor-2", "400000")):
            key = f"demo-{user}"
            investment = self.request(pool_path + "/investments", user, {"amount": amount}, key)
            require(investment["amount"] == amount and investment["investor_id"] == user,
                    "Принятый взнос не соответствует запросу")
            investments.append({"id": investment["id"], "investor_id": user, "key": key})
            print(f"5. {user} внёс {amount}: {investment['id']} (ключ {key})", flush=True)
        funded = self.request(pool_path)
        require(funded["status"] == "funded" and funded["funded_amount"] == "1000000",
                "Пул не набран полностью")

        distribution = self.request(pool_path + "/profits", body={"amount": "100000"}, key="demo-profit")
        expected_payouts = [
            {"investor_id": "investor-1", "invested_amount": "600000", "amount": "60000"},
            {"investor_id": "investor-2", "invested_amount": "400000", "amount": "40000"},
        ]
        require(distribution["status"] == "completed" and distribution["profit_amount"] == "100000"
                and distribution["total_invested"] == "1000000"
                and distribution["payouts"] == expected_payouts,
                "Автоматические начисления отличаются от 60000/40000")
        print(f"6. Прибыль 100000 распределена автоматически: {distribution['id']} (ключ demo-profit)", flush=True)

        own_fields = {"id", "created_at", "pool_id", "status", "my_invested_amount", "my_amount"}
        for payout in expected_payouts:
            user = payout["investor_id"]
            items = self.request(pool_path + "/distributions", user)["items"]
            require(len(items) == 1 and set(items[0]) == own_fields
                    and items[0]["id"] == distribution["id"]
                    and items[0]["my_amount"] == payout["amount"]
                    and items[0]["my_invested_amount"] == payout["invested_amount"],
                    f"{user}: неверная собственная проекция начисления")
            print(f"7. {user} видит своё начисление {payout['amount']}", flush=True)

        expected_events = Counter({"ProblemPublished": 1, "SolutionMatched": 1,
                                   "InvestmentAccepted": 2, "ProfitDistributed": 1})
        deadline = time.monotonic() + 5
        while True:
            events = self.request(f"/api/events?problem_id={urllib.parse.quote(problem_id, safe='')}")["items"]
            if len(events) >= 5 or time.monotonic() >= deadline:
                break
            time.sleep(0.1)
        require(Counter(event["name"] for event in events) == expected_events
                and len({event["event_id"] for event in events}) == 5
                and all(event["problem_id"] == problem_id for event in events),
                "Аудит не содержит ровно пять ожидаемых событий без дублей")
        print("8. Аудит: публикация, матч, два взноса и распределение — 5 событий", flush=True)
        print("RESULT " + json.dumps({
            "problem_id": problem_id, "solution_id": solution["id"], "match_id": match["id"],
            "pool_id": pool_id, "investments": investments,
            "distribution_id": distribution["id"], "profit_key": "demo-profit",
            "payouts": expected_payouts,
        }, ensure_ascii=False), flush=True)
        print("PASS: цель 1000000, взносы 600000/400000, прибыль 100000, начисления 60000/40000.")


def main():
    parser = argparse.ArgumentParser(description="Полный демо-сценарий; каждый запуск создаёт новые записи.")
    parser.add_argument("--base-url", required=True, help="адрес отдельного демонстрационного стенда, например http://127.0.0.1:18099")
    args = parser.parse_args()
    try:
        url = urllib.parse.urlsplit(args.base_url)
        require(url.scheme in ("http", "https") and url.hostname and url.path in ("", "/")
                and not url.query and not url.fragment and not url.username and not url.password,
                "--base-url должен быть HTTP(S)-адресом сервиса без пути, query и учётных данных")
        Demo(args.base_url).run()
    except (OSError, urllib.error.URLError, ValueError, KeyError, TypeError) as error:
        print(f"FAIL: {error}\nДемо остановлено; уже созданные записи сохранены.", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
