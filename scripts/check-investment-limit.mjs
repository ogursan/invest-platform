#!/usr/bin/env node
/** Investment-limit browser regression. Creates records only in the explicitly selected test service.
 * PLAYWRIGHT_MODULE points to an external Playwright installation; Chrome is required.
 */
import assert from 'node:assert/strict';
import {mkdir} from 'node:fs/promises';
import {resolve} from 'node:path';
import {pathToFileURL} from 'node:url';
import {randomUUID} from 'node:crypto';

const args = process.argv.slice(2);
assert.equal(args.length, 2, 'Usage: node scripts/check-investment-limit.mjs --base-url URL');
assert.equal(args[0], '--base-url');
const baseURL = new URL(args[1]).origin;
assert.ok(/^https?:/.test(baseURL), 'Expected explicit HTTP(S) test-service URL');
assert.ok(process.env.PLAYWRIGHT_MODULE, 'Set PLAYWRIGHT_MODULE; see README');
const {chromium} = await import(pathToFileURL(resolve(process.env.PLAYWRIGHT_MODULE)).href);
const artifactDir = process.env.QA_ARTIFACT_DIR;
if (artifactDir) await mkdir(artifactDir, {recursive: true});
const browser = await chromium.launch({headless: true, ...(process.env.CHROME_EXECUTABLE ? {executablePath: process.env.CHROME_EXECUTABLE} : {channel: 'chrome'})});
const context = await browser.newContext({viewport: {width: 1440, height: 1080}});
const page = await context.newPage();
page.setDefaultTimeout(10000);
const errors = [];
page.on('pageerror', error => errors.push(error.message));
const marker = 'qa-limit-' + randomUUID().slice(0, 8);
const roles = {'region-1': 'region', 'region-2': 'region', 'technologist-1': 'technologist', 'expert-1': 'expert', 'investor-1': 'investor', 'investor-2': 'investor'};
let passed = 0;
const delay = ms => new Promise(resolve => setTimeout(resolve, ms));
const card = id => page.locator(`article[data-pool-id="${id}"]`);
const input = id => card(id).getByLabel('Сумма, минорные единицы', {exact: true});
const storageKey = id => `invest-cabinet:v1:investor-1:${id}:investments`;
async function pending(id) { return page.evaluate(key => JSON.parse(localStorage.getItem(key) || 'null'), storageKey(id)); }
async function api(path, user = 'expert-1', method = 'GET', data, status = 200, key) {
  const response = await context.request.fetch(baseURL + path, {method, timeout: 5000,
    headers: {'X-User-Id': user, 'X-Role': roles[user], ...(key ? {'Idempotency-Key': key} : {})},
    ...(data === undefined ? {} : {data})});
  const result = await response.json();
  assert.equal(response.status(), status, JSON.stringify(result));
  return result;
}
async function makePool(suffix, target = '100') {
  const problem = await api('/api/problems', 'region-1', 'POST', {title: `${marker}-${suffix}`, description: 'Изолированная проверка остатка'}, 201);
  const solution = await api(`/api/problems/${problem.id}/solutions`, 'technologist-1', 'POST', {title: 'Фильтрация', description: marker}, 201);
  const match = await api(`/api/problems/${problem.id}/matches`, 'expert-1', 'POST', {solution_id: solution.id}, 201);
  return api('/api/pools', 'region-1', 'POST', {match_id: match.id, target_amount: target}, 201);
}
async function idle() { await page.waitForFunction(() => document.querySelector('#workspace')?.getAttribute('aria-busy') === 'false'); }
async function load(user = 'investor-1') {
  await page.goto(baseURL); await idle();
  await page.getByLabel('Текущий пользователь', {exact: true}).selectOption(user); await idle();
}
async function errorDone(id) {
  await page.getByRole('alert').waitFor({state: 'visible'});
  await page.waitForFunction(poolID => {
    const fieldset = document.querySelector(`article[data-pool-id="${poolID}"] fieldset`);
    return !fieldset || !fieldset.disabled;
  }, id);
}
async function submit(id, amount) {
  if (amount !== undefined) await input(id).fill(amount);
  await card(id).getByRole('button', {name: 'Внести долю', exact: true}).click();
}
async function audit(id, count) {
  const deadline = Date.now() + 5000;
  let events;
  do {
    events = (await api(`/api/events?pool_id=${id}`)).items;
    assert.ok(events.length <= count, 'unexpected success event');
    if (events.length === count) return events;
    await delay(100);
  } while (Date.now() < deadline);
  assert.equal(events.length, count, 'audit delivery timeout');
}
function pass(name) { passed++; console.log('PASS ' + name); }
function jsonError(route, status, code) { return route.fulfill({status, contentType: 'application/json', body: JSON.stringify({error: {code, message: `QA ${code}`}})}); }

