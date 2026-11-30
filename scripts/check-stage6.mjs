#!/usr/bin/env node
/** Browser acceptance for stage 6. Creates unique test records; never deletes existing data.
 * Dependency: Playwright 1.65.1, installed outside the application; a local Chrome browser.
 * PLAYWRIGHT_MODULE=/absolute/path/playwright/index.mjs node scripts/check-stage6.mjs --base-url http://127.0.0.1:8888
 */
import assert from 'node:assert/strict';
import {mkdir} from 'node:fs/promises';
import {resolve} from 'node:path';
import {pathToFileURL} from 'node:url';
import {randomUUID} from 'node:crypto';

const args = process.argv.slice(2);
let baseURL = process.env.BASE_URL || `http://127.0.0.1:${process.env.HOST_PORT || '8080'}`;
for (let i = 0; i < args.length; i++) {
  if (args[i] === '--base-url' && args[i + 1]) baseURL = args[++i];
  else throw new Error('Usage: node scripts/check-stage6.mjs [--base-url URL]');
}
baseURL = baseURL.replace(/\/$/, '');
const moduleName = process.env.PLAYWRIGHT_MODULE;
if (!moduleName) throw new Error('Set PLAYWRIGHT_MODULE to the installed playwright/index.mjs; see README.');
const {chromium} = await import(pathToFileURL(resolve(moduleName)).href);
const artifactDir = process.env.QA_ARTIFACT_DIR;
if (artifactDir) await mkdir(artifactDir, {recursive: true});
const browser = await chromium.launch({headless: true, ...(process.env.CHROME_EXECUTABLE ? {executablePath: process.env.CHROME_EXECUTABLE} : {channel: 'chrome'})});
const context = await browser.newContext({viewport: {width: 1440, height: 1080}});
const page = await context.newPage();
page.setDefaultTimeout(10000);
const pageErrors = [];
page.on('pageerror', error => pageErrors.push(error.message));
const marker = `qa-stage6-${randomUUID().slice(0, 8)}`;
const roles = {'region-1': 'region', 'region-2': 'region', 'technologist-1': 'technologist', 'technologist-2': 'technologist', 'expert-1': 'expert', 'investor-1': 'investor', 'investor-2': 'investor'};
let passed = 0;
function pass(name) { passed++; console.log(`PASS ${name}`); }
const delay = ms => new Promise(resolve => setTimeout(resolve, ms));
async function api(path, user = 'expert-1', method = 'GET', body, expected = 200, key) {
  const response = await context.request.fetch(baseURL + path, {method, headers: {'X-User-Id': user, 'X-Role': roles[user], ...(key ? {'Idempotency-Key': key} : {})}, ...(body === undefined ? {} : {data: body})});
  const value = await response.json();
  assert.equal(response.status(), expected, `${method} ${path}: ${JSON.stringify(value)}`);
  return value;
}
async function idle() {
  await page.waitForFunction(() => document.querySelector('#workspace')?.getAttribute('aria-busy') === 'false');
}
async function selectUser(user) {
  await page.getByLabel('Текущий пользователь', {exact: true}).selectOption(user);
  await idle();
  assert.equal(await page.getByLabel('Текущий пользователь', {exact: true}).inputValue(), user);
}
async function refresh() {
  await page.getByRole('button', {name: 'Обновить данные', exact: true}).click();
  await idle();
}
async function submitJSON(scope, name, path, expected = 201) {
  const pending = page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname === path);
  await scope.getByRole('button', {name, exact: true}).click();
  const response = await pending;
  const value = await response.json();
  assert.equal(response.status(), expected, JSON.stringify(value));
  await idle();
  return value;
}
async function waitAudit(poolID, count) {
  for (let i = 0; i < 50; i++) {
    const result = (await api(`/api/events?pool_id=${poolID}`)).items;
    if (result.length === count) return result;
    await delay(100);
  }
  throw new Error('Audit delivery timeout');
}
async function makePool(suffix, target = '100', region = 'region-1', technologist = 'technologist-1') {
  const problem = await api('/api/problems', region, 'POST', {title: `${marker}-${suffix}`, description: 'Изолированный дополнительный QA-сценарий'}, 201);
  const solution = await api(`/api/problems/${problem.id}/solutions`, technologist, 'POST', {title: `${marker}-solution-${suffix}`, description: 'Проверка UI'}, 201);
  const match = await api(`/api/problems/${problem.id}/matches`, 'expert-1', 'POST', {solution_id: solution.id}, 201);
  const pool = await api('/api/pools', region, 'POST', {match_id: match.id, target_amount: target}, 201);
  return {problem, solution, match, pool};
}

