"use strict";

(() => {
  const $ = (id) => document.getElementById(id);
  const roles = {region: "Регион", technologist: "Технолог", expert: "Эксперт", investor: "Инвестор"};
  const guidance = {
    region: "Публикуйте проблемы, создавайте пулы после матча и фиксируйте прибыль.",
    technologist: "Предлагайте решения опубликованных проблем и следите за своими проектами.",
    expert: "Выбирайте решение проблемы и подтверждайте матч.",
    investor: "Выбирайте открытые пулы, вносите долю и следите за своими начислениями."
  };
  const statuses = {published: "Принимает решения", matched: "Матч подтверждён", proposed: "Предложено", confirmed: "Подтверждено", open: "Идёт набор", funded: "Пул набран", completed: "Распределено", accepted: "Принято"};
  const eventNames = {ProblemPublished: "Проблема опубликована", SolutionMatched: "Матч подтверждён", InvestmentAccepted: "Взнос принят", ProfitDistributed: "Прибыль распределена"};
  let users = [], user = null, generation = 0, busy = false;
  let controller = null;
  const memoryPending = new Map();
  const money = (value) => BigInt(value).toLocaleString("ru-RU");
  const date = (value) => new Date(value).toLocaleString("ru-RU");
  function el(tag, text, cls) {
    const node = document.createElement(tag);
    if (text !== undefined) node.textContent = text;
    if (cls) node.className = cls;
    return node;
  }
  function message(id, text) { $(id).textContent = text; $(id).hidden = !text; }
  function button(text, fn, cls = "secondary") {
    const node = el("button", text, cls); node.type = "button"; node.addEventListener("click", fn); return node;
  }
  let textID = 0;
  function expandableText(title, description) {
    const node = el("div", undefined, "expandable-text");
    const preview = el("div", undefined, "text-preview"); preview.id = "text-preview-" + ++textID;
    title.classList.add("preview-title"); description.classList.add("preview-description");
    preview.append(title, description);
    const toggle = button("Подробнее", () => {
      const expanded = toggle.getAttribute("aria-expanded") !== "true";
      node.classList.toggle("expanded", expanded);
      toggle.setAttribute("aria-expanded", String(expanded));
      toggle.textContent = expanded ? "Свернуть" : "Подробнее";
      updateTextPreviews();
    }, "text-toggle");
    toggle.setAttribute("aria-expanded", "false"); toggle.setAttribute("aria-controls", preview.id);
    toggle.hidden = true; node.append(preview, toggle); return node;
  }
  function updateTextPreviews() {
    document.querySelectorAll(".expandable-text:not(.expanded)").forEach((node) => {
      node.querySelector(".text-toggle").hidden = !Array.from(node.querySelector(".text-preview").children)
        .some((part) => part.scrollHeight > part.clientHeight + 1);
    });
  }
  // Recheck wrapping after viewport changes; short texts need no disclosure control.
  new ResizeObserver(updateTextPreviews).observe($("workspace"));
  function section(title, subtitle) {
    const node = el("section", undefined, "section"); node.append(el("h2", title));
    if (subtitle) node.append(el("p", subtitle, "muted")); return node;
  }
  function empty(node, text) { node.append(el("p", text, "empty")); }
  function badge(status) { return el("span", statuses[status] || status, "badge " + status); }
  function metric(node, label, amount) {
    const item = el("div", undefined, "metric"); item.append(el("span", label), el("strong", money(amount))); node.append(item);
  }
  function field(form, name, label, multiline = false, value = "") {
    const wrap = el("label", label); const input = el(multiline ? "textarea" : "input");
    input.name = name; input.required = true; input.value = value;
    if (multiline) { input.rows = 3; input.maxLength = 8000; }
    else input.maxLength = name === "amount" || name === "target_amount" ? 19 : 400;
    if (name === "amount" || name === "target_amount") { input.inputMode = "numeric"; input.pattern = "[1-9][0-9]*"; }
    wrap.append(input); form.append(wrap); return input;
  }
  function form(label, fields, submit) {
    const node = el("form", undefined, "action-form");
    const fieldset = el("fieldset"); fieldset.append(el("legend", label));
    for (const f of fields) field(fieldset, ...f);
    const btn = el("button", label); btn.type = "submit"; fieldset.append(btn); node.append(fieldset);
    node.addEventListener("submit", async (event) => {
      event.preventDefault(); if (busy) return;
      const data = Object.fromEntries(new FormData(node));
      await mutate(node, () => submit(data));
    });
    return node;
  }
  async function api(path, actor, options = {}) {
    const headers = {"X-User-Id": actor.id, "X-Role": actor.role, ...options.headers};
    if (options.body) headers["Content-Type"] = "application/json";
    let response;
    try { response = await fetch(path, {credentials: "same-origin", cache: "no-store", ...options, headers}); }
    catch (error) {
      if (error.name === "AbortError") throw error;
      throw new Error("Нет связи с сервером. Повторите загрузку или сохранённую операцию с прежней суммой.");
    }
    let data;
    try { data = await response.json(); } catch { throw new Error("Не удалось прочитать ответ сервера. Обновите данные или повторите сохранённую операцию."); }
    if (!response.ok) {
      const error = new Error(data.error?.message || "Не удалось выполнить запрос");
      error.status = response.status; error.code = data.error?.code; throw error;
    }
    return data;
  }
  function post(path, data, actor, headers = {}) { return api(path, actor, {method: "POST", headers, body: JSON.stringify(data)}); }
  async function mutate(node, action) {
    if (busy) return;
    const epoch = generation; busy = true;
    node.querySelectorAll("fieldset, button").forEach((item) => { item.disabled = true; });
    message("error", ""); message("notice", "Сохраняем…");
    try {
      await action();
      if (epoch !== generation) return;
      message("notice", "Готово. Данные сохранены.");
      await refresh();
    } catch (error) {
      if (epoch === generation) {
        message("notice", ""); message("error", error.message || "Нет связи с сервером. Попробуйте ещё раз.");
      }
    } finally {
      busy = false;
      node.querySelectorAll("fieldset, button").forEach((item) => { item.disabled = false; });
    }
  }
  const pendingName = (actor, pool, kind) => "invest-cabinet:v1:" + actor.id + ":" + pool.id + ":" + kind;
  function readPending(name) {
    if (memoryPending.has(name)) return memoryPending.get(name);
    try {
      const saved = JSON.parse(localStorage.getItem(name) || "null");
      if (saved && typeof saved.key === "string" && /^[A-Za-z0-9._:-]{1,128}$/.test(saved.key) && typeof saved.amount === "string" && /^[1-9][0-9]*$/.test(saved.amount)) return saved;
    } catch { /* A blocked store is handled before making a financial request. */ }
    return null;
  }
  function savePending(name, value) {
    try { localStorage.setItem(name, JSON.stringify(value)); }
    catch { throw new Error("Для безопасного повтора операции разрешите хранение данных сайта в браузере. Запрос не отправлен."); }
    memoryPending.set(name, value);
  }
  function clearPending(name) {
    // Keep an already accepted key if persistent storage cannot be updated.
    try { localStorage.removeItem(name); memoryPending.delete(name); return true; }
    catch { return false; }
  }
  function financeForm(pool, kind, actor) {
    const name = pendingName(actor, pool, kind);
    let pending = readPending(name);
    const label = kind === "investments" ? "Внести долю" : "Зафиксировать прибыль";
    const node = form(label, [["amount", "Сумма, минорные единицы", false, pending?.amount || ""]], async (data) => {
      const epoch = generation;
      if (!pending) {
        if (!/^[1-9][0-9]*$/.test(data.amount) || BigInt(data.amount) > 9223372036854775807n) throw new Error("Введите целую положительную сумму до 9223372036854775807.");
        const next = {key: crypto.randomUUID(), amount: data.amount};
        savePending(name, next);
        pending = next;
      }
      input.value = pending.amount; input.readOnly = true;
      hint.textContent = "Операция сохранена. При потере связи повтор отправит ту же сумму без дубля.";
      try {
        await post("/api/pools/" + encodeURIComponent(pool.id) + "/" + kind, {amount: pending.amount}, actor, {"Idempotency-Key": pending.key});
        clearPending(name);
      } catch (error) {
        if (error.status >= 400 && error.status < 500 && error.status !== 408 && error.status !== 409) {
          if (clearPending(name)) { pending = null; input.readOnly = false; hint.textContent = "Запрос отклонён. Исправьте сумму и повторите."; }
        } else if (error.status === 409 && error.code !== "idempotency_conflict") {
          if (clearPending(name)) { pending = null; input.readOnly = false; hint.textContent = "Запрос отклонён. Обновите данные и проверьте сумму."; }
        }
        if (kind === "investments" && !pending && epoch === generation &&
            (error.code === "pool_target_exceeded" || error.code === "pool_closed" || error.code === "not_found")) {
          // Only a definite rejection permits replacing the saved financial amount.
          let remaining = 0n, available = false;
          try {
            if (error.code === "pool_target_exceeded") {
              const current = await api("/api/pools/" + encodeURIComponent(pool.id), actor);
              remaining = BigInt(current.target_amount) - BigInt(current.funded_amount);
              available = current.status === "open" && remaining > 0n;
            }
          } catch (limitError) {
            if (epoch !== generation) throw error;
            if (limitError.status !== 404) {
              hint.textContent = "Не удалось получить доступную сумму. Обновите данные и проверьте остаток пула.";
              throw error;
            }
          }
          if (epoch === generation) {
            input.value = available ? remaining.toString() : "0";
            input.disabled = !available;
            node.querySelector('button[type="submit"]').hidden = !available;
            hint.textContent = available
              ? "Установлена максимально доступная сумма. Проверьте её и нажмите «Внести долю» ещё раз."
              : "Пул больше не принимает взносы или недоступен. Обновите данные.";
          }
        }
        throw error;
      }
    });
    const input = node.querySelector("input"); input.readOnly = !!pending;
    const hint = el("p", pending ? "Есть операция без подтверждённого ответа. Повторите её с прежней суммой: дубль не создаётся." : kind === "profits" ? "Начисления появятся автоматически, пропорционально взносам." : "Взнос не должен превышать оставшуюся сумму набора.", "muted");
    node.append(hint); return node;
  }
  function renderProblems(problems, solutions, pools, actor) {
    const node = section(actor.role === "region" ? "Мои проблемы" : "Проблемы регионов", "Публикация проблемы → предложение решения → экспертный матч.");
    if (actor.role === "region") node.append(form("Опубликовать проблему", [["title", "Название проблемы"], ["description", "Описание проблемы", true]], (data) => post("/api/problems", data, actor)));
    if (!problems.length) empty(node, "Проблем пока нет.");
    const cards = el("div", undefined, "cards");
    for (const problem of problems) {
      const card = el("article", undefined, "card"); card.dataset.problemId = problem.id;
      card.append(badge(problem.status), expandableText(el("h3", problem.title), el("p", problem.description, "description")));
      const list = solutions.get(problem.id) || [];
      card.append(el("h4", "Решения"));
      if (!list.length) empty(card, actor.role === "technologist" ? "Ваших решений пока нет." : "Решений пока нет.");
      for (const solution of list) {
        const row = el("div", undefined, "solution");
        row.append(badge(solution.status), expandableText(el("strong", solution.title), el("p", solution.description, "description")));
        if (actor.role === "expert" && problem.status === "published") {
          const confirm = button("Подтвердить матч", () => mutate(row, () => post("/api/problems/" + encodeURIComponent(problem.id) + "/matches", {solution_id: solution.id}, actor)), "");
          row.append(confirm);
        }
        card.append(row);
      }
      if (actor.role === "technologist" && problem.status === "published") card.append(form("Предложить решение", [["title", "Название решения"], ["description", "Описание решения", true]], (data) => post("/api/problems/" + encodeURIComponent(problem.id) + "/solutions", data, actor)));
      if (actor.role === "region" && problem.match_id && !pools.some((pool) => pool.match_id === problem.match_id)) card.append(form("Создать пул", [["target_amount", "Целевая сумма, минорные единицы"]], (data) => post("/api/pools", {...data, match_id: problem.match_id}, actor)));
      cards.append(card);
    }
    node.append(cards); return node;
  }
  function table(headers, rows) {
    const wrap = el("div", undefined, "table-wrap"), node = el("table"), head = el("thead"), body = el("tbody"), tr = el("tr");
    headers.forEach((title) => { const th = el("th", title); th.scope = "col"; tr.append(th); }); head.append(tr);
    rows.forEach((row) => { const tr = el("tr"); row.forEach((value) => tr.append(el("td", value))); body.append(tr); });
    node.append(head, body); wrap.append(node); return wrap;
  }
  function renderFinancialDetails(node, investments, distributions, actor) {
    node.replaceChildren(); node.append(el("h4", actor.role === "investor" ? "Мои взносы" : "Взносы"));
    if (!investments.length) empty(node, "Взносов пока нет.");
    else node.append(table(actor.role === "investor" ? ["Дата", "Сумма"] : ["Дата", "Инвестор", "Сумма"], investments.map((item) => actor.role === "investor" ? [date(item.created_at), money(item.amount)] : [date(item.created_at), item.investor_id, money(item.amount)])));
    node.append(el("h4", actor.role === "investor" ? "Мои начисления" : "Распределения прибыли"));
    if (!distributions.length) empty(node, "Начислений пока нет.");
    for (const distribution of distributions) {
      if (actor.role === "investor") {
        const line = el("p", date(distribution.created_at) + " · Начислено " + money(distribution.my_amount), "payout");
        node.append(line);
      } else {
        node.append(el("p", date(distribution.created_at) + " · Прибыль " + money(distribution.profit_amount), "payout"));
        node.append(table(["Инвестор", "Вложено", "Начислено"], distribution.payouts.map((item) => [item.investor_id, money(item.invested_amount), money(item.amount)])));
      }
    }
  }
  function renderPools(pools, actor, epoch) {
    const node = section("Инвестиционные пулы", actor.role === "investor" ? "Открытые пулы и проекты с вашим участием." : "Состояние финансирования и результаты проектов.");
    if (!pools.length) empty(node, "Доступных пулов пока нет. Пул создаёт регион после подтверждения матча.");
    const cards = el("div", undefined, "cards");
    for (const pool of pools) {
      const card = el("article", undefined, "card"); card.dataset.poolId = pool.id;
      card.append(badge(pool.status), expandableText(el("h3", pool.problem_title), el("p", pool.solution_title, "muted")));
      const metrics = el("div", undefined, "metrics"); metric(metrics, "Собрано", pool.funded_amount); metric(metrics, "Цель", pool.target_amount);
      metric(metrics, "Осталось", (BigInt(pool.target_amount) - BigInt(pool.funded_amount)).toString());
      if (pool.total_profit_amount !== undefined) metric(metrics, "Прибыль", pool.total_profit_amount);
      if (pool.my_invested_amount !== undefined) { metric(metrics, "Мой вклад", pool.my_invested_amount); metric(metrics, "Мои начисления", pool.my_payout_amount); }
      card.append(metrics);
      if (actor.role === "investor" && (pool.status === "open" || readPending(pendingName(actor, pool, "investments")))) card.append(financeForm(pool, "investments", actor));
      if (actor.role === "region" && pool.status === "funded") card.append(financeForm(pool, "profits", actor));
      if (actor.role !== "technologist") {
        const details = el("details"), summary = el("summary", actor.role === "investor" ? "Мои взносы и начисления" : "Взносы и начисления"), content = el("div");
        let loading = false, loaded = false;
        details.append(summary, content);
        const load = async () => {
          if (loading || loaded || !details.open || epoch !== generation) return;
          loading = true; content.replaceChildren(el("p", "Загрузка…", "muted"));
          try {
            const base = "/api/pools/" + encodeURIComponent(pool.id);
            const [investments, distributions] = await Promise.all([api(base + "/investments", actor, {signal: controller.signal}), api(base + "/distributions", actor, {signal: controller.signal})]);
            if (epoch !== generation) return;
            renderFinancialDetails(content, investments.items, distributions.items, actor); loaded = true;
          } catch (error) {
            if (epoch === generation) content.replaceChildren(el("p", error.message, "error"), button("Повторить загрузку", load));
          } finally { loading = false; }
        };
        details.addEventListener("toggle", load); card.append(details);
      }
      cards.append(card);
    }
    node.append(cards); return node;
  }
  function renderEvents(events) {
    const node = section("Аудит событий", "Только события, доступные выбранному пользователю. Доставка может занять мгновение; используйте «Обновить данные».");
    if (!events.length) empty(node, "Доступных событий пока нет.");
    for (const event of events.slice().reverse()) {
      const item = el("details", undefined, "event"), summary = el("summary");
      summary.append(el("strong", eventNames[event.name] || event.name), el("span", date(event.occurred_at), "muted"));
      item.append(summary, el("pre", JSON.stringify(event, null, 2))); node.append(item);
    }
    return node;
  }
  async function refresh() {
    if (!user) return;
    const actor = {...user}; const epoch = ++generation;
    if (controller) controller.abort(); controller = new AbortController();
    const options = {signal: controller.signal};
    $("workspace").replaceChildren(el("p", "Загрузка данных…", "empty")); $("workspace").setAttribute("aria-busy", "true");
    message("error", ""); $("refresh").disabled = true;
    try {
      const [problems, pools, events] = await Promise.all([
        actor.role === "investor" ? Promise.resolve({items: []}) : api("/api/problems", actor, options),
        api("/api/pools", actor, options), api("/api/events", actor, options)
      ]);
      const solutionEntries = await Promise.all(problems.items.map(async (problem) => [problem.id, (await api("/api/problems/" + encodeURIComponent(problem.id) + "/solutions", actor, options)).items]));
      if (epoch !== generation) return;
      const content = document.createDocumentFragment();
      if (actor.role !== "investor") content.append(renderProblems(problems.items, new Map(solutionEntries), pools.items, actor));
      content.append(renderPools(pools.items, actor, epoch), renderEvents(events.items));
      $("workspace").replaceChildren(content);
      updateTextPreviews();
    } catch (error) {
      if (epoch !== generation) return;
      message("error", error.message || "Не удалось связаться с сервером.");
      $("workspace").replaceChildren(el("p", "Данные не загружены. Нажмите «Обновить данные», чтобы повторить.", "empty"));
    } finally {
      if (epoch === generation) { $("refresh").disabled = false; $("workspace").setAttribute("aria-busy", "false"); }
    }
  }
  function selectUser() {
    user = users.find((item) => item.id === $("user-select").value);
    $("role-description").textContent = guidance[user.role];
    message("notice", ""); message("error", ""); refresh();
  }
  async function start() {
    try {
      const response = await fetch("/api/users", {cache: "no-store", credentials: "same-origin"});
      if (!response.ok) throw new Error("Не удалось загрузить пользователей.");
      users = (await response.json()).items;
      if (!users.length) throw new Error("Нет доступных пользователей.");
      $("user-select").replaceChildren(...users.map((item) => { const option = el("option", item.name + " · " + roles[item.role] + " (" + item.id + ")"); option.value = item.id; return option; }));
      $("user-select").value = users.some((item) => item.id === "region-1") ? "region-1" : users[0].id;
      $("user-select").disabled = false; selectUser();
    } catch (error) {
      message("error", error instanceof TypeError ? "Нет связи с сервером. Повторите загрузку пользователей." : error.message || "Не удалось связаться с сервером.");
      $("workspace").replaceChildren(button("Повторить загрузку пользователей", start));
      $("workspace").setAttribute("aria-busy", "false");
    }
  }
  $("user-select").addEventListener("change", selectUser);
  $("refresh").addEventListener("click", () => { message("notice", ""); refresh(); });
  start();
})();
