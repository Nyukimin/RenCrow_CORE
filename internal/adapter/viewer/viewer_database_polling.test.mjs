import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const viewerJS = fs.readFileSync('internal/adapter/viewer/assets/js/viewer.js', 'utf8');

function sourceBetween(source, startNeedle, endNeedle) {
  const start = source.indexOf(startNeedle);
  const end = source.indexOf(endNeedle, start);
  assert.ok(start >= 0, `start not found: ${startNeedle}`);
  assert.ok(end > start, `end not found: ${endNeedle}`);
  return source.slice(start, end);
}

test('active-tab intervals skip hidden DB panels and pause while the page is hidden', () => {
  const source = `
globalThis.activeViewerTab = 'glossary-db';
globalThis.document = {visibilityState: 'visible'};
globalThis.__requests = [];
globalThis.__intervals = [];
globalThis.setInterval = (callback, ms) => { __intervals.push({callback, ms}); return __intervals.length; };
function viewerPageIsVisible() { return document.visibilityState !== 'hidden'; }
function viewerTabsAreVisible(tabs) { return viewerPageIsVisible() && tabs.includes(activeViewerTab); }
const record = (name) => () => __requests.push(name);
function refreshOpsData() { __requests.push('ops-logs'); }
function refreshToolHarnessData() { __requests.push('tool-harness'); }
function refreshDCIData() { __requests.push('dci'); }
function refreshGameBridgeData() { __requests.push('games'); }
function refreshPromptDebugData() { __requests.push('prompt-logs'); }
function refreshSandboxData() { __requests.push('sandbox'); }
function refreshSkillGovernanceData() { __requests.push('skill-governance'); }
function refreshWorkstreamData() { __requests.push('workstreams'); }
function refreshRevenueData() { __requests.push('revenue'); }
function refreshPersonaObservationData() { __requests.push('persona'); }
function refreshBrowserTraceAPIData() { __requests.push('browser-trace'); }
function refreshComplexityHotspotData() { __requests.push('complexity'); }
function refreshAIWorkflowData() { __requests.push('ai-workflow'); }
function refreshSuperAgentData() { __requests.push('superagent'); }
function refreshHeavyWorkerRuntimeDiagnostics() { __requests.push('heavy-worker'); }
function refreshKnowledgeMemoryData() { __requests.push('knowledge-memory-ops'); }
function refreshHobbyGraphOverviewData() { __requests.push('hobby-graph'); }
function refreshKnowledgeMemoryLedger() { __requests.push('knowledge-memory-ledger'); }
function refreshToBeOpsData() { __requests.push('to-be-ops'); }
function refreshRuntimeBlockedRouteData() { __requests.push('runtime-routes'); }
function refreshEvidence() { __requests.push('evidence'); }
function refreshEvidenceSummary() { __requests.push('evidence-summary'); }
function refreshVerification() { __requests.push('verification'); }
function refreshVerificationSummary() { __requests.push('verification-summary'); }
function refreshMemorySnapshot() { __requests.push('memory-snapshot'); }
function refreshRecallTraces() { __requests.push('recall-traces'); }
function refreshIdleStatus() { __requests.push('idle-status'); }
function refreshIdleLogs() { __requests.push('idle-logs'); }
function refreshIdleEpisodes() { __requests.push('idle-episodes'); }
function refreshDebugSystem() { __requests.push('debug-system'); }
` + sourceBetween(viewerJS, 'function shouldRefreshOptionalPanels', 'function initEvidenceFromQuery') + `
globalThis.__setOptionalPanelRefreshIntervals = setOptionalPanelRefreshIntervals;
`;
  const context = vm.createContext({});
  vm.runInContext(source, context);
  context.__setOptionalPanelRefreshIntervals();

  const tickAll = () => context.__intervals.forEach((timer) => timer.callback());
  tickAll();
  assert.equal(context.__requests.length, 0, 'an inactive database tab must issue no periodic reads');

  context.activeViewerTab = 'home';
  tickAll();
  assert.deepEqual(Array.from(context.__requests), ['evidence'], 'Home keeps its report data poll');

  context.__requests.length = 0;
  context.activeViewerTab = 'ops';
  tickAll();
  const opsReadCount = context.__requests.length;
  assert.ok(opsReadCount > 10, 'Ops data remains available while Ops is selected');
  assert.equal(context.__requests.includes('memory-snapshot'), false);
  assert.equal(context.__requests.includes('recall-traces'), false);

  context.__requests.length = 0;
  context.document.visibilityState = 'hidden';
  tickAll();
  assert.equal(context.__requests.length, 0, 'hidden pages pause per-panel DB reads');
});

test('viewerReadOnce deduplicates concurrent safe GETs and clones the Response per consumer', async () => {
  const source = `const viewerReadRequestsInFlight = new Map();\n` + sourceBetween(viewerJS, 'function viewerReadOnce(', 'function viewerTabIsVisible(');
  const requests = [];
  let rejectRetryRequest = true;
  const context = vm.createContext({
    fetch(url, options) {
      requests.push({url: String(url), options});
      if (String(url) === '/viewer/retry' && rejectRetryRequest) {
        rejectRetryRequest = false;
        return Promise.reject(new Error('temporary network failure'));
      }
      return Promise.resolve(new Response(JSON.stringify({url: String(url)}), {
        headers: {'Content-Type': 'application/json'},
      }));
    },
  });
  vm.runInContext(source, context);

  const first = context.viewerReadOnce('/viewer/database', {cache: 'no-store'});
  const second = context.viewerReadOnce('/viewer/database', {cache: 'no-store'});
  const third = context.viewerReadOnce('/viewer/database', {cache: 'no-store'});
  const bodies = await Promise.all([first, second, third].map((request) => request.then((response) => response.json())));
  assert.equal(requests.length, 1);
  assert.deepEqual(bodies.map((body) => JSON.parse(JSON.stringify(body))), [
    {url: '/viewer/database'}, {url: '/viewer/database'}, {url: '/viewer/database'},
  ]);

  await context.viewerReadOnce('/viewer/database', {cache: 'no-store'});
  assert.equal(requests.length, 2, 'a completed request is removed from the in-flight set');
  await assert.rejects(context.viewerReadOnce('/viewer/retry'), /temporary network failure/);
  assert.equal(requests.length, 3);
  const retried = await context.viewerReadOnce('/viewer/retry');
  assert.deepEqual(JSON.parse(JSON.stringify(await retried.json())), {url: '/viewer/retry'});
  assert.equal(requests.length, 4, 'a failed request is removed so a later read can retry');
  await context.viewerReadOnce('/viewer/database', {headers: {'X-Owner': 'private'}});
  assert.equal(requests.length, 5, 'requests carrying owner headers bypass deduplication');
  assert.deepEqual(requests[4].options.headers, {'X-Owner': 'private'});
});
