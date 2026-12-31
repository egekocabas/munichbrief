import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {test} from 'node:test';
import {runInNewContext} from 'node:vm';

const source = readFileSync(new URL('../internal/web/static/turnstile.js', import.meta.url), 'utf8');

function loadForm() {
  const consent = new EventTarget();
  const window = new EventTarget();
  const fields = {}, submit = {}, error = {}, scripts = [], widgets = [];
  const container = {dataset: {sitekey: 'public'}, replaceChildren() {}};
  consent.form = {querySelector: selector => selector === 'fieldset' ? fields : submit};
  const document = {
    getElementById: id => ({
      'turnstile-consent': consent, 'turnstile-widget': container, 'turnstile-error': error,
    })[id],
    createElement: () => ({remove() {}}),
    head: {append: script => scripts.push(script)},
  };
  runInNewContext(source, {document, window});
  return {
    consent, window, fields, submit, error, scripts, widgets,
    check(checked) {
      consent.checked = checked;
      consent.dispatchEvent(new Event('change'));
    },
    loaded() {
      window.turnstile = {
        render(element, options) {
          assert.equal(element, container);
          assert.equal(options.action, 'contact');
          assert.equal(options.sitekey, 'public');
          return widgets.push(options) - 1;
        },
        remove(index) { widgets[index].removed = true; },
      };
      scripts.at(-1).onload();
    },
  };
}

test('no widget until consent, withdrawal wins over late loads and callbacks', () => {
  const page = loadForm();
  assert.equal(page.scripts.length, 0);
  assert(page.fields.disabled && page.submit.disabled);
  page.check(true);
  assert.equal(page.scripts.length, 1);
  page.check(false);
  page.loaded();
  assert.equal(page.widgets.length, 0);
  page.check(true);
  assert.equal(page.fields.disabled, false);
  assert(page.submit.disabled);
  page.widgets[0].callback('valid');
  assert.equal(page.submit.disabled, false);
  page.check(false);
  assert(page.widgets[0].removed);
  page.check(true);
  page.widgets[0].callback('stale');
  assert(page.submit.disabled);
  page.widgets[1].callback('fresh');
  assert.equal(page.submit.disabled, false);
  page.window.dispatchEvent(new Event('pagehide'));
  assert(page.submit.disabled && !page.consent.checked && page.widgets[1].removed);
});

test('blocked script can retry, expiry and provider failure disable submission', () => {
  const page = loadForm();
  page.check(true);
  page.scripts[0].onerror();
  assert(page.submit.disabled && !page.error.hidden);
  page.check(false);
  page.check(true);
  assert.equal(page.scripts.length, 2);
  page.loaded();
  for (const reason of ['expired', 'error', 'timeout', 'unsupported']) {
    page.widgets[0].callback('fresh');
    assert(page.error.hidden && !page.submit.disabled);
    page.widgets[0][reason + '-callback']();
    assert(page.submit.disabled && !page.error.hidden);
  }
});
