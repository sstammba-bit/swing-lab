// swing-lab chart page (TASK-003/004): candles, swing markers, strategy
// signals, simulated entries and exits; details on click, period buttons,
// toggles per marker type, jump from a list to the chart, and progressive
// replay. Replay shows an event only once the replayed candles reach the
// moment it became known (§11, §16: no look-ahead).
(function () {
  'use strict';
  var LC = window.LightweightCharts;
  var el = document.getElementById('chart');
  if (!LC || !el) return;
  var cfg = el.dataset;
  var daily = /^(1d|1w|1M)$/.test(cfg.interval || '');

  var candles = [];   // {t,e,o,h,l,c,v} (UTC seconds)
  var swings = [];    // {id,type,price,t,ct,ci,cfi}
  var signals = [];   // {id,label,type,i,price,s1,s2,why}
  var trades = [];    // {no,ei,xi,entry_price,exit_price,entry_reason,exit_reason,pnl,return_pct,qty,costs}
  var byTime = {};    // candle start -> index
  var tzMode = 'source';
  var show = { low: true, high: true, signal: true, entry: true, exit: true };
  var replay = null;  // candles shown during replay, null = all
  var timer = null;
  var selected = null; // marker id

  // ---- time zone: shift by the zone's UTC offset and show as UTC.
  var fmt = null;
  try {
    fmt = new Intl.DateTimeFormat('en-US', { timeZone: cfg.tz || 'UTC', hourCycle: 'h23',
      year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' });
  } catch (e) { fmt = null; }
  function offset(t) {
    if (tzMode === 'utc' || !fmt) return 0;
    var p = {};
    fmt.formatToParts(new Date(t * 1000)).forEach(function (x) { p[x.type] = x.value; });
    return Math.round(Date.UTC(+p.year, +p.month - 1, +p.day, +p.hour % 24, +p.minute, +p.second) / 1000 - t);
  }
  function label(t) {
    var s = new Date((t + offset(t)) * 1000).toISOString().replace('T', ' ').slice(0, 16);
    return s.slice(11) === '00:00' ? s.slice(0, 10) : s;
  }
  function zoneName() { return tzMode === 'utc' ? 'UTC' : (cfg.tz || 'UTC'); }
  function num(x) { return (Math.round(x * 1e6) / 1e6).toString(); }
  function money(x) { return x.toFixed(2); }
  function esc(s) { return String(s).replace(/[&<>"]/g, function (c) { return { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]; }); }

  // ---- chart
  var css = getComputedStyle(document.documentElement);
  var col = {
    low: (css.getPropertyValue('--ok') || '#3ecf8e').trim(), high: (css.getPropertyValue('--fail') || '#f06565').trim(),
    signal: '#6bb7fd', entry: '#e5b454', exit: '#c792ea'
  };
  var chart = LC.createChart(el, {
    autoSize: true,
    layout: { background: { color: '#1d1f26' }, textColor: '#c9ccd3' },
    grid: { vertLines: { color: '#262833' }, horzLines: { color: '#262833' } },
    crosshair: { mode: LC.CrosshairMode.Normal },
    timeScale: { timeVisible: !daily, secondsVisible: false, borderColor: '#2c2f3a' },
    rightPriceScale: { borderColor: '#2c2f3a' }
  });
  var series = chart.addSeries(LC.CandlestickSeries, {
    upColor: '#d1d4dc', downColor: '#5d6270', borderUpColor: '#d1d4dc', borderDownColor: '#8a8f9c',
    wickUpColor: '#aeb2bc', wickDownColor: '#8a8f9c'
  });
  var markers = LC.createSeriesMarkers(series, []);

  // Display times per candle, strictly increasing (a DST fall-back hour
  // would otherwise repeat a time, which the chart rejects).
  var dt = [], byDisp = {};
  function recompute() {
    dt = []; byDisp = {};
    var prev = -Infinity;
    candles.forEach(function (c, i) {
      var x = c.t + offset(c.t);
      if (x <= prev) x = prev + 1;
      dt.push(x); byDisp[x] = i; prev = x;
    });
  }
  function bar(i) { var c = candles[i]; return { time: dt[i], open: c.o, high: c.h, low: c.l, close: c.c }; }
  function shownCount() { return replay === null ? candles.length : replay; }

  // ---- events: every marker with the candle it sits on (at) and the
  // candle from whose close (or open, for fills) it is known (known).
  var events = [];
  function buildEvents() {
    events = [];
    swings.forEach(function (s) {
      var i = byTime[s.t];
      if (i === undefined) return;
      events.push({ id: 'sw:' + s.id, kind: s.type, at: i, known: s.cfi, obj: s });
    });
    signals.forEach(function (s) { events.push({ id: 'sg:' + s.id, kind: 'signal', at: s.i, known: s.i, obj: s }); });
    trades.forEach(function (t) {
      events.push({ id: 'en:' + t.no, kind: 'entry', at: t.ei, known: t.ei, obj: t });
      events.push({ id: 'ex:' + t.no, kind: 'exit', at: t.xi, known: t.xi, obj: t });
    });
  }
  function visibleEvents() {
    var n = shownCount();
    return events.filter(function (e) { return show[e.kind] && e.known < n && e.at < n; });
  }
  function marker(e) {
    var big = e.id === selected ? 2 : 1;
    switch (e.kind) {
      case 'low': return { time: dt[e.at], position: 'belowBar', color: col.low, shape: 'arrowUp', id: e.id, size: big };
      case 'high': return { time: dt[e.at], position: 'aboveBar', color: col.high, shape: 'arrowDown', id: e.id, size: big };
      case 'signal': return { time: dt[e.at], position: 'belowBar', color: col.signal, shape: 'circle', id: e.id, size: big, text: 'Buy signal' };
      case 'entry': return { time: dt[e.at], position: 'belowBar', color: col.entry, shape: 'arrowUp', id: e.id, size: big, text: 'Entry #' + e.obj.no };
      case 'exit': return { time: dt[e.at], position: 'aboveBar', color: col.exit, shape: 'arrowDown', id: e.id, size: big, text: 'Exit #' + e.obj.no };
    }
  }
  function drawMarkers() {
    var list = visibleEvents().map(marker);
    list.sort(function (a, b) { return a.time - b.time; });
    markers.setMarkers(list);
  }
  function drawAll() {
    var data = [];
    for (var i = 0; i < shownCount(); i++) data.push(bar(i));
    series.setData(data);
    drawMarkers();
    replayPos();
  }

  // ---- details
  var details = document.getElementById('details');
  function row(k, v) { return '<tr><th>' + esc(k) + '</th><td>' + v + '</td></tr>'; }
  function candleDetails(i) {
    var c = candles[i];
    return '<h3>Candle</h3><table>' + row('Candle', '#' + i + ' · ' + esc(label(c.t))) + row('Open', num(c.o)) + row('High', num(c.h)) +
      row('Low', num(c.l)) + row('Close', num(c.c)) + (c.v != null ? row('Volume', num(c.v)) : '') + '</table>';
  }
  function eventDetails(e) {
    var o = e.obj;
    if (e.kind === 'low' || e.kind === 'high') {
      var first = Math.max(0, o.ci - (+cfg.before));
      return '<h3 class="swing-' + e.kind + '">' + (e.kind === 'low' ? '▲ Swing low' : '▼ Swing high') + '</h3><table>' +
        row('Price', num(o.price)) + row('Swing time', esc(label(o.t))) +
        row('Confirmed', 'at the close of ' + esc(label(candles[o.cfi].t))) +
        row('Window', esc(cfg.method + ', ' + cfg.before + ' before / ' + cfg.after + ' after')) +
        row('Window candles', esc(label(candles[first].t) + ' – ' + label(candles[o.cfi].t))) +
        row('Centre candle', '#' + o.ci) + row('Confirming candle', '#' + o.cfi) + '</table>';
    }
    if (e.kind === 'signal') {
      return '<h3 class="sig">● ' + esc(o.label) + '</h3><table>' + row('Time', 'close of ' + esc(label(candles[o.i].t))) +
        row('Price', num(o.price)) + row('S1 → S2', num(o.s1) + ' → ' + num(o.s2)) + '</table><p class="muted">' + esc(o.why) + '</p>';
    }
    var cls = o.pnl < 0 ? 'loss' : 'gain';
    return '<h3 class="' + e.kind + '">' + (e.kind === 'entry' ? '▲ Entry' : '▼ Exit') + ' · trade #' + o.no + '</h3><table>' +
      row('Entry', esc(label(candles[o.ei].t)) + ' @ ' + num(o.entry_price)) + row('Entry reason', esc(o.entry_reason)) +
      row('Exit', esc(label(candles[o.xi].t)) + ' @ ' + num(o.exit_price)) + row('Exit reason', esc(o.exit_reason)) +
      row('Quantity', num(o.qty)) + row('Costs', money(o.costs)) +
      row('P/L', '<span class="' + cls + '">' + money(o.pnl) + ' (' + o.return_pct.toFixed(2) + '%)</span>') + '</table>';
  }
  function showDetails(i, list) {
    var html = '';
    list.forEach(function (e) { html += eventDetails(e); });
    if (i != null) html += candleDetails(i);
    details.className = '';
    details.innerHTML = (html || '<span class="muted">Nothing here.</span>') + '<p class="muted">Times in ' + esc(zoneName()) + '.</p>';
  }

  chart.subscribeClick(function (p) {
    if (!p || p.time === undefined) return;
    var vis = visibleEvents();
    var i = byDisp[p.time];
    if (i === undefined || i >= shownCount()) i = null;
    var hit = p.hoveredObjectId ? vis.filter(function (e) { return e.id === p.hoveredObjectId; }) : [];
    if (!hit.length && i !== null) hit = vis.filter(function (e) { return e.at === i; });
    selected = hit.length ? hit[0].id : null;
    drawMarkers();
    markRows();
    showDetails(i, hit);
  });

  // ---- lists (click → locate on the chart)
  var lists = [
    { el: document.getElementById('swing-list'), head: '<th>Type</th><th>Swing time</th><th>Confirmed at close of</th><th class="num">Price</th>',
      items: function () { return events.filter(function (e) { return e.kind === 'low' || e.kind === 'high'; }); },
      row: function (e) { var s = e.obj; return '<td class="swing-' + s.type + '">' + (s.type === 'low' ? '▲ low' : '▼ high') + '</td><td>' +
        esc(label(s.t)) + '</td><td>' + esc(label(candles[s.cfi].t)) + '</td><td class="num">' + num(s.price) + '</td>'; } },
    { el: document.getElementById('signal-list'), head: '<th>Signal</th><th>At close of</th><th class="num">Price</th><th class="num">S1 → S2</th>',
      items: function () { return events.filter(function (e) { return e.kind === 'signal'; }); },
      row: function (e) { var s = e.obj; return '<td class="sig">● ' + esc(s.label) + '</td><td>' + esc(label(candles[s.i].t)) +
        '</td><td class="num">' + num(s.price) + '</td><td class="num">' + num(s.s1) + ' → ' + num(s.s2) + '</td>'; } },
    { el: document.getElementById('trade-list'), head: '<th>#</th><th>Entry</th><th>Exit</th><th class="num">P/L</th><th class="num">Return</th>',
      items: function () { return events.filter(function (e) { return e.kind === 'entry'; }); },
      row: function (e) { var t = e.obj, cls = t.pnl < 0 ? 'loss' : 'gain'; return '<td>' + t.no + '</td><td>' + esc(label(candles[t.ei].t)) +
        '</td><td>' + esc(label(candles[t.xi].t)) + ' · ' + esc(t.exit_reason) + '</td><td class="num ' + cls + '">' + money(t.pnl) +
        '</td><td class="num ' + cls + '">' + t.return_pct.toFixed(2) + '%</td>'; } }
  ];
  function buildLists() {
    lists.forEach(function (l) {
      if (!l.el) return;
      var items = l.items();
      var html = '<table><tr>' + l.head + '</tr>';
      items.forEach(function (e) { html += '<tr data-id="' + esc(e.id) + '" data-k>' + l.row(e) + '</tr>'; });
      if (!items.length) html += '<tr><td colspan="5" class="muted">None.</td></tr>';
      l.el.innerHTML = html + '</table>';
    });
  }
  function markRows() {
    document.querySelectorAll('.pick-list tr.sel').forEach(function (r) { r.classList.remove('sel'); });
    if (!selected) return;
    var key = selected.indexOf('ex:') === 0 ? 'en:' + selected.slice(3) : selected;
    document.querySelectorAll('.pick-list tr[data-id="' + key + '"]').forEach(function (r) { r.classList.add('sel'); });
  }
  lists.forEach(function (l) {
    if (l.el) l.el.addEventListener('click', function (ev) {
      var tr = ev.target.closest('tr[data-id]');
      if (tr) focus(tr.dataset.id);
    });
  });
  function focus(id) {
    var e = events.filter(function (x) { return x.id === id; })[0];
    if (!e) return;
    var lastNeeded = e.kind === 'entry' ? e.obj.xi : Math.max(e.known, e.at);
    if (replay !== null && replay <= lastNeeded) { stop(); replay = null; drawAll(); }
    var kinds = e.kind === 'entry' ? ['entry', 'exit'] : [e.kind];
    kinds.forEach(function (k) {
      if (!show[k]) { show[k] = true; var cb = document.getElementById('show-' + k); if (cb) cb.checked = true; }
    });
    selected = e.id;
    drawMarkers();
    markRows();
    var from = e.at, to = e.kind === 'entry' ? e.obj.xi : e.at;
    var pad = Math.max(40, (to - from) / 2);
    chart.timeScale().setVisibleLogicalRange({ from: from - pad, to: to + pad });
    var shown = [e];
    if (e.kind === 'entry') shown.push(events.filter(function (x) { return x.id === 'ex:' + e.obj.no; })[0]);
    showDetails(e.at, shown);
  }

  // ---- toolbar
  document.querySelectorAll('[data-range]').forEach(function (b) {
    b.addEventListener('click', function () {
      var n = shownCount();
      if (!n) return;
      var days = +b.dataset.range;
      if (!days) { chart.timeScale().fitContent(); return; }
      chart.timeScale().setVisibleRange({ from: dt[n - 1] - days * 86400, to: dt[n - 1] });
    });
  });
  Object.keys(show).forEach(function (k) {
    var cb = document.getElementById('show-' + k);
    if (cb) cb.addEventListener('change', function () { show[k] = cb.checked; drawMarkers(); });
  });
  var tzSel = document.getElementById('tz');
  tzSel.addEventListener('change', function () {
    var range = chart.timeScale().getVisibleLogicalRange();
    tzMode = tzSel.value;
    recompute();
    chart.applyOptions({ timeScale: { timeVisible: !daily || tzMode === 'utc' } });
    drawAll();
    buildLists();
    markRows();
    if (range) chart.timeScale().setVisibleLogicalRange(range);
    var e = selected && events.filter(function (x) { return x.id === selected; })[0];
    if (e) showDetails(e.at, [e]);
  });

  // ---- replay
  var playBtn = document.getElementById('rp-play');
  var posEl = document.getElementById('rp-pos');
  var speedSel = document.getElementById('rp-speed');
  function replayPos() {
    if (replay === null) { posEl.textContent = ''; return; }
    var c = candles[replay - 1];
    var known = visibleEvents();
    var count = function (k) { return known.filter(function (e) { return e.kind === k; }).length; };
    posEl.textContent = 'candle ' + replay + ' / ' + candles.length + (c ? ' · ' + label(c.t) : '') + ' · ' +
      (count('low') + count('high')) + ' swings' + (signals.length ? ' · ' + count('signal') + ' signals' : '') +
      (trades.length ? ' · ' + count('entry') + ' entries' : '');
  }
  function startReplay() {
    var r = chart.timeScale().getVisibleLogicalRange();
    var from = r ? Math.max(1, Math.floor(r.from)) : 1;
    replay = Math.min(from, candles.length);
    drawAll();
  }
  function forward() {
    if (replay === null) startReplay();
    if (replay >= candles.length) { stop(); return false; }
    var before = visibleEvents().length;
    series.update(bar(replay));
    replay++;
    if (visibleEvents().length !== before) drawMarkers();
    replayPos();
    return true;
  }
  function stop() {
    if (timer) clearInterval(timer);
    timer = null;
    playBtn.textContent = '▶︎ Play';
  }
  function play() {
    if (replay === null || replay >= candles.length) startReplay();
    playBtn.textContent = '❚❚ Pause';
    timer = setInterval(function () { if (!forward()) stop(); }, 1000 / (+speedSel.value || 5));
  }
  playBtn.addEventListener('click', function () { timer ? stop() : play(); });
  speedSel.addEventListener('change', function () { if (timer) { stop(); play(); } });
  document.getElementById('rp-step').addEventListener('click', function () { stop(); forward(); });
  document.getElementById('rp-back').addEventListener('click', function () {
    stop();
    if (replay === null) startReplay();
    if (replay > 1) { replay--; drawAll(); }
  });
  document.getElementById('rp-exit').addEventListener('click', function () { stop(); replay = null; drawAll(); });

  // ---- load
  function getJSON(url) {
    return url ? fetch(url, { credentials: 'same-origin' }).then(function (r) {
      if (!r.ok) throw new Error(url + ': ' + r.status); return r.json(); }) : Promise.resolve(null);
  }
  Promise.all([getJSON(cfg.candles), getJSON(cfg.events)]).then(function (res) {
    candles = res[0] || [];
    var ev = res[1] || {};
    swings = ev.swings || []; signals = ev.signals || []; trades = ev.trades || [];
    candles.forEach(function (c, i) { byTime[c.t] = i; });
    recompute();
    buildEvents();
    drawAll();
    buildLists();
    var m = /(swing|signal|trade)=([0-9a-z]+)/.exec(location.hash);
    var id = m && ({ swing: 'sw:', signal: 'sg:', trade: 'en:' })[m[1]] + m[2];
    if (id && events.some(function (e) { return e.id === id; })) focus(id);
    else if (candles.length > 250) chart.timeScale().setVisibleLogicalRange({ from: candles.length - 250, to: candles.length });
  }).catch(function (e) {
    details.className = 'flash err';
    details.textContent = 'Could not load chart data: ' + e.message;
  });
})();
