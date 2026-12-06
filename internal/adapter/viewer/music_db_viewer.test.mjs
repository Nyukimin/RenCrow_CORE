import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import vm from 'node:vm';

const viewerHTML = fs.readFileSync('internal/adapter/viewer/viewer.html', 'utf8');
const viewerJS = fs.readFileSync('internal/adapter/viewer/assets/js/viewer.js', 'utf8');
const musicDbJS = fs.readFileSync('internal/adapter/viewer/assets/js/tabs/music-db.js', 'utf8');

class FakeElement {
  constructor(id) {
    this.id = id;
    this.innerHTML = '';
    this.textContent = '';
    this.value = '';
    this.disabled = false;
    this.listeners = new Map();
  }

  addEventListener(event, handler) {
    this.listeners.set(event, handler);
  }
}

test('music DB is reachable from desktop, mobile, and tab query', () => {
  assert.match(viewerHTML, /<button class="tab-btn memory-db-tab" data-tab="music-db" data-memory-db-tab="true" type="button">歌詞DB<\/button>/);
  assert.match(viewerHTML, /<option value="music-db">歌詞DB<\/option>/);
  assert.match(viewerHTML, /id="panel-music-db"/);
  assert.match(viewerHTML, /assets\/js\/tabs\/music-db\.js/);
  assert.match(viewerHTML, /assets\/css\/tabs\/music-db\.css/);
  assert.match(viewerJS, /'music-db': document\.getElementById\('panel-music-db'\)/);
  assert.match(viewerJS, /memoryDbTabs = new Set\([^;]*'music-db'/);
  assert.match(viewerJS, /initTabFromQuery\(\);/);
  assert.match(viewerJS, /u\.searchParams\.get\('tab'\)/);
});

test('music DB requests pages and safely renders metadata without lyric text', async () => {
  const elements = new Map();
  for (const id of [
    'musicDbSearchForm', 'musicDbRefreshBtn', 'musicDbPrevBtn', 'musicDbNextBtn',
    'musicDbSearchBtn', 'musicDbQuery', 'musicDbStatus', 'musicDbPageStatus', 'musicDbResults',
  ]) elements.set(id, new FakeElement(id));
  const requests = [];
  const item = {
    song: '<script>song</script>',
    artist: 'A & B',
    source: 'Provider One',
    canonical_url: 'https://lyrics.example.test/song?id=1&mode=full',
    language: 'ja',
    storage_mode: 'reference_only',
    rights_status: 'unknown',
    line_count: 0,
    token_count: 20,
    vocabulary_size: 12,
    unique_ratio: 0.6,
    repeated_line_count: 1,
    question_line_count: 2,
    exclamation_line_count: 3,
  };
  const relativeItem = {...item, song: 'Relative link', canonical_url: '/relative-source', storage_mode: 'hash_only'};
  let emptyCatalog = false;
  const context = {
    document: {getElementById: (id) => elements.get(id) || null},
    window: {location: {href: 'https://viewer.example.test/viewer?tab=music-db'}},
    URL,
    URLSearchParams,
    databaseViewerEscape: (value) => String(value == null ? '' : value)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;').replace(/'/g, '&#39;'),
    databaseViewerRequest: (url) => {
      requests.push(url);
      const parsed = new URL(url, 'https://viewer.example.test');
      const noMatch = parsed.searchParams.get('q') === 'no-match';
      return Promise.resolve({
        total: emptyCatalog || noMatch ? 0 : 26,
        items: emptyCatalog || noMatch ? [] : [item, relativeItem],
      });
    },
  };
  vm.createContext(context);
  vm.runInContext(musicDbJS, context);

  await context.refreshMusicDatabase();
  assert.equal(requests.length, 1);
  const firstRequest = new URL(requests[0], 'https://viewer.example.test');
  assert.equal(firstRequest.pathname, '/viewer/music-db');
  assert.equal(firstRequest.searchParams.get('limit'), '25');
  assert.equal(firstRequest.searchParams.get('offset'), '0');
  const output = elements.get('musicDbResults').innerHTML;
  assert.match(output, /&lt;script&gt;song&lt;\/script&gt;/);
  assert.match(output, /A &amp; B/);
  assert.match(output, /Provider One/);
  assert.match(output, /href="https:\/\/lyrics\.example\.test\/song\?id=1&amp;mode=full"/);
  assert.match(output, /reference_only/);
  assert.match(output, /歌詞行数[\s\S]*>0</);
  assert.match(output, /外部ページなし/);
  assert.doesNotMatch(output, /href="\/relative-source"/);
  assert.equal((output.match(/reference_only/g) || []).length, 1);
  assert.doesNotMatch(musicDbJS, /lyrics_text/);

  const query = elements.get('musicDbQuery');
  query.value = 'song artist';
  await elements.get('musicDbSearchForm').listeners.get('submit')({preventDefault() {}});
  const secondRequest = new URL(requests[1], 'https://viewer.example.test');
  assert.equal(secondRequest.searchParams.get('q'), 'song artist');
  assert.equal(secondRequest.searchParams.get('offset'), '0');

  elements.get('musicDbNextBtn').listeners.get('click')();
  await new Promise((resolve) => setImmediate(resolve));
  const thirdRequest = new URL(requests[2], 'https://viewer.example.test');
  assert.equal(thirdRequest.searchParams.get('offset'), '25');

  query.value = 'no-match';
  await elements.get('musicDbSearchForm').listeners.get('submit')({preventDefault() {}});
  assert.equal(elements.get('musicDbStatus').textContent, '検索条件に一致する曲はありません。');
  emptyCatalog = true;
  query.value = '';
  await elements.get('musicDbSearchForm').listeners.get('submit')({preventDefault() {}});
  assert.equal(elements.get('musicDbStatus').textContent, '歌詞DBに曲はありません。');
});
