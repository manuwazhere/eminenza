// The Download section.
// The server writes every word and number (the JSON of the refresh carries
// them already written) and decides the filter, the search and the order;
// this script only puts them in place, row by row, so that the selection,
// the focus and the scroll stay while the data change.
(function () {
  "use strict";

  // The notice of a lost connection is in app.js (window.eminenzaLinkDown).
  function linkDown(on) {
    if (window.eminenzaLinkDown) { window.eminenzaLinkDown(on); }
  }

  var app, rows, blank, detail, inner, scroller;
  var params = {};
  var selected = new Set();
  var anchor = null;     // the last row clicked, for a range with Shift
  var openHash = null;   // the torrent in the panel
  var openTab = "generale";
  var timer = null, detailTimer = null;
  var inflight = null;
  var FAIL_RETRY = 3000, DETAIL_EVERY = 4000, TIMEOUT = 4000;

  function wide() { return window.matchMedia("(min-width: 900px)").matches; }

  function readParams() {
    var q = new URLSearchParams(location.search);
    params = {};
    ["filtro", "ordina", "verso", "q", "richiesta"].forEach(function (k) {
      if (q.get(k)) { params[k] = q.get(k); }
    });
  }

  function query() {
    var q = new URLSearchParams();
    Object.keys(params).forEach(function (k) { if (params[k]) { q.set(k, params[k]); } });
    return q.toString();
  }

  function keepURL() {
    var q = query();
    history.replaceState(null, "", "download" + (q ? "?" + q : ""));
  }

  function withTimeout(url, opts) {
    var ctl = new AbortController();
    var t = setTimeout(function () { ctl.abort(); }, TIMEOUT);
    opts = opts || {};
    opts.signal = ctl.signal;
    opts.credentials = "same-origin";
    var p = fetch(url, opts);
    p.finally(function () { clearTimeout(t); });
    p.abort = function () { ctl.abort(); };
    return p;
  }

  function schedule(ms) {
    clearTimeout(timer);
    timer = setTimeout(poll, ms);
  }

  function poll() {
    clearTimeout(timer);
    if (document.hidden) { return; } // asked again when the tab shows
    if (inflight) { inflight.abort(); }
    var req = withTimeout("download/dati?" + query());
    inflight = req;
    req.then(function (r) {
      if (!r.ok) { throw new Error("status " + r.status); }
      return r.json();
    }).then(function (data) {
      if (inflight !== req) { return; }
      inflight = null;
      linkDown(false);
      apply(data);
      schedule(data.next || 5000);
    }).catch(function (err) {
      if (inflight !== req) { return; } // replaced by a newer one
      inflight = null;
      linkDown(true);
      schedule(FAIL_RETRY);
    });
  }

  function setText(el, v) {
    if (el && el.textContent !== v) { el.textContent = v; }
  }

  // the load wraps between its pieces, never inside one (as view.LoadPieces gives them to the page); the dots are of the style
  function setPieces(el, list) {
    if (!el || el.textContent === list.join(" ")) { return; }
    el.textContent = "";
    list.forEach(function (v, i) {
      var s = document.createElement("span");
      s.className = "piece";
      s.textContent = v;
      if (i) { el.append(" "); }
      el.append(s);
    });
  }

  // cut is a value in the two pieces the wide list lines up: view.CutValue.
  function cut(k, v) {
    var at = k === "peers" ? v.indexOf(" / ") : k === "ratio" ? v.indexOf(",") : v.lastIndexOf(" ");
    return at < 0 ? [v, ""] : [v.slice(0, at), v.slice(at)];
  }

  function fillRow(tr, r) {
    tr.dataset.h = r.h;
    tr.dataset.acts = r.acts;
    var cls = "st-" + r.cls + (selected.has(r.h) ? " sel" : "");
    if (tr.className !== cls) { tr.className = cls; }
    tr.querySelectorAll("[data-k]").forEach(function (el) {
      var v = r[el.dataset.k];
      setText(el, v == null ? "" : String(v));
    });
    tr.querySelectorAll("[data-v]").forEach(function (el) {
      var v = r[el.dataset.v], two = cut(el.dataset.v, v == null ? "" : String(v));
      setText(el.children[0], two[0]);
      setText(el.children[1], two[1]);
    });
    var a = tr.querySelector(".dlname");
    if (a && a.getAttribute("href") !== "download/t/" + r.h) { a.setAttribute("href", "download/t/" + r.h); }
    var fill = tr.querySelector(".fill");
    if (fill && fill.getAttribute("width") !== String(r.pct)) { fill.setAttribute("width", String(r.pct)); }
    if (a && a.id !== "n-" + r.h) { a.id = "n-" + r.h; }
    var cb = tr.querySelector(".c-sel input");
    if (cb) {
      cb.checked = selected.has(r.h);
      if (cb.getAttribute("aria-labelledby") !== "n-" + r.h) { cb.setAttribute("aria-labelledby", "n-" + r.h); }
    }
    tr.setAttribute("aria-selected", selected.has(r.h) ? "true" : "false");
  }

  function apply(data) {
    // the filters and their counts
    (data.counts || []).forEach(function (c) {
      setText(app.querySelector('[data-count="' + c.k + '"]'), String(c.n));
      var chip = app.querySelector('[data-filter="' + c.k + '"]');
      if (chip) {
        if (c.cur) { chip.setAttribute("aria-current", "true"); } else { chip.removeAttribute("aria-current"); }
      }
    });
    // the headings of the sort
    (data.sorts || []).forEach(function (s) {
      var a = app.querySelector('[data-sort="' + s.Key + '"]');
      if (!a) { return; }
      a.setAttribute("href", s.Href);
      a.parentNode.setAttribute("aria-sort", s.AriaSort);
    });
    // the rows: kept, updated in place, moved only when out of place
    var old = {};
    rows.querySelectorAll("tr[data-h]").forEach(function (tr) { old[tr.dataset.h] = tr; });
    var want = {};
    var prev = null;
    (data.rows || []).forEach(function (r) {
      want[r.h] = true;
      var tr = old[r.h];
      if (!tr) {
        tr = blank.content.firstElementChild.cloneNode(true);
      }
      fillRow(tr, r);
      var at = prev ? prev.nextElementSibling : rows.firstElementChild;
      if (at !== tr) { rows.insertBefore(tr, at); }
      prev = tr;
    });
    Object.keys(old).forEach(function (h) {
      if (!want[h]) { old[h].remove(); }
    });
    // a selected torrent that left the list (filter, search, removed) is no
    // more selected: the actions touch only what is on the screen
    selected.forEach(function (h) { if (!want[h]) { selected.delete(h); } });
    var empty = document.getElementById("dl-empty");
    setText(empty, data.empty || "");
    empty.hidden = !data.empty;
    // the status bar
    var t = data.totals || {};
    ["down", "up", "conns", "active", "brakeText", "all", "port", "dhtText", "portText",
      "portWord", "portNumber", "dhtWord", "connCount", "load", "freeSize"].forEach(function (k) {
      var v = t[k] || "";
      app.querySelectorAll('[data-t="' + k + '"]').forEach(function (el) { // some are twice: the bar of a phone is another
        if (k === "active") { setPieces(el, v.split(" · ")); return; }
        setText(el, v);
      });
    });
    app.querySelectorAll("#dl-phone [data-net]").forEach(function (el) { el.hidden = !t.net; });
    app.querySelectorAll("#dl-phone [data-lamp]").forEach(function (el) { el.classList.toggle("on", !!t[el.dataset.lamp]); });
    var pfree = document.getElementById("dl-pfree"), phone = document.getElementById("dl-phone");
    if (pfree) { pfree.hidden = !t.freeSize; }
    if (phone) { phone.toggleAttribute("data-braked", !!t.braked); }
    // the free space: nothing when it is not known
    var free = app.querySelector('[data-t="free"]');
    if (free) { setText(free, t.free || ""); free.hidden = !t.free; }
    var net = document.getElementById("dl-net");
    if (net) { net.hidden = !t.net; }
    var dht = document.getElementById("dl-dht"), port = document.getElementById("dl-port");
    if (dht) { dht.classList.toggle("on", !!t.dhtOn); }
    if (port) { port.classList.toggle("on", !!t.portOn); }
    var brake = document.getElementById("dl-brake");
    if (brake) {
      brake.hidden = !t.braked;
      if (!t.braked) { brake.open = false; }
    }
    actionBar();
    layout(); // the status bar may have changed its height
  }

  // The bar of the actions: enabled when some row selected can take it.
  function actionBar() {
    var count = document.getElementById("dl-selcount");
    var n = selected.size;
    if (count) {
      setText(count, n === 0 ? count.dataset.none : n + " " + (n === 1 ? count.dataset.single : count.dataset.many));
    }
    app.querySelectorAll("#dl-actions [data-act]").forEach(function (b) {
      var act = b.dataset.act;
      var ok = false;
      selected.forEach(function (h) {
        var tr = rows.querySelector('tr[data-h="' + h + '"]');
        if (!tr) { return; }
        if (act === "elimina" || (" " + tr.dataset.acts + " ").indexOf(" " + act + " ") >= 0) { ok = true; }
      });
      b.disabled = !ok;
    });
    // on a phone the bar is there only with a selection, in place of the status bar
    app.classList.toggle("has-sel", n > 0);
    var un = app.querySelector("[data-unselect]");
    if (un) { un.disabled = n === 0; }
    var all = document.getElementById("dl-all");
    if (all) {
      var total = rows.querySelectorAll("tr[data-h]").length;
      all.checked = total > 0 && n === total;
      all.indeterminate = n > 0 && n < total;
    }
  }

  function markSelection() {
    rows.querySelectorAll("tr[data-h]").forEach(function (tr) {
      var on = selected.has(tr.dataset.h);
      tr.classList.toggle("sel", on);
      tr.setAttribute("aria-selected", on ? "true" : "false");
      var cb = tr.querySelector(".c-sel input");
      if (cb) { cb.checked = on; }
    });
    actionBar();
  }

  function visibleHashes() {
    return Array.prototype.map.call(rows.querySelectorAll("tr[data-h]"), function (tr) { return tr.dataset.h; });
  }

  function selectRange(to) {
    var order = visibleHashes();
    var a = order.indexOf(anchor), b = order.indexOf(to);
    if (a < 0 || b < 0) { selected.add(to); return; }
    if (a > b) { var x = a; a = b; b = x; }
    for (var i = a; i <= b; i++) { selected.add(order[i]); }
  }

  function notices(list) {
    var box = document.getElementById("avvisi");
    if (!box) { return; }
    box.textContent = "";
    (list || []).forEach(function (m) {
      var p = document.createElement("p");
      p.className = "notice error";
      p.textContent = m;
      box.appendChild(p);
    });
  }

  function act(action, hashes) {
    var body = new URLSearchParams();
    body.set("azione", action);
    hashes.forEach(function (h) { body.append("h", h); });
    return withTimeout("download/azione", { method: "POST", body: body }).then(function (r) {
      return r.json();
    }).then(function (res) {
      linkDown(false);
      notices(res.errors);
    }).catch(function () {
      linkDown(true);
    }).then(function () {
      if (app.dataset.page === "detail") { refreshDetail(); } else { poll(); if (openHash) { refreshDetail(); } }
    });
  }

  function runBar(action) {
    var hashes = [];
    selected.forEach(function (h) {
      var tr = rows.querySelector('tr[data-h="' + h + '"]');
      if (!tr) { return; }
      if (action === "elimina" || (" " + tr.dataset.acts + " ").indexOf(" " + action + " ") >= 0) { hashes.push(h); }
    });
    if (hashes.length === 0) { return; }
    if (action === "elimina") {
      // with a mouse the plan opens in a window (app.js)
      if (window.eminenzaConfirm && window.eminenzaConfirm("download/elimina?h=" + hashes.join("&h="), app.querySelector('#dl-actions [data-act="elimina"]'))) { return; }
      var q = new URLSearchParams();
      hashes.forEach(function (h) { q.append("h", h); });
      location.href = "download/elimina?" + q.toString();
      return;
    }
    act(action, hashes);
  }

  // The panel of one torrent: under the table on a wide screen, a page on a
  // phone. It is HTML of the server, asked again every four seconds (files
  // and peers are read only for it, and not every second); the
  // places scrolled inside it are kept.
  function openDetail(h) {
    openHash = h;
    if (detail.hidden) {
      detail.hidden = false;
      layout();
    }
    refreshDetail();
  }

  function closeDetail() {
    openHash = null;
    clearTimeout(detailTimer);
    detail.hidden = true;
    inner.textContent = "";
    layout();
  }

  // A wide screen: the list and the panel of the detail share the height
  // that the header and the status bar leave; the list scrolls by itself.
  // The height of the panel is kept as a part of the window (not in
  // pixels), only from a wide screen, and the list keeps at least 40% of
  // the room. Dragged low, the panel keeps only its head.
  var PANEL_KEY = "eminenza.download.panelPart", GAP = 8;
  var PANEL_DEFAULT = 0.4, COLLAPSE_AT = 150, LIST_KEEPS = 0.4;
  var panelPart = PANEL_DEFAULT;
  function storedPanel() {
    try {
      var v = Number(localStorage.getItem(PANEL_KEY));
      return v > 0 && v < 1 ? v : PANEL_DEFAULT;
    } catch (e) { return PANEL_DEFAULT; }
  }
  function storePanel() {
    if (!wide()) { return; }
    try { localStorage.setItem(PANEL_KEY, String(panelPart)); } catch (e) { /* not kept: the default next time */ }
  }
  // The bar of a phone: one line, that opens on the others. Closed the first
  // time; this browser remembers how it was left. A refresh writes the values
  // alone, so it neither closes it nor moves the focus.
  var BAR_KEY = "eminenza.download.barOpen";
  function initPhoneBar() {
    var status = document.getElementById("dl-status"), phone = document.getElementById("dl-phone"), button = document.getElementById("dl-pbar");
    if (!status || !phone || !button) { return; }
    var open = false;
    try { open = localStorage.getItem(BAR_KEY) === "1"; } catch (e) { /* closed */ }
    // the room under the last torrent is as high as the bar, that grows with what is open in it
    function fit() {
      var root = document.documentElement, atEnd = window.scrollY > 0 && window.scrollY + window.innerHeight >= root.scrollHeight - 2;
      app.style.setProperty("--dl-bar-h", status.offsetHeight + "px");
      if (atEnd) { window.scrollTo(0, root.scrollHeight); }
    }
    function show() {
      phone.classList.toggle("closed", !open);
      button.setAttribute("aria-expanded", String(open));
      fit();
    }
    button.addEventListener("click", function () {
      open = !open;
      try { localStorage.setItem(BAR_KEY, open ? "1" : "0"); } catch (e) { /* not kept: closed the next time */ }
      show();
    });
    phone.classList.add("ready");
    show();
    if (window.ResizeObserver) { new ResizeObserver(fit).observe(status); } else { window.addEventListener("resize", fit); }
  }
  function statusHeight() {
    var status = document.getElementById("dl-status");
    return status ? status.offsetHeight : 0;
  }
  // room: the height for the list and the panel together
  function room() {
    return window.innerHeight - (scroller.getBoundingClientRect().top + window.scrollY) - statusHeight() - 2 * GAP;
  }
  function rowHeight() {
    var tr = rows && rows.querySelector("tr[data-h]");
    return tr ? tr.offsetHeight : 0;
  }
  // The list and the panel share the room; the list is a whole number of
  // rows (the head is a table above it), so that no row is cut at the
  // bottom when the list is at its start: rounded up while the panel can
  // give the room, down otherwise.
  function layout() {
    if (!scroller) { return; }
    var root = document.documentElement;
    if (!wide()) {
      app.style.removeProperty("--dl-list-h");
      root.classList.remove("dlfixed");
      detail.classList.remove("collapsed");
      return;
    }
    root.classList.add("dlfixed");
    app.style.setProperty("--dl-status-h", statusHeight() + "px");
    var rh = rowHeight();
    var r = room() - 1; // the bottom border of the box of the list
    var collapsed = Math.round(panelPart * window.innerHeight) < COLLAPSE_AT;
    detail.classList.toggle("collapsed", collapsed);
    var list;
    if (detail.hidden) {
      list = r + GAP; // down to the status bar
      if (rh) { list = Math.floor(list / rh) * rh; }
    } else if (collapsed) {
      list = r - detail.offsetHeight;
      if (rh) { list = Math.floor(list / rh) * rh; }
    } else {
      var p = Math.max(COLLAPSE_AT, Math.min(Math.round(panelPart * window.innerHeight), Math.round(r * (1 - LIST_KEEPS))));
      list = r - p;
      if (rh) {
        var up = Math.ceil(list / rh) * rh;
        list = r - up >= COLLAPSE_AT ? up : Math.floor(list / rh) * rh;
      }
      app.style.setProperty("--dl-panel-h", (r - list) + "px");
    }
    app.style.setProperty("--dl-list-h", Math.max(rh || 120, list) + "px");
  }

  // The columns, on a wide screen, as in qBittorrent: the head can be
  // dragged to change a width. The table always fills the box: dragging
  // the right edge of a column takes the width from, or gives it to, the
  // column next to it (the last one gives to the one before), and no other
  // changes. A double click fits the column to what is shown now (the head
  // and the rows in sight).
  //
  // What is kept in the browser is not pixels but PROPORTIONS (the share
  // of each column in the whole), so that a width chosen on a big screen is
  // the same part of the table on a small one. Every column has a minimum
  // (--cmin on its <col>, in app.css, the same for everybody): a column
  // never goes below it, the others give what it lacks. A column never
  // resized has the default: its minimum plus a part of what is left,
  // by --cgrow, up to its maximum (--cmax), and what the others do not take
  // is of the name. Where the minima no longer fit the stylesheet switches to
  // the compact view (the columns of numbers go under the name); the script
  // only lays out the columns that are shown.
  var COLS_KEY = "eminenza.download.cols.v2", OLD_COLS_KEY = "eminenza.download.columns";
  var share = {}; // key -> its part of the whole (they sum to 1); empty = the default
  var colInfo = {}; // key -> {min, max, grow} in pixels, read from the stylesheet
  var curW = {}; // key -> the width now, in pixels, of the columns shown
  function cssLength(v) {
    var n = parseFloat(v);
    if (!isFinite(n)) { return 0; }
    return /rem\s*$/.test(v) ? n * parseFloat(getComputedStyle(document.documentElement).fontSize) : n;
  }
  function loadCols() {
    share = {};
    try {
      localStorage.removeItem(OLD_COLS_KEY); // widths in pixels of an older version: not used, the default instead
      var v = JSON.parse(localStorage.getItem(COLS_KEY) || "null");
      if (v && v.v === 1 && v.w && typeof v.w === "object") {
        var sum = 0, ok = true;
        Object.keys(v.w).forEach(function (k) {
          var n = v.w[k];
          if (typeof n !== "number" || !isFinite(n) || n <= 0) { ok = false; }
          sum += n;
        });
        if (ok && sum > 0) {
          Object.keys(v.w).forEach(function (k) { share[k] = v.w[k] / sum; });
        }
      }
    } catch (e) { share = {}; }
  }
  function saveCols() {
    try {
      if (Object.keys(share).length) { localStorage.setItem(COLS_KEY, JSON.stringify({ v: 1, w: share })); } else { localStorage.removeItem(COLS_KEY); }
    } catch (e) { /* not kept: the default next time */ }
  }
  function colKey(el) {
    var m = /(?:^|\s)c-([a-z]+)/.exec(el.className);
    return m ? m[1] : "";
  }
  function headCells() {
    return Array.prototype.slice.call(document.querySelectorAll(".dlheadtable thead th"));
  }
  function readInfo() {
    colInfo = {};
    headCells().forEach(function (th) {
      var k = colKey(th);
      var col = document.querySelector(".dlheadtable col.c-" + k);
      if (!col || k === "sel") { return; }
      var cs = getComputedStyle(col);
      colInfo[k] = { min: cssLength(cs.getPropertyValue("--cmin")), max: cssLength(cs.getPropertyValue("--cmax")) || Infinity, grow: parseFloat(cs.getPropertyValue("--cgrow")) || 0 };
    });
  }
  // the columns that are shown (the compact view hides some), without the box
  function shownKeys() {
    var out = [];
    headCells().forEach(function (th) {
      var k = colKey(th);
      if (colInfo[k] && getComputedStyle(th).display !== "none") { out.push(k); }
    });
    return out;
  }
  // the room for the columns: the width of the list less the box of the selection
  function colRoom() {
    return Math.max(0, scroller.clientWidth - selWidth());
  }
  // the width of the box of the selection, as it is drawn: from its cell, never from the style of its <col>
  // (Safari gives "auto" there, which was read as 0 and left the columns one box too wide for the list)
  function selWidth() {
    var th = document.querySelector(".dlheadtable thead th.c-sel");
    var w = th ? th.getBoundingClientRect().width : 0;
    if (w > 0) { return w; }
    var rem = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
    return 2.5 * rem; // the width in app.css, when the cell cannot be measured
  }
  // the part of each column when nothing was chosen: only to start from when
  // the first one is (for the columns that are not shown)
  function defaultShare(keys) {
    var min = 0, grow = 0, out = {}, total = 0;
    keys.forEach(function (k) { min += colInfo[k].min; grow += colInfo[k].grow; });
    keys.forEach(function (k) {
      out[k] = colInfo[k].min + (grow ? colInfo[k].grow / grow : 0) * min * 0.5;
      total += out[k];
    });
    keys.forEach(function (k) { out[k] /= total; });
    return out;
  }
  // widths: every column its wish, scaled to the room; the ones that would go
  // under their minimum stay on it and the others give what it lacks
  function distribute(keys, want, room) {
    var w = {}, fixed = {};
    for (var again = true; again;) {
      again = false;
      var fixedSum = 0, free = 0, nFree = 0;
      keys.forEach(function (k) {
        if (fixed[k]) { fixedSum += colInfo[k].min; } else { free += want[k]; nFree++; }
      });
      var left = room - fixedSum;
      keys.forEach(function (k) {
        w[k] = fixed[k] ? colInfo[k].min : (free > 0 ? want[k] * left / free : left / nFree);
      });
      keys.forEach(function (k) {
        if (!fixed[k] && w[k] < colInfo[k].min) { fixed[k] = true; again = true; }
      });
    }
    return w;
  }
  function wishes(keys, room) {
    var want = {}, min = 0, grow = 0;
    if (Object.keys(share).length) {
      var seed = defaultShare(Object.keys(colInfo));
      keys.forEach(function (k) { want[k] = share[k] || seed[k]; });
      return want;
    }
    keys.forEach(function (k) { min += colInfo[k].min; grow += colInfo[k].grow; });
    keys.forEach(function (k) {
      want[k] = colInfo[k].min + (grow ? colInfo[k].grow / grow : 0) * Math.max(0, room - min);
    });
    if (want.nome) {
      keys.forEach(function (k) {
        var over = want[k] - Math.max(colInfo[k].min, colInfo[k].max);
        if (k !== "nome" && over > 0) { want[k] -= over; want.nome += over; }
      });
    }
    return want;
  }
  // whole pixels that add up to the room (what is left goes to the widest)
  function whole(keys, w, room) {
    var sum = 0, widest = keys[0];
    keys.forEach(function (k) {
      w[k] = Math.floor(w[k] + 0.01); // a width kept as a part of the whole comes back a hair under its pixel
      sum += w[k];
      if (w[k] > w[widest]) { widest = k; }
    });
    if (keys.length && room > sum) { w[widest] += Math.floor(room) - sum; }
    return w;
  }
  // the columns of the list that the files and the peers of the panel take as they are
  var detailCols = ["dimensione", "avanzamento", "giu", "su"];
  function paint() {
    Object.keys(colInfo).forEach(function (k) {
      var px = curW[k] ? curW[k] + "px" : "";
      document.querySelectorAll(".dltable col.c-" + k).forEach(function (c) { c.style.width = px; });
    });
    // the table of the files in the panel takes the same widths: on the box of
    // the page, which no refresh of the panel replaces
    detailCols.forEach(function (k) {
      if (curW[k]) { app.style.setProperty("--dl-w-" + k, curW[k] + "px"); } else { app.style.removeProperty("--dl-w-" + k); }
    });
    // Avanzamento of the list on one line (a whole screen, app.css): the panel follows it
    var pw = wide() && document.querySelector(".dltable .c-avanzamento .pw");
    if (pw && getComputedStyle(pw).flexDirection === "row") { app.setAttribute("data-avline", ""); } else { app.removeAttribute("data-avline"); }
    fitPeers();
  }
  // The peers of the panel (app.css, .dlpeerstab): Indirizzo and Client as
  // wide as what they hold, inside a minimum and a cap (in rem). With the
  // list above, the client is widened or narrowed so that Avanzamento starts
  // where the one of the list starts, but for that never under what it holds
  // up to PEER_CLIENT_KEEP (the usual names, «Transmission 2.0.4» 9.41rem);
  // without the list, or when the list starts it too far left or right, the
  // client keeps that much. The columns in more (Origine, Rete, Ricevuti,
  // Inviati) come where they fit in what the others leave, by PEER_MORE:
  // Rete, then Ricevuti and Inviati together, then Origine (data-fit names
  // them); the room left over goes in equal parts to the columns shown
  // (--pw-extra, added to each in app.css), so that the table fills the
  // panel (--pw-width): when the client lines Avanzamento up, it gives back
  // its part and the one of the address. Nothing passes the panel: the
  // client first and the address after go down to their minima.
  var PEER_ADDR = [7, 20], PEER_CLIENT = [6, 16], PEER_CLIENT_KEEP = 10;
  var PEER_MORE = [["rete"], ["ricevuti", "inviati"], ["origine"]];
  function fitPeers() {
    var table = inner && inner.querySelector(".dlpeerstab");
    if (!table) { return; }
    table.style.removeProperty("--pw-extra");
    if (!wide()) {
      ["--pw-indirizzo", "--pw-client", "--pw-width"].forEach(function (k) { table.style.removeProperty(k); });
      table.removeAttribute("data-fit");
      return;
    }
    var rem = parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
    var vars = getComputedStyle(table);
    // a width of app.css, in rem or (--pw-av, from the list) in px
    function px(name) {
      var v = vars.getPropertyValue(name).trim();
      return parseFloat(v) * (/rem$/.test(v) ? rem : 1) || 0;
    }
    function natural(nth, lim) {
      var w = 0;
      table.querySelectorAll("tr > :nth-child(" + nth + ")").forEach(function (c) { w = Math.max(w, needed(c)); });
      return Math.min(Math.max(Math.ceil(w), lim[0] * rem), lim[1] * rem);
    }
    var addr = natural(1, PEER_ADDR), client = natural(2, PEER_CLIENT);
    var keep = Math.min(client, PEER_CLIENT_KEEP * rem);
    var more = { origine: px("--pw-origine"), rete: px("--pw-rete"), ricevuti: px("--pw-bytes"), inviati: px("--pw-bytes") };
    // Avanzamento, ↓ and ↑: the columns after the client always shown
    var after = px("--pw-av") + px("--pw-prog") + 2 * px("--pw-rate");
    var whole = table.parentElement.clientWidth;
    var list = app.dataset.page === "detail" ? null : document.querySelector(".dlheadtable thead th.c-avanzamento");
    var at = list ? list.getBoundingClientRect() : null, target = -1;
    if (at && at.width > 0) {
      var t = Math.round(at.left - table.getBoundingClientRect().left);
      if (t - addr >= keep && t + after <= whole) { target = t; }
    }
    if (target < 0) { client = keep; }
    var used = (target >= 0 ? target : addr + client) + after, fit = [];
    PEER_MORE.forEach(function (g) {
      var w = 0;
      g.forEach(function (k) { w += more[k]; });
      if (used + w <= whole) { used += w; fit = fit.concat(g); }
    });
    var shown = 5 + fit.length, extra = 0;
    if (target >= 0) {
      // Avanzamento at target: the columns after the client get an equal part
      // of what is left, and so does the address as far as the client keeps
      // what it must; the client takes what is left to reach target
      extra = Math.max(0, Math.floor((whole - used) / (shown - 2)));
      var give = Math.max(0, Math.min(extra, target - addr - keep));
      addr += give - extra;
      client = target - addr - 2 * extra;
    } else {
      extra = Math.max(0, Math.floor((whole - used) / shown));
      var room = whole - after;
      if (addr + client > room) {
        client = Math.max(PEER_CLIENT[0] * rem, room - addr);
        addr = Math.max(PEER_ADDR[0] * rem, room - client);
      }
    }
    var width = addr + client + after + shown * extra;
    fit.forEach(function (k) { width += more[k]; });
    table.style.setProperty("--pw-indirizzo", addr + "px");
    table.style.setProperty("--pw-client", client + "px");
    if (extra > 0) { table.style.setProperty("--pw-extra", extra + "px"); }
    table.style.setProperty("--pw-width", width + "px");
    table.setAttribute("data-fit", fit.join(" "));
  }
  function applyCols() {
    var reset = document.getElementById("dl-cols-reset");
    if (reset) { reset.hidden = Object.keys(share).length === 0; }
    if (!headCells().length) { return; }
    if (!wide()) {
      curW = {};
      paint();
      return;
    }
    readInfo();
    var keys = shownKeys(), room = colRoom();
    curW = whole(keys, distribute(keys, wishes(keys, room), room), room);
    Object.keys(colInfo).forEach(function (k) { if (keys.indexOf(k) < 0) { delete curW[k]; } });
    paint();
  }
  // key gets the width target (inside the minima of both) from its neighbour,
  // starting from the widths in from
  function moveEdge(key, target, from) {
    var keys = shownKeys(), i = keys.indexOf(key);
    if (i < 0 || keys.length < 2) { return from; }
    var nb = keys[i + 1] || keys[i - 1];
    var d = Math.round(target - from[key]);
    d = Math.max(colInfo[key].min - from[key], Math.min(from[nb] - colInfo[nb].min, d));
    var out = {};
    keys.forEach(function (k) { out[k] = from[k]; });
    out[key] = from[key] + d;
    out[nb] = from[nb] - d;
    return out;
  }
  // what is kept after a change: the shown columns take the width they have
  // now, as parts of the room, among the whole they had; the others stay
  function keepWidths() {
    var keys = shownKeys(), all = Object.keys(colInfo), seed = defaultShare(all);
    var old = {}, was = 0, sum = 0, total = 0;
    all.forEach(function (k) { old[k] = share[k] || seed[k]; });
    keys.forEach(function (k) { was += old[k]; sum += curW[k]; });
    var next = {};
    all.forEach(function (k) {
      next[k] = keys.indexOf(k) >= 0 ? curW[k] / sum * was : old[k];
      total += next[k];
    });
    share = {};
    all.forEach(function (k) { share[k] = Math.round(next[k] / total * 1e6) / 1e6; });
    saveCols();
  }
  // the width a cell needs for what it shows: from its leftmost to its
  // rightmost piece of text or picture, with 16 px on each side (border-box).
  // The arrow of the sort is in that margin where it is out of the flow.
  function needed(cell) {
    var lo = Infinity, hi = -Infinity, half = 0;
    function add(rect) {
      if (rect.width > 0) { lo = Math.min(lo, rect.left); hi = Math.max(hi, rect.right); }
    }
    var v = cell.querySelector(".dlv"), wrap = cell.style.whiteSpace;
    if (v && v.textContent.trim() && getComputedStyle(v).display === "block") { add(v.getBoundingClientRect()); } // the block of the values, in the middle
    if (v && getComputedStyle(v).display === "flex") { // two halves around the bar or the comma: the wider one counts twice
      Array.prototype.forEach.call(v.children, function (c) {
        var r = document.createRange();
        r.selectNodeContents(c);
        half = Math.max(half, r.getBoundingClientRect().width);
      });
    }
    if (cell.matches("td.c-stato")) { cell.style.whiteSpace = "nowrap"; } // its words on one line, not as they wrap now
    var walk = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT);
    for (var n = walk.nextNode(); n; n = walk.nextNode()) {
      if (n.nodeType === 3) {
        if (n.textContent.trim() && !n.parentElement.closest(".sr")) { // the words for a screen reader are not on show
          var range = document.createRange();
          range.selectNodeContents(n);
          add(range.getBoundingClientRect());
        }
      } else if (n.matches("svg, input") || (n.matches(".arrow") && getComputedStyle(n).position !== "absolute")) {
        add(n.getBoundingClientRect());
      }
    }
    cell.style.whiteSpace = wrap;
    return lo === Infinity ? 0 : Math.max(hi - lo, 2 * half) + 32;
  }
  function fitColumn(key) {
    var cells = [document.querySelector(".dlheadtable th.c-" + key)];
    var box = scroller.getBoundingClientRect();
    rows.querySelectorAll("tr[data-h] > .c-" + key).forEach(function (td) {
      var rect = td.getBoundingClientRect();
      if (rect.bottom > box.top && rect.top < box.bottom) { cells.push(td); }
    });
    var w = 0;
    cells.forEach(function (c) { if (c) { w = Math.max(w, needed(c)); } });
    curW = moveEdge(key, Math.ceil(w), curW);
    paint();
    keepWidths();
    applyCols();
    layout();
  }
  function initColumns() {
    var headwrap = document.getElementById("dl-headwrap");
    if (!headwrap) { return; }
    loadCols();
    applyCols();
    headwrap.addEventListener("pointerdown", function (e) {
      var g = e.target.closest(".colgrip");
      if (!g || !wide() || e.button !== 0) { return; }
      e.preventDefault();
      var key = g.dataset.col, start = e.clientX, from = curW;
      g.classList.add("drag");
      g.setPointerCapture(e.pointerId);
      function move(ev) {
        curW = moveEdge(key, from[key] + ev.clientX - start, from);
        paint();
      }
      function up() {
        g.classList.remove("drag");
        g.removeEventListener("pointermove", move);
        g.removeEventListener("pointerup", up);
        g.removeEventListener("pointercancel", up);
        keepWidths();
        applyCols();
        layout();
      }
      g.addEventListener("pointermove", move);
      g.addEventListener("pointerup", up);
      g.addEventListener("pointercancel", up);
    });
    headwrap.addEventListener("dblclick", function (e) {
      var g = e.target.closest(".colgrip");
      if (g && wide()) { e.preventDefault(); fitColumn(g.dataset.col); }
    });
    var reset = document.getElementById("dl-cols-reset");
    if (reset) {
      reset.addEventListener("click", function () {
        share = {};
        saveCols();
        applyCols();
        layout();
      });
    }
    // the width of the list changes with the window and with the scroll bar
    // (the rows come); the compact view too, from the stylesheet
    var seen = scroller.clientWidth;
    if (window.ResizeObserver) {
      new ResizeObserver(function () {
        if (scroller.clientWidth !== seen) { seen = scroller.clientWidth; applyCols(); }
      }).observe(scroller);
    }
    window.addEventListener("resize", function () { seen = scroller.clientWidth; applyCols(); });
  }

  function initResize() {
    var grip = document.getElementById("dl-resize");
    panelPart = storedPanel();
    if (!grip) { return; }
    var dragging = false;
    grip.addEventListener("pointerdown", function (e) {
      if (!wide()) { return; }
      dragging = true;
      grip.classList.add("drag");
      grip.setPointerCapture(e.pointerId);
      e.preventDefault();
    });
    grip.addEventListener("pointermove", function (e) {
      if (!dragging) { return; }
      var h = window.innerHeight - e.clientY - statusHeight() - GAP;
      var most = room() * (1 - LIST_KEEPS);
      panelPart = Math.max(0.02, Math.min(h, most)) / window.innerHeight;
      layout();
    });
    function stop() {
      if (!dragging) { return; }
      dragging = false;
      grip.classList.remove("drag");
      storePanel();
    }
    grip.addEventListener("pointerup", stop);
    grip.addEventListener("pointercancel", stop);
    grip.addEventListener("keydown", function (e) {
      var by = e.key === "ArrowUp" ? 24 : e.key === "ArrowDown" ? -24 : 0;
      if (!by) { return; }
      e.preventDefault();
      var h = detail.classList.contains("collapsed") ? (by > 0 ? COLLAPSE_AT : 0) : detail.offsetHeight + by;
      panelPart = Math.max(0.02, Math.min(h, room() * (1 - LIST_KEEPS))) / window.innerHeight;
      layout();
      storePanel();
    });
    window.addEventListener("resize", layout);
  }

  function refreshDetail() {
    clearTimeout(detailTimer);
    var h = openHash;
    if (!h) { return; }
    if (document.hidden) { return; }
    withTimeout("download/t/" + h + "?scheda=" + encodeURIComponent(openTab), { headers: { "HX-Request": "true" } }).then(function (r) {
      if (r.status === 404) {
        return r.text().then(function () { if (openHash === h) { closeDetail(); } if (app.dataset.page === "detail" && !document.getElementById("conferma")) { location.href = "download"; } }); // not under the window that says how the removal went
      }
      if (!r.ok) { throw new Error("status " + r.status); }
      return r.text().then(function (html) {
        if (openHash !== h) { return; }
        linkDown(false);
        var keep = [];
        inner.querySelectorAll("[data-scroll], .tablewrap").forEach(function (el, i) { keep[i] = el.scrollTop; });
        var focused = document.activeElement && inner.contains(document.activeElement) ? document.activeElement.getAttribute("data-tab") || document.activeElement.getAttribute("data-run") : null;
        inner.innerHTML = html;
        fitPeers();
        inner.querySelectorAll("[data-scroll], .tablewrap").forEach(function (el, i) { if (keep[i]) { el.scrollTop = keep[i]; } });
        if (focused) {
          var again = inner.querySelector('[data-tab="' + focused + '"], [data-run="' + focused + '"]');
          if (again) { again.focus(); }
        }
      });
    }).catch(function () {
      linkDown(true);
    }).then(function () {
      if (openHash === h) { detailTimer = setTimeout(refreshDetail, DETAIL_EVERY); }
    });
  }

  function initList() {
    rows = document.getElementById("dl-rows");
    blank = document.getElementById("dl-blank");
    scroller = document.getElementById("dl-scroll");
    readParams();

    app.addEventListener("click", function (e) {
      var t = e.target;
      var chip = t.closest("[data-filter]");
      if (chip) {
        e.preventDefault();
        params.filtro = chip.dataset.filter === "tutti" ? "" : chip.dataset.filter;
        keepURL();
        poll();
        return;
      }
      var sortLink = t.closest("[data-sort]");
      if (sortLink) {
        e.preventDefault();
        var q = new URL(sortLink.href).searchParams;
        params.ordina = q.get("ordina");
        params.verso = q.get("verso");
        keepURL();
        poll();
        return;
      }
      if (t.closest("[data-unselect]")) { selected.clear(); markSelection(); return; }
      var bar = t.closest("#dl-actions [data-act]");
      if (bar) { runBar(bar.dataset.act); return; }
      var one = t.closest("[data-run]");
      if (one) {
        var holder = one.closest("[data-h]");
        if (holder) { act(one.dataset.run, [holder.dataset.h]); }
        return;
      }
      var tab = t.closest(".dltabs [data-tab]");
      if (tab && detail.contains(tab)) {
        e.preventDefault();
        openTab = tab.dataset.tab;
        refreshDetail();
        return;
      }
      if (t.closest("[data-close]")) { closeDetail(); return; }

      var tr = t.closest("#dl-rows tr[data-h]");
      if (!tr) { return; }
      var h = tr.dataset.h;
      if (t.closest(".c-sel")) { return; } // the box: see change
      var link = t.closest(".dlname");
      if (!wide()) {
        // a phone: a tap opens the page of the torrent; the box or a long
        // press selects (the click that ends a long press does nothing)
        e.preventDefault();
        // with a selection open, a tap adds the card to it or takes it out (as in Gmail)
        if (longPressed) { longPressed = false; return; }
        if (selected.size > 0) {
          if (selected.has(h)) { selected.delete(h); } else { selected.add(h); }
          anchor = h;
          markSelection();
          return;
        }
        location.href = "download/t/" + h;
        return;
      }
      if (link) { e.preventDefault(); }
      if (e.shiftKey && anchor) {
        selectRange(h);
      } else if (e.ctrlKey || e.metaKey) {
        if (selected.has(h)) { selected.delete(h); } else { selected.add(h); }
        anchor = h;
      } else {
        selected.clear();
        selected.add(h);
        anchor = h;
        openDetail(h);
      }
      markSelection();
    });

    // A long press on a card (a phone) selects it, or takes it out of the
    // selection; moving the finger (a scroll) is not a press.
    var press = null, longPressed = false, LONG = 500;
    function endPress() {
      if (press) { clearTimeout(press.t); press = null; }
    }
    rows.addEventListener("pointerdown", function (e) {
      longPressed = false;
      endPress();
      if (e.pointerType === "mouse" || wide()) { return; }
      var tr = e.target.closest("tr[data-h]");
      if (!tr || e.target.closest(".c-sel")) { return; }
      press = { x: e.clientX, y: e.clientY, t: setTimeout(function () {
        press = null;
        longPressed = true;
        var h = tr.dataset.h;
        if (selected.has(h)) { selected.delete(h); } else { selected.add(h); }
        anchor = h;
        markSelection();
        if (navigator.vibrate) { navigator.vibrate(10); }
      }, LONG) };
    });
    rows.addEventListener("pointermove", function (e) {
      if (press && Math.abs(e.clientX - press.x) + Math.abs(e.clientY - press.y) > 10) { endPress(); }
    });
    rows.addEventListener("pointerup", endPress);
    rows.addEventListener("pointercancel", endPress);
    rows.addEventListener("contextmenu", function (e) {
      if (!wide() && e.target.closest("tr[data-h]")) { e.preventDefault(); }
    });

    app.addEventListener("change", function (e) {
      var t = e.target;
      if (t.id === "dl-all") {
        if (t.checked) { visibleHashes().forEach(function (h) { selected.add(h); }); } else { selected.clear(); }
        markSelection();
        return;
      }
      var tr = t.closest && t.closest("#dl-rows tr[data-h]");
      if (tr && t.closest(".c-sel")) {
        var h = tr.dataset.h;
        if (t.checked) { selected.add(h); } else { selected.delete(h); }
        anchor = h;
        markSelection();
      }
    });

    var search = document.getElementById("dl-q");
    var typing = null;
    if (search) {
      search.addEventListener("input", function () {
        clearTimeout(typing);
        typing = setTimeout(function () {
          params.q = search.value.trim();
          keepURL();
          poll();
        }, 250);
      });
      search.form.addEventListener("submit", function (e) {
        e.preventDefault();
        params.q = search.value.trim();
        keepURL();
        poll();
      });
    }

    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && openHash) { closeDetail(); }
    });

    // the head of the table is out of the part that scrolls: it follows it sideways
    var headwrap = document.getElementById("dl-headwrap");
    if (headwrap) {
      scroller.addEventListener("scroll", function () { headwrap.scrollLeft = scroller.scrollLeft; }, { passive: true });
    }
    // a lamp of the status bar: its explanation on a tap, closed by a tap elsewhere
    document.addEventListener("click", function (e) {
      var lamp = e.target.closest && e.target.closest(".lamp");
      document.querySelectorAll(".lamp.open").forEach(function (l) { if (l !== lamp) { l.classList.remove("open"); } });
      if (lamp) { lamp.classList.toggle("open"); }
    });

    initPhoneBar();
    actionBar();
    initColumns();
    initResize();
    layout();
    // From «Dettagli» of a request (R19): with one torrent its detail opens
    // as after a click on it, the page brought to it.
    if (app.dataset.request) { openOnly(); }
    schedule(Number(app.dataset.next) || 5000);
  }

  // openOnly opens the detail of the one torrent of the list: in the panel
  // under the list on a wide screen, its page on a phone (in place of the
  // list, so that «back» goes where «Dettagli» was pressed).
  function openOnly() {
    var trs = rows.querySelectorAll("tr[data-h]");
    if (trs.length !== 1) { return; }
    var h = trs[0].dataset.h;
    if (!wide()) { location.replace("download/t/" + h); return; }
    selected.clear();
    selected.add(h);
    anchor = h;
    markSelection();
    openDetail(h);
    trs[0].scrollIntoView({ block: "nearest" });
  }

  function initDetailPage() {
    var panel = inner.querySelector(".dlpanel");
    if (!panel) { return; }
    openHash = panel.dataset.h;
    openTab = panel.dataset.tab || "generale";
    fitPeers();
    window.addEventListener("resize", fitPeers);
    app.addEventListener("click", function (e) {
      var t = e.target;
      var one = t.closest("[data-run]");
      if (one) { act(one.dataset.run, [openHash]); return; }
      var tab = t.closest(".dltabs [data-tab]");
      if (tab) {
        e.preventDefault();
        openTab = tab.dataset.tab;
        history.replaceState(null, "", "download/t/" + openHash + "?scheda=" + openTab);
        refreshDetail();
        return;
      }
      if (t.closest("[data-close]")) { location.href = "download"; }
    });
    detailTimer = setTimeout(refreshDetail, DETAIL_EVERY);
  }

  document.addEventListener("DOMContentLoaded", function () {
    app = document.getElementById("dl-app");
    if (!app) { return; }
    detail = document.getElementById("dl-detail");
    inner = document.getElementById("dl-detail-in");
    if (app.dataset.page === "detail") {
      initDetailPage();
    } else {
      initList();
    }
    document.addEventListener("visibilitychange", function () {
      if (document.hidden) { return; }
      if (app.dataset.page !== "detail") { poll(); }
      if (openHash) { refreshDetail(); }
    });
  });
})();
