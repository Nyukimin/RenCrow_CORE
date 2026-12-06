// Read-only paged browser for the local music catalog.
const musicDbState = {
  limit: 25,
  offset: 0,
  total: 0,
  query: '',
  requestRevision: 0,
  loading: false,
};

function musicDbElement(id) {
  return document.getElementById(id);
}

function musicDbSafeExternalURL(value) {
  const raw = String(value == null ? '' : value).trim();
  if (!raw) return '';
  try {
    const url = new URL(raw);
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : '';
  } catch (_) {
    return '';
  }
}

function musicDbStorageModeLabel(value) {
  const mode = String(value == null ? '' : value).trim();
  const labels = {
    reference_only: '参照のみ',
    hash_only: 'ハッシュのみ',
    full_text: '全文保管',
  };
  if (!mode) return '未設定';
  return (labels[mode] || '保存モード') + ' (' + mode + ')';
}

function musicDbAnalysisMetrics(item) {
  const metrics = [
    ['歌詞行数', item.line_count],
    ['トークン数', item.token_count],
    ['語彙数', item.vocabulary_size],
    ['語彙の多様度', item.unique_ratio],
    ['反復行数', item.repeated_line_count],
    ['疑問行数', item.question_line_count],
    ['感嘆行数', item.exclamation_line_count],
  ].filter((entry) => entry[1] !== null && entry[1] !== undefined && entry[1] !== '');
  if (!metrics.length) return '';
  return '<dl class="music-db-metrics">' + metrics.map((entry) => {
    let value = entry[1];
    if (entry[0] === '語彙の多様度' && typeof value === 'number' && value >= 0 && value <= 1) {
      value = (value * 100).toFixed(1) + '%';
    }
    return '<div><dt>' + databaseViewerEscape(entry[0]) + '</dt><dd>' + databaseViewerEscape(value) + '</dd></div>';
  }).join('') + '</dl>';
}

function musicDbRenderItems(items) {
  const results = musicDbElement('musicDbResults');
  if (!results) return;
  if (!items.length) {
    results.innerHTML = '';
    return;
  }
  results.innerHTML = items.map((item) => {
    const song = String(item && item.song || '').trim() || '曲名未登録';
    const artist = String(item && item.artist || '').trim() || 'アーティスト未登録';
    const source = String(item && item.source || '').trim() || '提供元未登録';
    const language = String(item && item.language || '').trim() || '未設定';
    const rights = String(item && item.rights_status || '').trim() || '未設定';
    const url = musicDbSafeExternalURL(item && item.canonical_url);
    const sourceLink = url
      ? '<a class="music-db-source-link" href="' + databaseViewerEscape(url) + '" target="_blank" rel="noopener noreferrer">提供元ページを開く</a>'
      : '<span class="music-db-no-link">外部ページなし</span>';
    return '<article class="music-db-card">' +
      '<div class="music-db-card-heading"><div><h4>' + databaseViewerEscape(song) + '</h4><p>' + databaseViewerEscape(artist) + '</p></div>' +
      '<span class="music-db-storage-mode">' + databaseViewerEscape(musicDbStorageModeLabel(item && item.storage_mode)) + '</span></div>' +
      '<dl class="music-db-meta">' +
      '<div><dt>提供元</dt><dd>' + databaseViewerEscape(source) + '</dd></div>' +
      '<div><dt>言語</dt><dd>' + databaseViewerEscape(language) + '</dd></div>' +
      '<div><dt>権利状態</dt><dd>' + databaseViewerEscape(rights) + '</dd></div>' +
      '</dl>' + musicDbAnalysisMetrics(item || {}) +
      '<div class="music-db-card-footer">' + sourceLink + '</div>' +
      '</article>';
  }).join('');
}

function musicDbUpdatePageControls() {
  const previous = musicDbElement('musicDbPrevBtn');
  const next = musicDbElement('musicDbNextBtn');
  const pageStatus = musicDbElement('musicDbPageStatus');
  const search = musicDbElement('musicDbSearchBtn');
  if (previous) previous.disabled = musicDbState.loading || musicDbState.offset <= 0;
  if (next) next.disabled = musicDbState.loading || musicDbState.offset + musicDbState.limit >= musicDbState.total;
  if (search) search.disabled = musicDbState.loading;
  if (pageStatus) {
    if (musicDbState.total === 0) {
      pageStatus.textContent = '0 件';
      return;
    }
    const start = musicDbState.offset + 1;
    const end = Math.min(musicDbState.offset + musicDbState.limit, musicDbState.total);
    pageStatus.textContent = start + '–' + end + ' 件 / ' + musicDbState.total + ' 件';
  }
}

function refreshMusicDatabase() {
  const results = musicDbElement('musicDbResults');
  const status = musicDbElement('musicDbStatus');
  if (!results || !status) return Promise.resolve();
  const revision = ++musicDbState.requestRevision;
  const params = new URLSearchParams({
    limit: String(musicDbState.limit),
    offset: String(musicDbState.offset),
  });
  if (musicDbState.query) params.set('q', musicDbState.query);
  musicDbState.loading = true;
  status.textContent = '読み込み中...';
  results.innerHTML = '';
  musicDbUpdatePageControls();
  return databaseViewerRequest('/viewer/music-db?' + params.toString())
    .then((data) => {
      if (revision !== musicDbState.requestRevision) return;
      if (data && data.available === false) throw new Error(data.error || 'music database unavailable');
      const items = data && Array.isArray(data.items) ? data.items : [];
      musicDbState.total = Math.max(0, Number(data && data.total || 0));
      musicDbRenderItems(items);
      if (musicDbState.total === 0) {
        status.textContent = musicDbState.query
          ? '検索条件に一致する曲はありません。'
          : '歌詞DBに曲はありません。';
        return;
      }
      status.textContent = String(musicDbState.total) + ' 曲が見つかりました';
    })
    .catch((error) => {
      if (revision !== musicDbState.requestRevision) return;
      musicDbState.total = 0;
      results.innerHTML = '';
      status.textContent = '読込失敗: ' + String(error && error.message ? error.message : error);
    })
    .finally(() => {
      if (revision !== musicDbState.requestRevision) return;
      musicDbState.loading = false;
      musicDbUpdatePageControls();
    });
}

function musicDbSubmitSearch(event) {
  if (event) event.preventDefault();
  const query = musicDbElement('musicDbQuery');
  musicDbState.query = String(query && query.value || '').trim();
  musicDbState.offset = 0;
  return refreshMusicDatabase();
}

const musicDbSearchForm = musicDbElement('musicDbSearchForm');
if (musicDbSearchForm) musicDbSearchForm.addEventListener('submit', musicDbSubmitSearch);
const musicDbRefreshBtn = musicDbElement('musicDbRefreshBtn');
if (musicDbRefreshBtn) musicDbRefreshBtn.addEventListener('click', () => refreshMusicDatabase());
const musicDbPrevBtn = musicDbElement('musicDbPrevBtn');
if (musicDbPrevBtn) musicDbPrevBtn.addEventListener('click', () => {
  musicDbState.offset = Math.max(0, musicDbState.offset - musicDbState.limit);
  refreshMusicDatabase();
});
const musicDbNextBtn = musicDbElement('musicDbNextBtn');
if (musicDbNextBtn) musicDbNextBtn.addEventListener('click', () => {
  if (musicDbState.offset + musicDbState.limit >= musicDbState.total) return;
  musicDbState.offset += musicDbState.limit;
  refreshMusicDatabase();
});