try {
  // The only changed amount is a suggested next input; no request may be sent automatically.
  const pool = await makePool('exceeded');
  await load();
  let posts = [];
  const watch = request => { if (request.method() === 'POST' && new URL(request.url()).pathname === `/api/pools/${pool.id}/investments`) posts.push(request); };
  page.on('request', watch);
  const responsePromise = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === `/api/pools/${pool.id}/investments`);
  await submit(pool.id, '101');
  const response = await responsePromise;
  assert.equal(response.status(), 409); assert.equal((await response.json()).error.code, 'pool_target_exceeded');
  await errorDone(pool.id);
  assert.equal(await input(pool.id).inputValue(), '100', 'exceeded input must become the current remaining amount');
  assert.equal(await input(pool.id).getAttribute('readonly'), null);
  assert.equal(await pending(pool.id), null);
  assert.equal((await api(`/api/pools/${pool.id}/investments`)).items.length, 0);
  await audit(pool.id, 0); assert.equal(posts.length, 1);
  if (artifactDir) await page.screenshot({path: resolve(artifactDir, 'suggested-maximum.png'), fullPage: true});
  await submit(pool.id);
  await page.waitForFunction(() => document.querySelector('#notice')?.textContent === 'Готово. Данные сохранены.'); await idle();
  assert.equal(posts.length, 2);
  assert.notEqual(posts[0].headers()['idempotency-key'], posts[1].headers()['idempotency-key']);
  assert.equal(posts[1].postDataJSON().amount, '100');
  assert.equal((await api(`/api/pools/${pool.id}/investments`)).items.length, 1);
  await audit(pool.id, 1); page.off('request', watch);
  pass('409 retains visible error, suggests current maximum without POST; explicit second submit succeeds');

  const stale = await makePool('concurrent');
  await load();
  await api(`/api/pools/${stale.id}/investments`, 'investor-2', 'POST', {amount: '30'}, 201, marker + '-other');
  await submit(stale.id, '101'); await errorDone(stale.id);
  assert.equal(await input(stale.id).inputValue(), '70');
  assert.equal((await api(`/api/pools/${stale.id}/investments`, 'investor-1')).items.length, 0);
  await audit(stale.id, 1);
  pass('concurrent contribution after UI load uses fresh server remainder70 instead of stale100');

  const large = await makePool('large', '9007199254740995');
  await load();
  await api(`/api/pools/${large.id}/investments`, 'investor-2', 'POST', {amount: '2'}, 201, marker + '-large');
  await submit(large.id, '9007199254740996'); await errorDone(large.id);
  assert.equal(await input(large.id).inputValue(), '9007199254740993');
  pass('fresh maximum above2^53 is exact');

  // Closing between the rejected POST and the fresh GET must not reuse the old maximum.
  const closed = await makePool('closed'); await load();
  const closedPath = `/api/pools/${closed.id}/investments`;
  await page.route('**' + closedPath, async route => {
    if (route.request().method() !== 'POST') return route.continue();
    const rejected = await route.fetch(); assert.equal(rejected.status(), 409);
    await api(closedPath, 'investor-2', 'POST', {amount: '100'}, 201, marker + '-close');
    await route.fulfill({response: rejected});
  });
  await submit(closed.id, '101'); await errorDone(closed.id);
  assert.equal(await input(closed.id).inputValue(), '0');
  assert.equal(await input(closed.id).isDisabled(), true);
  assert.equal(await card(closed.id).getByRole('button', {name: 'Внести долю', exact: true}).isVisible(), false);
  assert.equal((await api(closedPath)).items.length, 1); await audit(closed.id, 1);
  await page.unroute('**' + closedPath);
  pass('pool closed before fresh read: visible error and no fabricated positive maximum or extra investment');

  const failed = await makePool('failed-get'); await load();
  let getCount = 0;
  await page.route('**/api/pools/' + failed.id, route => { getCount++; return jsonError(route, 503, 'temporarily_unavailable'); });
  await submit(failed.id, '101'); await errorDone(failed.id);
  assert.ok(getCount > 0);
  assert.equal(await input(failed.id).inputValue(), '101', 'failed fresh GET must preserve the original input');
  assert.equal(await input(failed.id).getAttribute('readonly'), null);
  assert.match(await card(failed.id).innerText(), /[Оо]бнов/);
  assert.equal((await api(`/api/pools/${failed.id}/investments`)).items.length, 0);
  await page.unroute('**/api/pools/' + failed.id);
  pass('failed fresh GET retains error and does not invent a maximum');

  for (const [suffix, status, code] of [['server-error', 503, 'temporarily_unavailable'], ['key-conflict', 409, 'idempotency_conflict']]) {
    const uncertain = await makePool(suffix); await load();
    const path = `/api/pools/${uncertain.id}/investments`;
    const sent = [];
    await page.route('**' + path, route => { sent.push({key: route.request().headers()['idempotency-key'], amount: route.request().postDataJSON().amount}); return jsonError(route, status, code); });
    await submit(uncertain.id, '101'); await errorDone(uncertain.id);
    const original = await pending(uncertain.id);
    assert.equal(await input(uncertain.id).inputValue(), '101'); assert.equal(await input(uncertain.id).getAttribute('readonly'), '');
    await submit(uncertain.id); await errorDone(uncertain.id);
    assert.deepEqual(await pending(uncertain.id), original);
    assert.deepEqual(sent, [{key: original.key, amount: '101'}, {key: original.key, amount: '101'}]);
    await page.unroute('**' + path);
    pass(`${code} retains amount/key and retries the same pending command`);
  }

  const blocked = await makePool('remove-blocked'); await load();
  await page.evaluate(() => { Storage.prototype.removeItem = function() { throw new DOMException('QA denied', 'QuotaExceededError'); }; });
  await submit(blocked.id, '101'); await errorDone(blocked.id);
  const blockedPending = await pending(blocked.id);
  assert.equal(blockedPending.amount, '101'); assert.equal(await input(blocked.id).inputValue(), '101'); assert.equal(await input(blocked.id).getAttribute('readonly'), '');
  await submit(blocked.id); await errorDone(blocked.id);
  assert.deepEqual(await pending(blocked.id), blockedPending);
  assert.equal((await api(`/api/pools/${blocked.id}/investments`)).items.length, 0);
  pass('failed pending removal preserves original amount/key without applying a suggestion');

  const delayed = await makePool('role-switch'); await load();
  let seen, release;
  const observed = new Promise(resolve => { seen = resolve; });
  const gate = new Promise(resolve => { release = resolve; });
  await page.route('**/api/pools/' + delayed.id, async route => { const response = await route.fetch(); seen(); await gate; await route.fulfill({response}).catch(() => {}); });
  await submit(delayed.id, '101');
  await Promise.race([observed, delay(10000).then(() => { throw new Error('fresh GET was not observed'); })]);
  await page.getByLabel('Текущий пользователь', {exact: true}).selectOption('region-2'); await idle();
  release(); await delay(150);
  assert.equal(await card(delayed.id).count(), 0); assert.equal(await page.getByRole('alert').isVisible(), false);
  await page.unroute('**/api/pools/' + delayed.id);
  assert.deepEqual(errors, []);
  pass('late maximum response after role switch cannot restore prior card or error; no JS exceptions');
  console.log(`PASS: ${passed} passed, 0 failed; marker=${marker}; browser=${browser.version()}`);
} catch (error) {
  console.error(`FAIL after ${passed} passed: ${error.stack || error}`);
  if (artifactDir) await page.screenshot({path: resolve(artifactDir, 'failure.png'), fullPage: true}).catch(() => {});
  process.exitCode = 1;
} finally {
  await context.close(); await browser.close();
}
