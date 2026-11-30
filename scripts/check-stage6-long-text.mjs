#!/usr/bin/env node
/** Long-text regression. Creates max-length fixtures ONLY on an explicitly selected
 * isolated test service. Never run this against a user's demonstration database.
 * PLAYWRIGHT_MODULE=/path/playwright/index.mjs node scripts/check-stage6-long-text.mjs --base-url http://127.0.0.1:18098
 */
import assert from 'node:assert/strict';
import {mkdir} from 'node:fs/promises';
import {resolve} from 'node:path';
import {pathToFileURL} from 'node:url';
import {randomUUID} from 'node:crypto';

const args = process.argv.slice(2);
assert.equal(args.length, 2, 'Specify --base-url for an isolated test service');
assert.equal(args[0], '--base-url');
const url = new URL(args[1]);
assert.ok(['localhost', '127.0.0.1', '[::1]'].includes(url.hostname), 'Only a local isolated test service is allowed');
assert.ok(url.port && !['8080', '8888'].includes(url.port), 'Choose a dedicated test port, not the usual demonstration port');
const baseURL = url.origin;
assert.ok(process.env.PLAYWRIGHT_MODULE, 'Set PLAYWRIGHT_MODULE; see README');
const {chromium} = await import(pathToFileURL(resolve(process.env.PLAYWRIGHT_MODULE)).href);
const browser = await chromium.launch({headless: true, ...(process.env.CHROME_EXECUTABLE ? {executablePath: process.env.CHROME_EXECUTABLE} : {channel: 'chrome'})});
const context = await browser.newContext({viewport: {width: 1440, height: 1080}});
const page = await context.newPage();
page.setDefaultTimeout(10000);
const errors = [];
page.on('pageerror', error => errors.push(error.message));
const artifactDir = process.env.QA_ARTIFACT_DIR;
if (artifactDir) await mkdir(artifactDir, {recursive: true});
const marker = `qa-stage6-long-${randomUUID().slice(0, 8)}`;
const title = marker + 'Я'.repeat(200 - Array.from(marker).length);
const solutionTitle = marker + '🚰'.repeat(200 - Array.from(marker).length);
const injection = '<img src=x onerror="window.qaLongXSS=true">';
const description = '🌊'.repeat(4000 - Array.from(injection).length) + injection;
const solutionDescription = 'Ж'.repeat(4000 - Array.from(injection).length) + injection;
const roles = {'region-1': 'region', 'technologist-1': 'technologist', 'expert-1': 'expert', 'investor-1': 'investor'};
let passed = 0;
function pass(name) { passed++; console.log(`PASS ${name}`); }
async function api(path, user, method = 'GET', body, status = 200) {
  const response = await context.request.fetch(baseURL + path, {method, headers: {'X-User-Id': user, 'X-Role': roles[user]}, ...(body === undefined ? {} : {data: body})});
  const value = await response.json();
  assert.equal(response.status(), status, JSON.stringify(value));
  return value;
}
async function idle() { await page.waitForFunction(() => document.querySelector('#workspace')?.getAttribute('aria-busy') === 'false'); }
async function user(id) { await page.getByLabel('Текущий пользователь', {exact: true}).selectOption(id); await idle(); }
async function postWithButton(scope, name, path) {
  const pending = page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname === path);
  await scope.getByRole('button', {name, exact: true}).click();
  const response = await pending;
  const value = await response.json();
  assert.equal(response.status(), 201, JSON.stringify(value));
  await page.waitForFunction(() => document.querySelector('#notice')?.textContent === 'Готово. Данные сохранены.');
  await idle();
  return value;
}
async function noOverflow() {
  assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1), 'page must not scroll horizontally');
}
async function checkText(group, expectedTitle, expectedDescription, label) {
  const toggle = group.getByRole('button', {name: 'Подробнее', exact: true});
  await toggle.waitFor({state: 'visible'});
  assert.equal(await toggle.getAttribute('aria-expanded'), 'false');
  assert.equal(await toggle.getAttribute('aria-controls'), await group.locator('.text-preview').getAttribute('id'));
  const titleNode = group.locator('.preview-title');
  const descriptionNode = group.locator('.preview-description');
  assert.equal(await titleNode.textContent(), expectedTitle, `${label}: original title`);
  assert.equal(await descriptionNode.textContent(), expectedDescription, `${label}: original description`);
  for (const [node, lines] of [[titleNode, 2], [descriptionNode, 3]]) {
    const size = await node.evaluate(element => ({height: element.getBoundingClientRect().height, lineHeight: parseFloat(getComputedStyle(element).lineHeight)}));
    assert.ok(size.height <= size.lineHeight * lines + 2, `${label}: collapsed text exceeds ${lines} lines (${size.height}px)`);
  }
  const collapsed = (await group.boundingBox()).height;
  assert.ok(collapsed < 300, `${label}: compact preview height ${collapsed}`);
  await toggle.focus();
  await page.keyboard.press('Enter');
  const collapse = group.getByRole('button', {name: 'Свернуть', exact: true});
  assert.equal(await collapse.getAttribute('aria-expanded'), 'true');
  assert.equal(await titleNode.textContent(), expectedTitle);
  assert.equal(await descriptionNode.textContent(), expectedDescription);
  for (const node of [titleNode, descriptionNode]) {
    assert.ok(await node.evaluate(element => element.scrollHeight <= element.clientHeight + 1), `${label}: expanded text clipped`);
  }
  assert.ok((await group.boundingBox()).height > collapsed, `${label}: disclosure must reveal hidden content`);
  assert.equal(await group.locator('img').count(), 0);
  assert.equal(await page.evaluate(() => window.qaLongXSS), undefined);
  await noOverflow();
  await collapse.focus();
  await page.keyboard.press('Space');
  assert.equal(await group.getByRole('button', {name: 'Подробнее', exact: true}).getAttribute('aria-expanded'), 'false');
  assert.ok((await group.boundingBox()).height <= collapsed + 2, `${label}: keyboard collapse restores compact view`);
}
try {
  assert.equal(Array.from(title).length, 200);
  assert.equal(Array.from(description).length, 4000);
  const problem = await api('/api/problems', 'region-1', 'POST', {title, description}, 201);
  const solution = await api(`/api/problems/${problem.id}/solutions`, 'technologist-1', 'POST', {title: solutionTitle, description: solutionDescription}, 201);
  await page.goto(baseURL); await idle(); await user('expert-1');
  const card = page.locator(`article[data-problem-id="${problem.id}"]`);
  for (const width of [1440, 390]) {
    await page.setViewportSize({width, height: width === 390 ? 844 : 1080});
    await checkText(card.locator(':scope > .expandable-text'), title, description, `problem ${width}`);
    await checkText(card.locator('.solution .expandable-text'), solutionTitle, solutionDescription, `solution ${width}`);
    const bounds = await card.boundingBox();
    assert.ok(bounds.height < 900, `problem+solution card too tall when collapsed: ${bounds.height}`);
    await card.getByRole('button', {name: 'Подтвердить матч', exact: true}).scrollIntoViewIfNeeded();
    assert.ok(await card.getByRole('button', {name: 'Подтвердить матч', exact: true}).isVisible());
    await noOverflow();
    if (artifactDir) await card.screenshot({path: resolve(artifactDir, `long-problem-${width}.png`)});
    console.log(`MEASURE width=${width} collapsed_problem_card_height=${bounds.height}`);
    pass(`problem/solution 200+4000 Unicode compact, keyboard disclosure and XSS safety at ${width}px`);
  }
  const match = await postWithButton(card, 'Подтвердить матч', `/api/problems/${problem.id}/matches`);
  assert.equal(match.solution_id, solution.id);
  await user('region-1');
  await card.getByLabel('Целевая сумма, минорные единицы', {exact: true}).fill('100');
  const pool = await postWithButton(card, 'Создать пул', '/api/pools');
  await user('investor-1');
  const poolCard = page.locator(`article[data-pool-id="${pool.id}"]`);
  for (const width of [1440, 390]) {
    await page.setViewportSize({width, height: width === 390 ? 844 : 1080});
    await checkText(poolCard.locator('.expandable-text'), title, solutionTitle, `pool ${width}`);
    assert.ok((await poolCard.boundingBox()).height < 900, 'pool preview must leave investment controls close to the title');
    await poolCard.getByRole('button', {name: 'Внести долю', exact: true}).scrollIntoViewIfNeeded();
    assert.ok(await poolCard.getByRole('button', {name: 'Внести долю', exact: true}).isVisible());
    await noOverflow();
    if (artifactDir) await poolCard.screenshot({path: resolve(artifactDir, `long-pool-${width}.png`)});
    pass(`pool long titles compact and fully readable by keyboard at ${width}px`);
  }
  await poolCard.getByLabel('Сумма, минорные единицы', {exact: true}).fill('10');
  const investment = await postWithButton(poolCard, 'Внести долю', `/api/pools/${pool.id}/investments`);
  assert.equal(investment.amount, '10');
  assert.equal((await api(`/api/pools/${pool.id}`, 'investor-1')).my_invested_amount, '10');
  assert.deepEqual(errors, []);
  pass('expert match, pool creation and investment remain operable with long texts; no JS exceptions');
  console.log(`PASS: ${passed} passed, 0 failed; marker=${marker}; browser=${browser.version()}`);
} catch (error) {
  console.error(`FAIL after ${passed} passed: ${error.stack || error}`);
  if (artifactDir) await page.screenshot({path: resolve(artifactDir, 'long-failure.png'), fullPage: true}).catch(() => {});
  process.exitCode = 1;
} finally {
  await context.close();
  await browser.close();
}