// The primary scenario below creates all domain records through visible browser forms.
const problemCard = id => page.locator(`article[data-problem-id="${id}"]`);
const poolCard = id => page.locator(`article[data-pool-id="${id}"]`);
const digits = value => value.replace(/[\s\u00a0\u202f]/g, '');
async function details(card, investor = false) {
  await card.locator('summary').filter({hasText: investor ? 'Мои взносы и начисления' : /^Взносы и начисления$/}).click();
  await card.getByRole('heading', {name: investor ? 'Мои взносы' : 'Взносы', exact: true}).waitFor();
}
async function saved() {
  await page.waitForFunction(() => document.querySelector('#notice')?.textContent === 'Готово. Данные сохранены.');
  await idle();
}
try {
  const publicResponse = await page.goto(baseURL);
  assert.equal(publicResponse.status(), 200);
  await idle();
  assert.equal(await page.locator('#user-select option').count(), 7);
  for (const user of Object.keys(roles)) {
    await selectUser(user);
    assert.equal(await page.getByRole('button', {name: 'Опубликовать проблему', exact: true}).count(), roles[user] === 'region' ? 1 : 0);
    if (roles[user] === 'investor') assert.equal(await page.locator('[data-problem-id]').count(), 0);
  }
  pass('seven seeded users and role-specific actions');

  await selectUser('region-1');
  const title = `${marker} Томская область, очистка воды`;
  const xss = '<img src=x onerror="window.qaXSS=true">';
  await page.getByLabel('Название проблемы', {exact: true}).fill(title);
  await page.getByLabel('Описание проблемы', {exact: true}).fill(`Очистка воды. ${xss}`);
  const problem = await submitJSON(page, 'Опубликовать проблему', '/api/problems');
  await saved();
  assert.equal(await problemCard(problem.id).locator('img').count(), 0);
  assert.equal(await page.evaluate(() => window.qaXSS), undefined);
  assert.ok((await problemCard(problem.id).innerText()).includes(xss));
  pass('problem publication through UI; untrusted description renders as text');

  await selectUser('technologist-1');
  const pc = problemCard(problem.id);
  await pc.getByLabel('Название решения', {exact: true}).fill(`${marker} Мембранная очистка`);
  await pc.getByLabel('Описание решения', {exact: true}).fill('Модульная станция для пилотного проекта');
  const solution = await submitJSON(pc, 'Предложить решение', `/api/problems/${problem.id}/solutions`);
  await saved();
  await selectUser('expert-1');
  await submitJSON(problemCard(problem.id), 'Подтвердить матч', `/api/problems/${problem.id}/matches`);
  await saved();
  assert.equal(await problemCard(problem.id).getByRole('button', {name: 'Подтвердить матч', exact: true}).count(), 0);
  pass('technology proposal and expert match through UI');

  await selectUser('region-1');
  await problemCard(problem.id).getByLabel('Целевая сумма, минорные единицы', {exact: true}).fill('1000000');
  const pool = await submitJSON(problemCard(problem.id), 'Создать пул', '/api/pools');
  await saved();
  assert.equal(pool.target_amount, '1000000');
  assert.equal(await poolCard(pool.id).getByRole('button', {name: 'Зафиксировать прибыль', exact: true}).count(), 0);
  for (const [user, amount] of [['investor-1', '600000'], ['investor-2', '400000']]) {
    await selectUser(user);
    await poolCard(pool.id).getByLabel('Сумма, минорные единицы', {exact: true}).fill(amount);
    const investment = await submitJSON(poolCard(pool.id), 'Внести долю', `/api/pools/${pool.id}/investments`);
    await saved();
    assert.equal(investment.amount, amount);
    assert.equal(investment.investor_id, user);
  }
  assert.equal(await poolCard(pool.id).getByRole('button', {name: 'Внести долю', exact: true}).count(), 0);
  pass('pool target 1000000, investments 600000/400000, funded state');

  await selectUser('region-1');
  await poolCard(pool.id).getByLabel('Сумма, минорные единицы', {exact: true}).fill('100000');
  const distribution = await submitJSON(poolCard(pool.id), 'Зафиксировать прибыль', `/api/pools/${pool.id}/profits`);
  await saved();
  assert.deepEqual(distribution.payouts.map(p => [p.investor_id, p.amount]), [['investor-1', '60000'], ['investor-2', '40000']]);
  await details(poolCard(pool.id));
  const rows = await poolCard(pool.id).locator('tbody tr').allTextContents();
  assert.ok(rows.some(row => digits(row).includes('investor-160000060000')));
  assert.ok(rows.some(row => digits(row).includes('investor-240000040000')));
  pass('profit 100000 automatically displays payouts 60000/40000');
  if (artifactDir) await page.screenshot({path: resolve(artifactDir, 'desktop.png'), fullPage: true});

  await waitAudit(pool.id, 3);
  for (const [user, amount, other] of [['investor-1', '60000', 'investor-2'], ['investor-2', '40000', 'investor-1']]) {
    await selectUser(user);
    await details(poolCard(pool.id), true);
    assert.ok(digits(await poolCard(pool.id).locator('.payout').innerText()).includes(`Начислено${amount}`));
    assert.equal((await poolCard(pool.id).innerText()).includes(other), false);
    const distributions = (await api(`/api/pools/${pool.id}/distributions`, user)).items;
    assert.equal(distributions.length, 1);
    assert.deepEqual(Object.keys(distributions[0]).sort(), ['created_at', 'id', 'my_amount', 'my_invested_amount', 'pool_id', 'status']);
    const events = (await api(`/api/events?pool_id=${pool.id}`, user)).items;
    assert.equal(events.length, 2);
    assert.ok(events.every(event => event.payload.investor_id === user));
    const visible = await page.locator('.event pre').allTextContents();
    const matching = visible.map(JSON.parse).filter(event => event.pool_id === pool.id);
    assert.equal(matching.length, 2);
    assert.ok(matching.every(event => event.payload.investor_id === user));
  }
  await selectUser('region-2');
  assert.equal(await problemCard(problem.id).count(), 0);
  assert.equal(await poolCard(pool.id).count(), 0);
  await selectUser('technologist-2');
  assert.equal(await poolCard(pool.id).count(), 0);
  assert.equal((await problemCard(problem.id).innerText()).includes(solution.title), false);
  await selectUser('technologist-1');
  assert.equal(await poolCard(pool.id).count(), 1);
  assert.equal(await poolCard(pool.id).locator('details').count(), 0);
  pass('own investor payouts/audit, foreign region and technologist isolation');

  const denied = await api('/api/problems', 'investor-1', 'POST', {title: marker, description: marker}, 403);
  assert.equal(denied.error.code, 'forbidden');
  await api(`/api/pools/${pool.id}/profits`, 'investor-1', 'POST', {amount: '1'}, 403, marker);
  await api(`/api/pools/${pool.id}`, 'region-2', 'GET', undefined, 404);
  pass('direct API role and ownership guards remain active');

  // A delayed old-user response must never restore old data after switching identity.
  await selectUser('region-1');
  let releaseOld, oldRequestSeen;
  const gate = new Promise(resolve => { releaseOld = resolve; });
  const seen = new Promise(resolve => { oldRequestSeen = resolve; });
  const delayedRoute = async route => {
    if (route.request().headers()['x-user-id'] !== 'region-1') return route.continue();
    const response = await route.fetch(); oldRequestSeen(); await gate;
    await route.fulfill({response}).catch(() => {});
  };
  await page.route('**/api/pools', delayedRoute);
  await page.getByRole('button', {name: 'Обновить данные', exact: true}).click();
  await seen;
  assert.equal(await page.locator('#workspace').getAttribute('aria-busy'), 'true');
  assert.equal(await poolCard(pool.id).count(), 0);
  await selectUser('region-2');
  releaseOld();
  await page.unroute('**/api/pools', delayedRoute);
  await delay(150);
  assert.equal(await poolCard(pool.id).count(), 0);
  assert.equal(await problemCard(problem.id).count(), 0);
  pass('loading clears old data; delayed old-user response cannot leak across role switch');

  const failRead = route => route.fulfill({status: 503, contentType: 'application/json', body: JSON.stringify({error: {code: 'temporarily_unavailable', message: 'База данных временно недоступна'}})});
  await page.route('**/api/pools', failRead);
  await refresh();
  assert.ok((await page.getByRole('alert').innerText()).includes('База данных временно недоступна'));
  await page.unroute('**/api/pools', failRead);
  await refresh();
  assert.equal(await page.getByRole('alert').isVisible(), false);
  pass('read error is understandable and refresh recovers');

  // A separate pool exercises exact values above Number.MAX_SAFE_INTEGER.
  const large = await makePool('large', '9007199254740993');
  await selectUser('investor-1');
  const lc = poolCard(large.pool.id);
  assert.ok(digits(await lc.innerText()).includes('9007199254740993'));
  await lc.getByLabel('Сумма, минорные единицы', {exact: true}).fill('9007199254740993');
  await submitJSON(lc, 'Внести долю', `/api/pools/${large.pool.id}/investments`);
  await saved();
  assert.equal((await api(`/api/pools/${large.pool.id}`)).funded_amount, '9007199254740993');
  pass('money above Number.MAX_SAFE_INTEGER reaches API without precision loss');

  // Simulate a committed request whose response is lost before the browser receives it.
  const uncertain = await makePool('retry', '10');
  await selectUser('investor-1');
  const path = `/api/pools/${uncertain.pool.id}/investments`;
  let committed, firstKey;
  const lost = async route => {
    if (route.request().method() !== 'POST') return route.continue();
    firstKey = route.request().headers()['idempotency-key'];
    const response = await route.fetch();
    assert.equal(response.status(), 201);
    committed = await response.json();
    await route.abort('failed');
  };
  await page.route('**' + path, lost);
  await poolCard(uncertain.pool.id).getByLabel('Сумма, минорные единицы', {exact: true}).fill('10');
  await poolCard(uncertain.pool.id).getByRole('button', {name: 'Внести долю', exact: true}).click();
  await page.getByRole('alert').waitFor({state: 'visible'});
  assert.ok(committed && firstKey);
  await page.unroute('**' + path, lost);
  await page.reload(); await idle(); await selectUser('investor-1');
  const rc = poolCard(uncertain.pool.id);
  assert.equal(await rc.getByLabel('Сумма, минорные единицы', {exact: true}).inputValue(), '10');
  assert.equal(await rc.getByLabel('Сумма, минорные единицы', {exact: true}).getAttribute('readonly'), '');
  let replayKey;
  const inspect = request => { if (new URL(request.url()).pathname === path && request.method() === 'POST') replayKey = request.headers()['idempotency-key']; };
  page.on('request', inspect);
  const replay = await submitJSON(rc, 'Внести долю', path, 200);
  await saved(); page.off('request', inspect);
  assert.equal(replay.id, committed.id); assert.equal(replayKey, firstKey);
  assert.equal((await api(path, 'investor-1')).items.length, 1);
  assert.equal(await poolCard(uncertain.pool.id).getByRole('button', {name: 'Внести долю', exact: true}).count(), 0);
  pass('lost investment response, page reload and funded-pool retry reuse the same key without duplicate');

  // Two synchronous clicks model a double-click before the response arrives.
  const double = await makePool('double', '100');
  await refresh();
  const dc = poolCard(double.pool.id);
  await dc.getByLabel('Сумма, минорные единицы', {exact: true}).fill('10');
  const doubleResponse = page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname === `/api/pools/${double.pool.id}/investments`);
  await dc.getByRole('button', {name: 'Внести долю', exact: true}).evaluate(button => { button.click(); button.click(); });
  assert.equal((await doubleResponse).status(), 201);
  await saved();
  assert.equal((await api(`/api/pools/${double.pool.id}/investments`, 'investor-1')).items.length, 1);
  pass('double click does not create a second investment');

  // CABINET-006-001: persistent-storage failure must block every attempt, not only the first.
  await refresh();
  await poolCard(double.pool.id).getByLabel('Сумма, минорные единицы', {exact: true}).fill('10');
  let blockedPosts = 0;
  const countBlocked = request => { if (request.method() === 'POST') blockedPosts++; };
  page.on('request', countBlocked);
  await page.evaluate(() => { window.qaOriginalSetItem = Storage.prototype.setItem; Storage.prototype.setItem = function() { throw new DOMException('QA blocked', 'QuotaExceededError'); }; });
  for (let attempt = 0; attempt < 2; attempt++) {
    await poolCard(double.pool.id).getByRole('button', {name: 'Внести долю', exact: true}).click();
    await page.waitForFunction(() => document.querySelector('#error')?.textContent.includes('Запрос не отправлен'));
  }
  await page.evaluate(() => { Storage.prototype.setItem = window.qaOriginalSetItem; delete window.qaOriginalSetItem; });
  page.off('request', countBlocked);
  assert.equal(blockedPosts, 0);
  assert.equal((await api(`/api/pools/${double.pool.id}/investments`, 'investor-1')).items.length, 1);
  pass('CABINET-006-001: denied localStorage blocks both submissions without POST');

  await selectUser('region-1');
  await page.setViewportSize({width: 390, height: 844});
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), 'mobile page overflows horizontally');
  await page.getByLabel('Текущий пользователь', {exact: true}).selectOption('investor-1'); await idle();
  await poolCard(pool.id).scrollIntoViewIfNeeded();
  if (artifactDir) await page.screenshot({path: resolve(artifactDir, 'mobile.png'), fullPage: true});
  assert.equal(await poolCard(pool.id).count(), 1);
  await page.reload(); await idle(); await selectUser('investor-1');
  assert.ok(digits(await poolCard(pool.id).innerText()).includes('60000'));
  assert.deepEqual(pageErrors, []);
  pass('mobile controls, no horizontal page overflow, reload preserves server data, no JS exceptions');
  console.log(`PASS: ${passed} passed, 0 failed; browser=${browser.version()}; marker=${marker}`);
} catch (error) {
  console.error(`FAIL after ${passed} passed: ${error.stack || error}`);
  if (artifactDir) await page.screenshot({path: resolve(artifactDir, 'failure.png'), fullPage: true}).catch(() => {});
  process.exitCode = 1;
} finally {
  await context.close();
  await browser.close();
}
