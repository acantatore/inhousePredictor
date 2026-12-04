import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import test from 'node:test';
import ts from 'typescript';

// Transpile the pure TS helpers with the project's existing TypeScript dependency.
const source = await readFile(new URL('../src/lib/utils.ts', import.meta.url), 'utf8');
const { outputText } = ts.transpileModule(source, { compilerOptions: {
  module: ts.ModuleKind.ES2020, target: ts.ScriptTarget.ES2020,
}});
const { forecastProbabilityLabel, initialForecastProbability, validEvidenceUrl,
  partitionMarkets, safeList, ownForecastRecords, formatBpsDelta } = await import('data:text/javascript;base64,' + Buffer.from(outputText).toString('base64'));

test('zero probability is a real forecast, not missing data', () => {
  assert.equal(forecastProbabilityLabel(0, 1), '0%');
  assert.equal(forecastProbabilityLabel(0, 0), 'Not enough forecasts');
  assert.equal(initialForecastProbability({ projection: { official_probability_bps: 0, contributor_count: 1 } }), 0);
  assert.equal(initialForecastProbability({ projection: { official_probability_bps: 0, contributor_count: 0 } }), 5000);
});
test('initial direct forecast uses the contributor’s latest available revision', () => {
  const q = { projection: { official_probability_bps: 7000, contributor_count: 2 },
    latest_rationales: [{ user_id: 'me', probability_bps: 0 }] };
  assert.equal(initialForecastProbability(q, 'me'), 0);
  assert.equal(initialForecastProbability(q, 'other'), 7000);
});
test('evidence URL must be an absolute http(s) link', () => {
  assert.equal(validEvidenceUrl('https://example.org/evidence'), true);
  assert.equal(validEvidenceUrl('http://example.org/document'), true);
  assert.equal(validEvidenceUrl(''), false);
  assert.equal(validEvidenceUrl('not a URL'), false);
});
test('closed markets are visible as awaiting resolution', () => {
  const m = { id: 'market', status: 'closed', closes_at: '2000-01-01', created_at: '1999-01-01' };
  const groups = partitionMarkets([m]);
  assert.deepEqual(groups.closed, [m]);
  assert.deepEqual(groups.resolved, []);
});
test('forecast and program routes are inside the protected layout', async () => {
  const app = await readFile(new URL('../src/app/App.tsx', import.meta.url), 'utf8');
  const protectedRoutes = app.split('<Route element={<ProtectedLayout />}>')[1].split('</Route>')[0];
  for (const path of ['/forecast-questions', '/forecast-questions/new', '/forecast-questions/:id', '/programs', '/programs/:program']) {
    assert.ok(protectedRoutes.includes('path="' + path + '"'), 'Missing route ' + path);
  }
});

test('Go null slices render as empty lists and no individual records leak in the default view', () => {
  assert.deepEqual(safeList(null), []);
  assert.deepEqual(safeList(undefined), []);
  const fixture = { questions: [{ latest_rationale_excerpts: null }] };
  assert.deepEqual(safeList(fixture.questions[0].latest_rationale_excerpts), []);
  const records = [{ user_id: 'other', rationale: 'private' }, { user_id: 'me', rationale: 'mine' }];
  assert.deepEqual(ownForecastRecords(records, 'me'), [records[1]]);
  assert.deepEqual(ownForecastRecords(records, undefined), []);
});
test('signed basis point changes are rendered in percentage points', () => {
  assert.equal(formatBpsDelta(-125), '-1.25 pp');
  assert.equal(formatBpsDelta(0), '+0.00 pp');
  assert.equal(formatBpsDelta(100), '+1.00 pp');
});
test('program risk uses the payload field in basis points and hides individual excerpts', async () => {
  const source = await readFile(new URL('../src/pages/ProgramRiskPage.tsx', import.meta.url), 'utf8');
  assert.ok(source.includes('formatBpsPercent(row.external_signal_probability_bps)'));
  assert.ok(source.includes('safeList(view.questions).map'));
  assert.ok(source.includes('safeList(row.latest_rationale_excerpts).length'));
});
