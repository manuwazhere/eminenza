// The window where a film is watched (internal/player/web). A button with
// data-guarda="reference" opens it; with data-subito it goes on from where it
// was left without asking. When where somebody is has been written it says
// player:left, and the pages ask again for what depends on it. What the browser can play is asked to the
// browser, with the exact codecs of the film: many play a film without its
// sound, or without its picture, and say nothing.
(function () {
  "use strict";

  var SIGN = 15000;      // how often the page says where it is
  var JUMP_WAIT = 12000; // an error this soon after a jump is of the jump
  var STEP_BACK = 7;     // seconds: a little more than a piece
  var TRIES = 6;
  var NOTICE = 6000;     // how long the notices stay over the picture
  var STUCK = 4000;      // still for so long after a jump, with the film there: the decoder does not take the point
  var STUCK_ANYWAY = 9000; // the same, when the browser does not say what it has
  var ENOUGH = 10;       // seconds watched before the point is written (enough, in position.go)
  var IDLE = 180000;     // stopped for so long on a phone, the window closes: many keep the screen on
  var WAIT = 8;          // seconds before the next episode begins on its own
  var ALONE = 3;         // so many begun on their own without a touch, then it asks

  var ref = "", info = null, view = null;
  var told = [], noticeTimer = 0, warning = ""; // the notices said since the window opened; what stays under the video
  var searching = false; // the window looks for a point to go on from
  var watched = 0, lastTime = 0, lastJump = 0, jumping = false, target = 0, tries = 0, lastMove = 0, watcher = 0, timer = 0, round = 0;
  var chosen = {};       // the sound and the subtitles taken by hand, for the next episode too
  var alone = 0, countdown = 0; // episodes begun on their own, and the count before the next

  function el(id) { return document.getElementById(id); }
  function video() { return el("player-video"); }

  function post(path, fields) {
    return fetch("player/" + path, { method: "POST", body: new URLSearchParams(fields) }).then(function (r) {
      return r.json().then(function (a) {
        if (!r.ok) { throw new Error(a.text); }
        return a;
      });
    }, function () { throw new Error("Eminenza non risponde."); });
  }

  // The device remembers how it jumps in the films with an open GOP: "si",
  // "pezzi" (not in the file as it is), "no".
  function jumps(value) {
    var key = "player-salti-" + info.jumps;
    try {
      if (value) { localStorage.setItem(key, value); }
      return localStorage.getItem(key) || "";
    } catch (err) { return ""; }
  }

  function clock(s) {
    s = Math.floor(s);
    var h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60;
    function two(n) { return (n < 10 ? "0" : "") + n; }
    return (h ? h + ":" + two(m) : m) + ":" + two(s % 60);
  }

  // cover hides the video behind a sentence and some buttons: [words, action].
  // At the end of a film the last picture is seen behind it.
  function cover(text, buttons, less, ended) {
    clearInterval(countdown);
    drop();
    el("player-text").textContent = text;
    el("player-less").textContent = less || "";
    el("player-cover").classList.toggle("ended", !!ended);
    var box = el("player-buttons");
    rest();
    box.textContent = "";
    over(!!ended);
    (buttons || []).forEach(function (b, i) {
      var button = document.createElement("button");
      button.type = "button";
      button.className = i === 0 ? "btn primary" : "btn";
      button.textContent = b[0];
      button.addEventListener("click", b[1]);
      box.appendChild(button);
    });
    el("player-cover").hidden = false;
    moved();
    busy();
    if (buttons && buttons.length) { box.firstChild.focus(); }
  }
  // rest puts the keys on the box of the video when what had them is of the
  // cover, which changes or goes away, or is out of the window. Never on a
  // button: a space would press it (on the whole screen «Chiudi», unseen).
  function rest() {
    var has = document.activeElement;
    if (!el("player").contains(has) || has === el("player") || el("player-cover").contains(has)) { box().focus({ preventScroll: true }); }
  }
  // notices says some things over the picture, each once while the window is
  // open: not again after a jump, nor when the film begins again on its own.
  function notices(list) {
    list = (list || []).filter(function (t) { return told.indexOf(t) < 0; });
    if (!list.length) { return; }
    told = told.concat(list);
    hush();
    var box = el("player-notices");
    list.forEach(function (t) {
      var p = document.createElement("p");
      p.textContent = t;
      box.appendChild(p);
    });
    noticeTimer = setTimeout(function () {
      box.classList.add("gone");
      noticeTimer = setTimeout(hush, 600); // after the fade
    }, NOTICE);
  }
  function hush() {
    clearTimeout(noticeTimer);
    el("player-notices").textContent = "";
    el("player-notices").classList.remove("gone");
  }

  // warn says under the video what is wrong.
  function warn(text) { warning = text; el("player-note").textContent = text; }

  // over takes the commands away from a film that is finished, but for the way
  // out: from its very end, before the cover is there, until something plays or
  // who watches wants to stay.
  function over(yes) { box().classList.toggle("over", yes); }
  function uncover() { clearInterval(countdown); rest(); over(false); el("player-cover").hidden = true; moved(); paint(); busy(); }

  function fill(select, list, pick, none) {
    select.textContent = "";
    if (none) { select.add(new Option(none, "")); }
    list.forEach(function (c) {
      var o = new Option(c.label, c.id);
      o.disabled = !!c.disabled;
      select.add(o);
    });
    select.value = pick;
    select.disabled = select.options.length < 2;
    rows(select);
  }

  // rows are the choices of a menu again, in the panel over the video:
  // the list of a <select> is drawn by the browser, and Safari puts its own far
  // from the button on a second screen.
  function rows(select) {
    var box = el(select.id + "-rows");
    box.textContent = "";
    Array.prototype.forEach.call(select.options, function (o) {
      var row = document.createElement("button");
      row.type = "button";
      row.className = "playerrow";
      row.textContent = o.textContent;
      row.disabled = o.disabled;
      row.addEventListener("click", function () {
        if (select.value === o.value) { return; }
        select.value = o.value;
        select.dispatchEvent(new Event("change"));
      });
      box.appendChild(row);
    });
    marks(select);
  }
  function marks(select) {
    Array.prototype.forEach.call(el(select.id + "-rows").children, function (row, i) {
      row.setAttribute("aria-pressed", i === select.selectedIndex ? "true" : "false");
    });
  }
  // about opens and closes the «Informazioni sul video». They stay when the
  // strip goes away and when another episode comes, and are read again every
  // second only while they are open.
  var aboutTimer = 0, aboutSaid = [];
  function about(show) {
    clearInterval(aboutTimer);
    el("player-info").hidden = !show;
    el("player-about").setAttribute("aria-expanded", show ? "true" : "false");
    aboutSaid = [];
    el("player-info-groups").textContent = "";
    if (show) { tell(); aboutTimer = setInterval(tell, 1000); }
  }
  function detail(list, id) { return ((list || []).filter(function (c) { return c.id === id; })[0] || {}).detail; }
  // tell writes again only the groups that have changed: a name being selected
  // to be copied stays selected.
  function tell() {
    if (el("player-info").hidden) { return; }
    var groups = [];
    if (info) {
      groups = (info.info || []).concat([{ title: "Audio e sottotitoli", rows: [
        { name: "Audio", text: detail(info.audio, el("player-audio").value) },
        { name: "Sottotitoli", text: detail(info.subtitles, el("player-subs").value) || ((info.subtitles || []).length ? "nessuno" : "non ce ne sono") }
      ] }]);
      if (view) { groups.push({ title: "Adesso", rows: now() }); }
    }
    var box = el("player-info-groups");
    groups.forEach(function (g, i) {
      var said = JSON.stringify(g);
      if (aboutSaid[i] === said) { return; }
      aboutSaid[i] = said;
      var part = document.createElement("section"), h = document.createElement("h4"), dl = document.createElement("dl");
      h.textContent = g.title;
      part.append(h, dl);
      g.rows.forEach(function (r) {
        if (!r.text) { return; }
        var dt = document.createElement("dt"), dd = document.createElement("dd");
        dt.textContent = r.name; dd.textContent = r.text;
        dl.append(dt, dd);
      });
      if (box.children[i]) { box.replaceChild(part, box.children[i]); } else { box.appendChild(part); }
    });
    while (box.children.length > groups.length) { box.lastChild.remove(); }
    aboutSaid.length = groups.length;
  }
  function now() {
    var v = video(), ahead = 0, rows = [{ name: "Riproduzione", text: view.how }];
    for (var i = 0; i < v.buffered.length; i++) {
      if (v.buffered.start(i) <= v.currentTime + 0.5) { ahead = Math.max(ahead, v.buffered.end(i) - v.currentTime); }
    }
    ahead = Math.floor(ahead);
    rows.push({ name: "Già scaricati", text: ahead + (ahead === 1 ? " secondo avanti" : " secondi avanti") });
    var q = v.getVideoPlaybackQuality && v.getVideoPlaybackQuality();
    if (q && q.totalVideoFrames) { rows.push({ name: "Fotogrammi persi", text: many(q.droppedVideoFrames) + " su " + many(q.totalVideoFrames) }); }
    return rows;
  }
  function many(n) { return String(n).replace(/\B(?=(\d{3})+$)/g, "\u00a0"); }

  function panel(show) {
    el("player-panel").hidden = !show;
    el("player-tracks").setAttribute("aria-expanded", show ? "true" : "false");
    moved();
  }

  // same finds in an episode the track taken by hand in the one before: the
  // same line, or the same language, forced or not; "" when there is none.
  function same(list, want) {
    var good = (list || []).filter(function (c) { return !c.disabled && c.language === want.language && (c.kind === "forced") === (want.kind === "forced"); });
    return (good.filter(function (c) { return c.label === want.label; })[0] || good.filter(function (c) { return c.kind !== "comment"; })[0] || {}).id || "";
  }
  function byHand(list, id) { return (list || []).filter(function (c) { return c.id === id; })[0] || { none: true }; }

  // The whole screen is of the box around the video: the browsers refuse it to
  // the dialog, and with the video alone the sentences would not be seen. It
  // has to be asked inside the click, before anything else. Refused, or not
  // there (iPhone): the film stays in the window.
  function wholeElement() { return document.fullscreenElement || document.webkitFullscreenElement || null; }
  function box() { return el("player-video").parentNode; }
  function whole() {
    var b = box(), ask = b.requestFullscreen || b.webkitRequestFullscreen;
    if (!ask || wholeElement() === b) { return; }
    try {
      var p = ask.call(b);
      if (p && p.catch) { p.catch(function () {}); }
    } catch (err) { /* in the window */ }
  }
  function leaveWhole() {
    var leaveIt = document.exitFullscreen || document.webkitExitFullscreen;
    if (!leaveIt || !wholeElement()) { return; }
    var p = leaveIt.call(document);
    if (p && p.catch) { p.catch(function () {}); }
  }
  // turn puts a phone on its side for a film wider than high, while it has the
  // whole screen. Elsewhere it is refused, and nothing changes.
  function turn() {
    var v = video(), o = window.screen && screen.orientation;
    if (!o) { return; }
    try {
      if (wholeElement() !== box()) { if (o.unlock) { o.unlock(); } return; }
      if (!o.lock || !(v.videoWidth > v.videoHeight)) { return; }
      var p = o.lock("landscape");
      if (p && p.catch) { p.catch(function () {}); }
    } catch (err) { /* as it is */ }
  }
  // Every way out of the whole screen (Esc, «indietro»: the browser may keep the
  // key for itself, and then the page sees only this) closes the film, also
  // after the video had taken the whole screen over the box (the menu of Safari on
  // the video). Not when it goes in a little window of its own: with our button it
  // is known before (littleAt), from the browser or the system it may be told
  // after, hence the wait, with the window hidden and the film silent. In doubt the film
  // stays, in the window, which is also where it is when the whole screen is
  // refused or not there (iPhone).
  var overBox = false, inWhole = false, closing = false, stillTimer = 0, outTimer = 0, littleAt = -1e9, escAt = -1e9, loud = false;
  // away hides the window while it is not known whether it stays.
  function away(yes) {
    var dlg = el("player"), v = video();
    clearTimeout(outTimer);
    if (yes === dlg.classList.contains("away")) { return; }
    dlg.classList.toggle("away", yes);
    if (yes) { loud = !v.muted; v.muted = true; } else if (loud) { v.muted = false; }
  }
  // decide is the end of the wait.
  function decide() {
    if (!el("player").classList.contains("away")) { return; }
    if (!wholeElement() && !little() && document.visibilityState !== "hidden") { el("player").close(); } else { away(false); }
  }
  function little() {
    var v = video();
    return document.pictureInPictureElement === v || v.webkitPresentationMode === "picture-in-picture" || performance.now() - littleAt < 3000;
  }
  function wholeChanged() {
    var now = wholeElement(), b = box(), shown = el("player").open;
    if (now === video()) { overBox = inWhole = true; lines(); return; }
    if (now === b && (overBox || !shown)) { overBox = false; leaveWhole(); return; } // one way out, not two; or closed meanwhile
    var out = inWhole && now !== b && shown && !closing;
    overBox = closing = false;
    inWhole = now === b;
    if (inWhole) { away(false); arm(false); }
    if (out) { away(true); }
    b.classList.toggle("whole", inWhole);
    if (!inWhole) { panel(false); }
    turn(); lines();
    moved();
    if (!out) { return; }
    if (performance.now() - escAt < 1000) { el("player").close(); return; }
    if (little()) { decide(); return; }
    outTimer = setTimeout(decide, video().webkitSetPresentationMode ? 1000 : 400);
  }
  // moved shows the two rows for some seconds: for as long as it lasts with a
  // sentence, the panel, the film stopped or the bar held.
  function moved() {
    var b = box();
    clearTimeout(stillTimer);
    b.classList.remove("still");
    if (el("player-cover").hidden && el("player-panel").hidden && !video().paused && drag === null) {
      stillTimer = setTimeout(function () { b.classList.add("still"); lift(); }, 3000);
    }
    lift(); count();
  }
  // idle closes a film left stopped on a phone, the way the button does: every
  // touch begins the count again. Not while the film is in the little
  // window or on another screen, the bar is held, or a jump waits for its
  // piece: then it counts from the start. With a sentence over the film, never.
  var idleTimer = 0;
  function count() {
    clearTimeout(idleTimer);
    if (finger && view && video().paused) { idleTimer = setTimeout(idle, IDLE); }
  }
  function idle() {
    var v = video();
    if (!finger || !view || view.over || !v.paused || v.ended || v.error || !el("player-cover").hidden) { return; }
    if (apart() || casting || drag !== null || goal !== null || v.seeking) { moved(); return; }
    el("player").close();
  }
  // fit puts the rows in the black above and below the film where there is
  // enough of it: again when the film, the window or its side change.
  // Two lines of title want 2.6rem: in a lower row there is only the episode.
  var BAND = 36, ROW = 52, LINES = 2.6;
  function fit() {
    var b = box(), v = video(), w = b.clientWidth, h = b.clientHeight, band = 0;
    if (!w || !h) { return; }
    if (v.videoWidth && v.videoHeight) { band = Math.floor((h - Math.min(h, w * v.videoHeight / v.videoWidth)) / 2); }
    b.classList.toggle("bands", band >= BAND);
    var row = band >= BAND ? Math.min(band, ROW) : ROW;
    b.style.setProperty("--row", row + "px");
    b.classList.toggle("low", row < LINES * parseFloat(getComputedStyle(document.documentElement).fontSize));
    b.style.setProperty("--cue", Math.min(w, h) * 0.05 * size / 100 + "px"); // 5%, as the browsers
    lift();
  }

  // The commands of the film. length is how long it is: the browser may not
  // know it yet, or say it of the pieces it has.
  function length() {
    var d = video().duration;
    return isFinite(d) && d || info && info.duration || 0;
  }
  // free is when a command of the film may act: not under a cover or at the end, nor while the window is hidden.
  function free() { return !!view && el("player-cover").hidden && !box().classList.contains("over") && !el("player").classList.contains("away"); }
  function toggle() {
    if (!free()) { return; }
    var v = video();
    if (!v.paused) { v.pause(); return; }
    var p = v.play();
    if (p) { p.catch(function () { /* as with the first play */ }); }
  }
  function go(at) {
    if (!free() || !video().readyState) { return; }
    forget(); // the seconds asked for just before are no more of use
    video().currentTime = Math.min(Math.max(at, 0), length() || Infinity);
    paint();
  }
  // skip goes some seconds away. Where the film is already there it goes at once;
  // elsewhere every jump would begin the film again on the server, so some
  // touches one after the other are one jump, at the end. And it begins when no
  // piece is going into the browser: Chromium stops for good at a jump out of
  // what it has that comes in the middle of one («Loaded ranges conflict with
  // media time»).
  var goal = null, goalTimer = 0;
  function forget() { clearTimeout(goalTimer); goal = null; }
  var TOUCHES = 350, CALM = 150, CALM_MOST = 1500; // ms: for one more touch; without a change; at the most
  function calm(from, had, since) {
    var v = video(), now = performance.now(), has = "";
    for (var i = 0; i < v.buffered.length; i++) { has += v.buffered.start(i) + "-" + v.buffered.end(i) + " "; }
    if (goal === null || !free()) { goal = null; return; }
    if (v.error || !v.readyState) { goalTimer = setTimeout(calm, 100, now, has, now); return; } // reopen is at work: the jump comes after it
    if (v.seeking || has !== had) { since = now; }
    if (now - from < TOUCHES || now - since < CALM && now - from < CALM_MOST) { goalTimer = setTimeout(calm, 25, from, has, since); return; }
    var at = goal; goal = null; go(at);
  }
  function skip(by) {
    if (!free() || !video().readyState && !video().error && !reopened) { return; }
    var v = video(), to = Math.min(Math.max((goal === null ? v.currentTime : goal) + by, 0), length() || Infinity);
    clearTimeout(goalTimer);
    for (var i = 0; i < v.buffered.length && !v.error; i++) { // after an error reopen takes it there
      if (v.buffered.start(i) <= to && v.buffered.end(i) > to) { goal = null; go(to); return; }
    }
    goal = to;
    calm(performance.now(), "", 0);
    paint();
  }

  // paint writes where the film is, in the row below. The bar held by somebody
  // follows the hand: the film goes there when it is let go.
  var drag = null, dragOf = null;
  function paint() {
    var v = video(), d = length(), at = v.currentTime || 0, shows = drag !== null ? drag : goal !== null ? goal : at, had = 0;
    for (var i = 0; i < v.buffered.length; i++) {
      if (v.buffered.start(i) <= at + 0.5 && v.buffered.end(i) >= at) { had = v.buffered.end(i); }
    }
    function part(t) { return (d ? Math.min(Math.max(t / d, 0), 1) * 100 : 0) + "%"; }
    var line = el("player-line"), says = clock(shows) + " di " + clock(d);
    line.querySelector(".playerdone").style.width = line.querySelector(".playerknob").style.left = part(shows);
    line.querySelector(".playerhad").style.width = part(had);
    el("player-time").textContent = clock(at);
    el("player-length").textContent = clock(d);
    if (line.getAttribute("aria-valuetext") !== says) {
      line.setAttribute("aria-valuemax", Math.floor(d));
      line.setAttribute("aria-valuenow", Math.floor(shows));
      line.setAttribute("aria-valuetext", says);
    }
    var stopped = v.paused, play = el("player-play"), word = stopped ? "Riprendi" : "Pausa";
    box().classList.toggle("stopped", stopped);
    if (play.title !== word) { play.title = word; play.setAttribute("aria-label", word); el("player-mid-play").setAttribute("aria-label", word); }
  }
  // under is the moment of the film under the pointer; point says it above the bar.
  function under(e) {
    var r = el("player-line").getBoundingClientRect();
    return Math.min(Math.max((e.clientX - r.left) / r.width, 0), 1) * length();
  }
  function point(at) {
    var p = el("player-point"), d = length(), line = el("player-line");
    p.hidden = at === null || !d;
    if (p.hidden) { return; }
    p.textContent = clock(at);
    var half = p.offsetWidth / 2, x = at / d * line.clientWidth;
    p.style.left = Math.min(Math.max(x, half), line.clientWidth - half) + "px";
  }
  function drop() { if (drag !== null) { drag = dragOf = null; point(null); paint(); moved(); } }
  function bar() {
    var line = el("player-line");
    line.addEventListener("pointerdown", function (e) {
      if (e.button || !free() || !length()) { return; }
      drag = under(e); dragOf = view;
      try { line.setPointerCapture(e.pointerId); } catch (err) { /* it follows as far as the row */ }
      point(drag); paint(); moved();
    });
    line.addEventListener("pointermove", function (e) {
      if (drag !== null) { drag = under(e); point(drag); paint(); } else if (e.pointerType !== "touch" && view) { point(under(e)); }
    });
    line.addEventListener("pointerup", function (e) {
      if (drag === null) { return; }
      var at = under(e), mine = dragOf === view;
      drop();
      if (mine) { go(at); }
      if (e.pointerType !== "touch") { point(at); }
    });
    ["pointercancel", "lostpointercapture"].forEach(function (k) { line.addEventListener(k, drop); });
    line.addEventListener("pointerleave", function () { if (drag === null) { point(null); } });
  }

  // busy is the sign that the film waits for its data: a little after, or it
  // would flash at every jump.
  var busyTimer = 0;
  function waits() {
    var v = video();
    return free() && !v.error && !v.ended && (v.seeking || !v.paused && v.readyState < 3);
  }
  function busy() {
    var sign = el("player-wait");
    function said(on) { sign.hidden = !on; box().classList.toggle("waiting", on); }
    if (!waits()) { clearTimeout(busyTimer); busyTimer = 0; said(false); return; }
    if (!busyTimer) { busyTimer = setTimeout(function () { said(waits()); }, 400); }
  }

  // The film itself: with the mouse a click stops it and goes on; with a finger
  // a tap shows the commands or puts them away, and never stops it, two taps
  // near each other on one side are 10 seconds. hid is how the rows were before
  // the finger came down, for moved shows them then.
  var how = "mouse", hid = false, shut = false, tapAt = -1e9, tapX = 0, tapTimer = 0;
  var TAP = 300, NEAR = 80;
  function tap(e) {
    var b = box(), r = b.getBoundingClientRect(), x = e.clientX - r.left, now = performance.now();
    var twice = now - tapAt < TAP && Math.abs(e.clientX - tapX) < NEAR;
    clearTimeout(tapTimer);
    tapAt = now; tapX = e.clientX;
    if (twice && (x < r.width * 0.4 || x > r.width * 0.6)) { skip(x < r.width / 2 ? -SKIP : SKIP); moved(); return; }
    if (hid) { moved(); return; }
    tapTimer = setTimeout(function () { // after the time of a second tap: the rows do not go and come
      clearTimeout(stillTimer);
      if (el("player-cover").hidden && el("player-panel").hidden) { b.classList.add("still"); lift(); }
    }, TAP);
  }
  function film() {
    var v = video();
    v.addEventListener("click", function (e) {
      if (armed) { shut = false; arm(false); whole(); moved(); return; } // back from the little window: this click is for the whole screen, and nothing else
      if (shut) { shut = false; return; } // it has put the panel away
      if (how === "mouse") { toggle(); } else { tap(e); }
    });
    ["pointerdown", "pointermove"].forEach(function (k) {
      box().addEventListener(k, function (e) {
        if (k === "pointerdown") { how = e.pointerType || "mouse"; hid = box().classList.contains("still"); }
        if (e.target !== v || e.pointerType === "mouse") { moved(); }
      });
    });
    box().addEventListener("keydown", moved);
  }

  // The volume stays on this device. On a phone there is none, it has its own
  // keys (player.css), and what was kept is not used: nobody could change it.
  function sound(keep) {
    var v = video(), kept = null, key = "player-volume";
    try {
      if (keep) { localStorage.setItem(key, JSON.stringify({ volume: v.volume, muted: v.muted })); }
      else { kept = JSON.parse(localStorage.getItem(key) || "null"); }
    } catch (err) { /* as it is */ }
    if (kept && kept.volume >= 0 && kept.volume <= 1) { v.volume = kept.volume; v.muted = !!kept.muted; }
  }
  function heard() {
    var v = video(), none = v.muted || !v.volume;
    if (el("player").classList.contains("away")) { return; }
    box().classList.toggle("silent", none);
    el("player-mute").setAttribute("aria-pressed", none ? "true" : "false");
    el("player-loud").value = v.muted ? 0 : Math.round(v.volume * 100);
  }
  function volume() {
    var v = video(), loud = el("player-loud"), t = document.createElement("video");
    el("player-volume").hidden = false;
    t.volume = 0.5;
    loud.hidden = t.volume !== 0.5; // iPhone and iPad: the page cannot
    if (!finger) { sound(); }
    heard();
    v.addEventListener("volumechange", heard);
    el("player-mute").addEventListener("click", function () {
      if (v.muted || !v.volume) { v.muted = false; if (!v.volume) { v.volume = 0.5; } } else { v.muted = true; }
      sound(true);
    });
    loud.addEventListener("input", function () { v.volume = loud.value / 100; v.muted = false; moved(); sound(true); });
    loud.addEventListener("change", function () { if (!tabbing) { box().focus({ preventScroll: true }); } }); // the arrows are of the film again
  }

  // rate is how fast the film goes, until the window is closed: the default one
  // too, for a browser goes back to that with every new address.
  var RATES = [0.75, 1, 1.25, 1.5, 2], SIZES = [50, 75, 100, 125, 150], size = 100;
  function rate(r) {
    var v = video();
    v.defaultPlaybackRate = v.playbackRate = r;
    tune("rate", RATES, r, String(r).replace(".", ",") + "×");
  }
  // tune writes a choice made with − and +, off at its ends.
  function tune(of, all, is, says) {
    el("player-" + of).textContent = says;
    el("player-" + of + "-less").disabled = is === all[0];
    el("player-" + of + "-more").disabled = is === all[all.length - 1];
  }
  // sized is how large the subtitles are, kept on this device as the volume is.
  function sized(to) {
    var key = "player-sottotitoli";
    try {
      if (to) { localStorage.setItem(key, to); } else { to = +localStorage.getItem(key); }
    } catch (err) { /* until the page is left */ }
    size = SIZES.indexOf(to) >= 0 ? to : 100;
    tune("size", SIZES, size, size + "%");
    fit();
  }
  function tuning() {
    [["size", SIZES, function () { return size; }, sized], ["rate", RATES, function () { return video().playbackRate; }, rate]].forEach(function (t) {
      [["less", -1], ["more", 1]].forEach(function (b) {
        el("player-" + t[0] + "-" + b[0]).addEventListener("click", function () {
          var to = t[1][t[1].indexOf(t[2]()) + b[1]];
          if (to) { t[3](to); }
        });
      });
    });
    rate(1); sized();
  }

  // The finger or the mouse: what was used last. With a finger there is no
  // volume, and the pause and the 10 seconds are large, in the middle.
  var finger = !!window.matchMedia && matchMedia("(pointer: coarse)").matches;
  function touched(e) {
    if (e && (e.pointerType === "touch") !== finger && (e.pointerType === "touch" || e.pointerType === "mouse")) { finger = !finger; }
    // The rows change, but not under a click that is being made.
    if (e) { setTimeout(touched, 100); } else { el("player").classList.toggle("finger", finger); }
  }

  // The subtitles are drawn by the page, from the track the browser reads and
  // keeps hidden: Safari and Firefox take from a page neither their size nor
  // their place. Where only the video is seen (the little window, the whole
  // screen of the system, another screen) the browser draws them, never both.
  function apart() { var v = video(); return document.pictureInPictureElement === v || v.webkitPresentationMode === "picture-in-picture"; }
  function lines() {
    var v = video(), its = apart() || wholeElement() === v || casting, to = el("player-lines");
    to.textContent = "";
    v.querySelectorAll("track").forEach(function (t) {
      var mode = its ? "showing" : "hidden";
      if (t.track.mode !== mode) { t.track.mode = mode; }
      if (its) { return; }
      Array.prototype.forEach.call(t.track.activeCues || [], function (c) {
        var p = document.createElement("p"), s = document.createElement("span");
        s.appendChild(c.getCueAsHTML ? c.getCueAsHTML() : document.createTextNode(c.text));
        p.appendChild(s);
        to.appendChild(p);
      });
    });
    lift();
  }
  // lift takes them above the box of the next episode when they would touch it.
  function lift() {
    var to = el("player-lines"), by = el("player-next");
    to.classList.remove("lifted");
    if (by.hidden || !to.firstChild) { return; }
    var n = by.getBoundingClientRect();
    if (Array.prototype.some.call(to.querySelectorAll("span"), function (s) {
      var r = s.getBoundingClientRect();
      return r.right > n.left && r.left < n.right && r.bottom > n.top && r.top < n.bottom;
    })) { to.style.setProperty("--next", n.height + "px"); to.classList.add("lifted"); }
  }

  // arm: the film is back from the little window, and fills the page. Only a
  // click can ask for the whole screen: the first one on the film does.
  var armed = false, casting = false;
  function arm(on) {
    armed = on && el("player").open && !wholeElement() && !el("player-full").hidden;
    el("player-hint").textContent = armed ? (finger ? "Tocca" : "Fai clic") + " per lo schermo intero" : "";
  }

  // media tells the system what is watched, for its own commands (the little
  // window, the notices, the keys of a headset): each one where it is taken.
  function media() {
    var m = navigator.mediaSession;
    if (!m) { return; }
    function on(what, act) { try { m.setActionHandler(what, act); } catch (err) { /* not of this browser */ } }
    var open = !!info;
    try { m.metadata = open && window.MediaMetadata ? new MediaMetadata({ title: info.episode || info.title, artist: info.episode ? info.title : "", artwork: info.poster ? [{ src: info.poster }] : [] }) : null; } catch (err) { /* without it */ }
    on("seekbackward", open ? function () { skip(-SKIP); } : null);
    on("seekforward", open ? function () { skip(SKIP); } : null);
    on("previoustrack", open && info.before && info.before.ref ? function () { step(info.before); } : null);
    on("nexttrack", open && info.after && info.after.ref ? function () { step(info.after); } : null);
  }

  // corner is the next episode while this one ends: from its end titles, when
  // a chapter says where they begin, for 15 seconds; else in the last 30, and
  // never before the end, for nobody knows what is there. The film goes on, and
  // the count goes with it. In the little window it is not seen: there the
  // cover at the end does.
  var TITLES = 15, LAST = 30, since = null, cornered = false, corneredAt = 0;
  function corner() {
    var v = video(), d = length(), at = v.currentTime, to = info && info.after, known = info && info.credits;
    var from = known || d - LAST, on = !!view && !view.over && !view.alone && !!to && !!to.ref && alone < ALONE && !apart() && d > 2 * LAST && at >= from;
    if (!on) { since = null; } else if (since === null || at < since) { since = known ? at : from; }
    var news = cornered !== on;
    if (news) { cornered = on; corneredAt = performance.now(); el("player-next").hidden = !on; if (!on) { rest(); lift(); } }
    if (!on) { return; }
    var end = known ? Math.min(since + TITLES, d) : d, left = Math.max(Math.ceil((end - at) / (v.playbackRate || 1)), 0);
    el("player-next-when").textContent = "Prossima puntata fra " + left + " s";
    el("player-next-name").textContent = to.code + (to.name ? " · " + to.name : "");
    el("player-next-done").style.width = Math.min((at - since) / (end - since), 1) * 100 + "%";
    if (news) { lift(); } // with its words: they make its height
    if (known && at >= end && end < d) { alone++; seen(to); }
  }
  // seen goes on to the next episode: this one counts as watched to its end.
  function seen(to) { view.over = true; step(to); }

  // The little window over the others. Our button says it before the whole
  // screen is left, so nothing has to be guessed (wholeChanged).
  function littleWindow() {
    var v = video(), button = el("player-little"), safari = !!v.webkitSetPresentationMode;
    button.hidden = !(document.pictureInPictureEnabled && v.requestPictureInPicture || safari && v.webkitSupportsPresentationMode && v.webkitSupportsPresentationMode("picture-in-picture"));
    function no() { littleAt = -1e9; }
    function on() { return document.pictureInPictureElement === v || v.webkitPresentationMode === "picture-in-picture"; }
    function tellIt() {
      var there = on(), was = !el("player-apart").hidden;
      button.setAttribute("aria-pressed", there ? "true" : "false");
      el("player-apart").hidden = !there;
      if (there) { arm(false); panel(false); } else { no(); } // back from there: the next way out is one like the others
      lines(); corner(); moved();
      if (was && !there) { rest(); arm(true); }
    }
    button.addEventListener("click", function () {
      if (!free()) { return; }
      var there = on();
      if (!there) { littleAt = performance.now(); }
      try {
        if (safari) { v.webkitSetPresentationMode(there ? "inline" : "picture-in-picture"); return; }
        (there ? document.exitPictureInPicture() : v.requestPictureInPicture()).catch(no);
      } catch (err) { no(); }
    });
    // One click for both: the whole screen first, for only that one needs the click.
    el("player-return").addEventListener("click", function () {
      whole();
      try {
        if (safari) { v.webkitSetPresentationMode("inline"); } else { document.exitPictureInPicture().catch(function () {}); }
      } catch (err) { /* it was back already */ }
    });
    ["enterpictureinpicture", "leavepictureinpicture", "webkitpresentationmodechanged"].forEach(function (k) { v.addEventListener(k, tellIt); });
  }

  // cast is only made ready: the button is there when the browser says that
  // there is a device to send the film to (AirPlay in Safari, Chromecast in
  // Chromium), and the browser shows its own list. watchCast is told when the
  // window opens and closes, for the browser looks around the network.
  var watchCast = function () {};
  function cast() {
    var v = video(), button = el("player-cast"), remote = v.remote, id = null, wanted = false, safari = false;
    function there(yes) { button.hidden = !yes; }
    function said(on) {
      button.setAttribute("aria-pressed", on ? "true" : "false");
      casting = on; lines(); moved();
      el("player-casting").textContent = on ? "Il film è su un altro schermo: i comandi restano qui." : "";
    }
    function ofSafari() {
      if (safari || !window.WebKitPlaybackTargetAvailabilityEvent) { return; }
      safari = true;
      v.addEventListener("webkitplaybacktargetavailabilitychanged", function (e) { there(e.availability === "available"); });
      v.addEventListener("webkitcurrentplaybacktargetiswirelesschanged", function () { said(!!v.webkitCurrentPlaybackTargetIsWireless); });
    }
    button.addEventListener("click", function () {
      if (safari) { v.webkitShowPlaybackTargetPicker(); return; }
      remote.prompt().catch(function () { /* nothing chosen */ });
    });
    if (!remote || !remote.watchAvailability) { ofSafari(); return; }
    remote.addEventListener("connect", function () { said(true); });
    remote.addEventListener("disconnect", function () { said(false); });
    watchCast = function (on) {
      wanted = on;
      if (!on) {
        there(false);
        if (id !== null) { remote.cancelWatchAvailability(id).catch(function () {}); id = null; }
        return;
      }
      if (id !== null || safari) { return; }
      remote.watchAvailability(function (yes) { there(wanted && yes); }).then(function (n) {
        id = n;
        if (!wanted) { watchCast(false); }
      }, ofSafari);
    };
  }

  // steps puts the episodes around on their buttons.
  function steps() {
    document.querySelectorAll("[data-player-step]").forEach(function (b) {
      var to = info && info[b.getAttribute("data-player-step")];
      var none = b.getAttribute("data-player-step") === "before" ? "Nessuna puntata prima" : "Nessuna puntata dopo";
      if (info) { b.hidden = !info.before && !info.after; } // off, and not away, at the first and at the last
      b.disabled = !to || !to.ref;
      b.title = to ? to.text : none;
      b.setAttribute("aria-label", to ? to.text : none);
    });
  }
  // step goes to one of them: from the point left, without a question.
  function step(to) { if (to && to.ref) { open(to.ref, true); } }

  // wanted asks the server what a title of «Continua a guardare» goes on with
  // now: the page may be of hours ago.
  function wanted(title) {
    return fetch("home/continua/adesso?" + title, { cache: "no-store" }).then(function (r) {
      return r.json().then(function (a) { if (!r.ok) { throw new Error(a.text); } return a; });
    }, function () { throw new Error("Eminenza non risponde."); });
  }

  // titles writes what is watched: the show and the episode under it, or a film
  // on one line, the short one where there is little room.
  function titles(title, short, episode) {
    el("player-name").textContent = title;
    el("player-short").textContent = episode || short;
    el("player-titles").classList.toggle("two", !!episode);
  }

  // open opens an episode or a film; title instead of a reference: what it goes
  // on with.
  function open(reference, atOnce, title) {
    var mine = ++round, before = leave(false, true); // where the one before was is written first
    ref = reference; info = null; watched = 0;
    steps();
    titles("", "", "");
    tell();
    told = []; hush(); warn("");
    fill(el("player-audio"), [], "");
    fill(el("player-subs"), [], "");
    cover("Apro il film…");
    arm(false);
    if (!el("player").open) { el("player").showModal(); box().focus({ preventScroll: true }); fit(); watchCast(true); }
    before.then(function () { return title && mine === round ? wanted(title) : null; }).then(function (now) {
      if (now && mine === round) {
        if (!now.ref) { cover(now.text); written(); return null; } // and the row goes without it
        ref = now.ref; title = "";
      }
      return mine === round ? post("film", { ref: ref }) : null;
    }).then(function (a) {
      if (mine !== round || !a) { return; }
      info = a;
      titles(a.title, a.short, a.episode);
      steps(); media();
      fill(el("player-audio"), a.audio || [], chosen.audio && same(a.audio, chosen.audio) || a.audioPick);
      fill(el("player-subs"), a.subtitles || [], !chosen.subs ? a.subPick : chosen.subs.none ? "" : same(a.subtitles, chosen.subs) || a.subPick, "Nessuno");
      var resume = a.jumps && jumps() === "no" ? 0 : a.resume;
      if (resume && !atOnce) {
        cover("Eri arrivato a " + clock(a.resume) + ".", [
          ["Riprendi da " + clock(a.resume), function () { start(a.resume); }],
          ["Dall'inizio", function () { start(0); }]
        ]);
      } else {
        start(resume);
      }
    }).catch(function (err) { if (mine === round) { cover(err.message, [["Riprova", function () { open(ref, atOnce, title); }]]); } });
  }

  // answers asks the browser: the file as it is, the pieces, HLS.
  function answers() {
    var v = video(), out = new URLSearchParams();
    var source = window.ManagedMediaSource || window.MediaSource;
    (info.ask.Files || []).forEach(function (t) { if (v.canPlayType(t)) { out.append("file", t); } });
    (info.ask.Pieces || []).forEach(function (t) {
      if (source ? source.isTypeSupported(t) : v.canPlayType(t)) { out.append("pezzo", t); }
    });
    if (v.canPlayType("application/vnd.apple.mpegurl")) { out.append("hls", "1"); }
    return out;
  }

  // onlyIDR is a Chromium that in the pieces begins only on full keyframes, and
  // otherwise stands still without a word: up to 148.
  function onlyIDR() {
    var m = /Chrom(?:e|ium)\/(\d+)/.exec(navigator.userAgent);
    return !!m && +m[1] < 149;
  }

  // start opens the film for this browser and goes to a moment of it.
  function start(at, inPieces) {
    var mine = ++round;
    leave();
    cover("Preparo il film…");
    var fields = answers();
    fields.append("ref", ref);
    fields.append("visti", Math.floor(watched)); // written already
    if (onlyIDR()) { fields.append("idr", "1"); }
    fields.append("audio", el("player-audio").value);
    if (inPieces || info.jumps && jumps() === "pezzi") { fields.append("pezzi", "1"); }
    post("apri", fields).then(function (a) {
      if (mine !== round) {
        if (a.id) { post("fine", { id: a.id, punto: 0, visti: 0 }).catch(function () {}); }
        return;
      }
      warn("");
      if (!a.src) { cover(a.reason); return; }
      view = { id: a.id, src: a.src, notices: a.notices, how: a.how, shown: false, seen: false, blind: 0, written: false, over: false };
      target = at; tries = 0; searching = false; reopened = 0;
      lastTime = at; lastJump = at ? performance.now() : 0; jumping = at > 0;
      var v = video();
      v.src = a.src;
      if (at) { v.currentTime = at; } // before anything is loaded: a browser begins from there
      subtitles();
      timer = setInterval(sign, SIGN);
      watcher = setInterval(watch, 500);
      uncover();
      tell();
      var p = v.play();
      if (p) { p.catch(function () { /* our button is there */ }); }
      if (at) {
        v.addEventListener("loadedmetadata", function () {
          if (view && view.id === a.id && Math.abs(v.currentTime - at) > 2) { v.currentTime = at; }
        }, { once: true });
      }
    }).catch(function (err) { if (mine === round) { cover(err.message, [["Riprova", function () { start(at); }]]); } });
  }

  function place() { return { id: view.id, punto: video().currentTime || lastTime || 0, visti: Math.floor(watched), finito: view.over ? "1" : "0" }; }

  // sign says where we are, and hears what the browser did not tell.
  function sign() {
    if (!view) { return Promise.resolve(""); }
    var f = place();
    f.guarda = video().paused ? "0" : "1";
    return post("segno", f).then(function (a) { return a.text; });
  }

  // goodbye tells the server where we were, and when it has written it says
  // player:left: no guess of how long that takes. The tab keeps the goodbye
  // until it is answered: the page may go away before (a link, «indietro», the
  // tab closed), and then the next one says it again (settle). Twice does no
  // harm: the server has forgotten the film after the first.
  var LEFT = "player-fine";
  function kept(value) {
    try {
      if (value) { sessionStorage.setItem(LEFT, value); }
      if (value === "") { sessionStorage.removeItem(LEFT); }
      return sessionStorage.getItem(LEFT) || "";
    } catch (err) { return ""; }
  }
  function goodbye(bye) {
    return fetch("player/fine", { method: "POST", body: new URLSearchParams(bye), keepalive: true }).then(function () {
      if (kept() === bye) { kept(""); }
    }, function () { /* the next page tries again */ }).then(written);
  }
  function written() { document.dispatchEvent(new CustomEvent("player:left")); }
  // settle is a page that comes on the screen: the film may have been left in
  // the page before, and with «indietro» the browser shows a page of then.
  function settle(e) {
    var nav = performance.getEntriesByType && performance.getEntriesByType("navigation")[0];
    if (kept()) { goodbye(kept()); } else if (e.persisted || nav && nav.type === "back_forward") { written(); }
  }

  // leave closes what is being watched, and frees the place on the server. The
  // promise is kept when the server has written. next: another episode follows,
  // and the video is not emptied, or a browser may take it out of the whole
  // screen or of its little window.
  function empty() { video().removeAttribute("src"); video().load(); }
  function leave(going, next) {
    clearInterval(timer);
    clearInterval(watcher);
    clearInterval(countdown);
    forget();
    hush();
    if (!view) { return Promise.resolve(); }
    var bye = new URLSearchParams(place()).toString();
    view = null;
    var v = video();
    v.pause();
    v.querySelectorAll("track").forEach(function (t) { t.remove(); });
    lines(); corner();
    if (!next) { empty(); }
    kept(bye);
    // The page is going away: a beacon leaves all the same.
    if (going !== true || !navigator.sendBeacon || !navigator.sendBeacon("player/fine", new URLSearchParams(bye))) { return goodbye(bye); }
    return Promise.resolve();
  }

  // finished is the end of the film: it is seen, and the next episode comes.
  // It may have come to the library while this one was watched: it is asked
  // for again.
  function finished() {
    if (!view || view.over) { return; }
    var mine = view, counted = cornered && performance.now() - corneredAt > 3000; // the count in the corner is over with the film, and was seen: not a jump to the end
    view.over = true;
    drop(); over(true);
    panel(false); about(false);
    corner();
    sign().catch(function () {});
    (info.after ? post("accanto", { ref: ref }).catch(function () { return {}; }) : Promise.resolve({})).then(function (a) {
      if (view !== mine || !view.over) { return; }
      if (a.after) { info.before = a.before; info.after = a.after; steps(); }
      if (counted && info.after && info.after.ref) { alone++; step(info.after); return; }
      ending();
    });
  }
  function anew() { watched = 0; start(0); }
  function ending() {
    var next = info.after, shut = ["Chiudi", function () { el("player").close(); }];
    if (!next) {
      cover("Il film è finito.", [shut, ["Dall'inizio", anew]], "", true);
    } else if (!next.ref) {
      cover(next.text + ".", [shut], "", true);
    } else if (alone >= ALONE) {
      cover("Stai ancora guardando?", [["Guarda " + next.code, function () { step(next); }], shut], "La prossima puntata è " + next.code, true);
    } else if (view.alone) { // the count was refused, in the corner
      cover("Prossima puntata: " + next.code, [["Guarda " + next.code, function () { step(next); }], shut], "", true);
    } else {
      var left = WAIT, say = function () { return "parte fra " + left + (left === 1 ? " secondo" : " secondi"); };
      cover("Prossima puntata: " + next.code, [["Guarda subito", function () { step(next); }], ["Annulla", uncover]], say(), true);
      countdown = setInterval(function () {
        left--;
        if (left > 0) { el("player-less").textContent = say(); return; }
        alone++;
        step(next);
      }, 1000);
    }
  }
  // again is a film that goes on after its end: the bar was moved back, or
  // finished was only a long wait.
  function again() {
    view.over = false;
    watched = 0;
    uncover();
  }
  // still is how long nothing has moved, left how much the film should still have.
  function still() { return performance.now() - Math.max(lastJump, lastMove); }
  function left() {
    var d = length();
    return d ? d - video().currentTime : Infinity;
  }
  // stopped is an end the browser does not tell: the length it was given is
  // more than what there is, and it waits for ever for the rest.
  function stopped() {
    var d = info.duration || 0;
    return left() < 2 ? still() > STUCK : left() < Math.min(30, d * 0.08) && still() > STUCK_ANYWAY;
  }

  // subtitles gets the chosen one, which may take a while the first time.
  function subtitles() {
    var v = video(), id = el("player-subs").value, mine = view && view.id;
    v.querySelectorAll("track").forEach(function (t) { t.remove(); });
    lines();
    el("player-note").textContent = warning; // no more of a preparation that was left
    if (!id || !view) { return; }
    var src = "player/v/" + view.id + "/sottotitoli/" + id, note = el("player-note");
    note.textContent = "Preparo i sottotitoli: la prima volta bisogna leggere tutto il film…";
    fetch(src).then(function (r) {
      return r.text().then(function (text) { if (!r.ok) { throw new Error(text); } });
    }).then(function () {
      if (!view || view.id !== mine || el("player-subs").value !== id) { return; }
      note.textContent = warning;
      var t = document.createElement("track");
      t.kind = "subtitles";
      t.label = el("player-subs").selectedOptions[0].textContent;
      t.src = src; // the server has it ready now
      v.appendChild(t);
      t.track.addEventListener("cuechange", lines);
      lines();
    }).catch(function (err) {
      if (view && view.id === mine) { note.textContent = warning; notices([err.message || "Questi sottotitoli non si riescono a leggere."]); }
    });
  }

  // back tries again a little before. In a film with an open GOP a decoder may
  // refuse some of the points of a jump and take the others, about two in three.
  function back() {
    tries++;
    searching = true;
    var v = video();
    cover("Cerco un punto vicino da cui ripartire…");
    v.src = view.src;
    v.currentTime = Math.max(target - STEP_BACK * tries, 0);
    lastJump = performance.now(); lastMove = 0;
    var p = v.play();
    if (p) { p.catch(function () {}); }
  }

  // refused is a point the decoder does not take: another one, or the truth.
  function refused() {
    if (!/m3u8$/.test(view.src)) { // the file as it is: the server can help only with the pieces
      jumps("pezzi");
      start(target, true);
      return;
    }
    if (tries < TRIES && target - STEP_BACK * tries > 0) {
      back();
      return;
    }
    leave();
    jumps("no");
    cover("Questo dispositivo non riesce a saltare dentro questo film: lo può mostrare solo dall'inizio, senza salti.", [["Dall'inizio", function () { start(0); }]]);
  }

  // watch looks for an end nobody tells, and after the jumps of a film with an
  // open GOP: some decoders give no error on a point they do not take, they
  // just stand still for ever.
  function watch() {
    var v = video();
    if (!view || view.over || v.paused || v.error) { return; }
    if (stopped()) { finished(); return; }
    if (!info.jumps || !jumping || left() < 2 || still() < STUCK) { return; }
    var there = false;
    for (var i = 0; i < v.buffered.length; i++) {
      there = there || v.buffered.start(i) <= v.currentTime + 0.5 && v.buffered.end(i) > v.currentTime + 1;
    }
    if (there || still() > STUCK_ANYWAY) { refused(); }
  }

  // reopen begins again on its own at the same point, once the server has said
  // that the film is well: see calm, which cannot avoid all of those stops. A few
  // times only: the count begins again when who watches goes elsewhere, or when
  // the film has gone on for PAST seconds after the point of the last one. Less
  // would not do: a piece that is really broken stops the film when it is loaded,
  // long before it is seen, and the film would begin again up to there.
  var REOPEN = 3, PAST = 60, reopened = 0, reopenedAt = 0, going = false;
  function reopen(at) {
    if (goal !== null) { at = goal; forget(); } // where who watches was going
    reopened++; reopenedAt = at;
    var v = video(), goes = going;
    v.src = view.src;
    v.currentTime = at;
    lastTime = at; lastJump = performance.now(); lastMove = 0;
    if (goes) { var p = v.play(); if (p) { p.catch(function () { /* our button is there */ }); } }
  }

  function broken() {
    if (!view) { return; }
    var v = video(), at = v.currentTime || lastTime;
    var ofJump = info.jumps && jumping && performance.now() - lastJump < JUMP_WAIT;
    var code = v.error ? v.error.code + " " + v.error.message : "", mine = view;
    sign().catch(function (err) { return err.message; }).then(function (text) {
      if (!view || view !== mine) { return; }
      if (!text && view.shown && /COULD_NOT_PARSE/.test(code) && reopened < REOPEN) { reopen(at); return; }
      if (ofJump && !text) { refused(); return; }
      if (text) {
        leave();
        cover(text, [["Riprova", function () { start(at); }]]);
      } else {
        leave();
        cover(info.jumps && onlyIDR() ? "Il video si è fermato: questo browser non è aggiornato, e con questo tipo di film ha un difetto. Aggiornalo, oppure apri Eminenza con Chrome." : "Il video si è fermato.", [["Riprova", function () { start(at); }], ["Dall'inizio", function () { start(0); }]]);
      }
    });
  }

  // shown is a little after the picture moves: the moment to see that there is one.
  function shown() {
    var v = video();
    view.shown = true;
    if (info.jumps && jumps() === "no") { notices(["Su questo dispositivo i salti in questo film non funzionano: guardalo dall'inizio."]); }
  }
  // picture looks for the picture in what is watched: its size may come after
  // the sound, so that it is missing is said after UNSEEN seconds of film only.
  // When it comes the words go away, those and no others, and the notices of the
  // film are said.
  var UNSEEN = 3, BLIND = "Questo browser fa sentire il film ma non lo mostra.";
  function picture(moves) {
    var v = video(), note = el("player-note");
    if (!view || !view.shown || view.seen) { return; }
    if (!v.videoWidth) {
      view.blind += moves;
      if (view.blind < UNSEEN || warning) { return; }
      warning = BLIND;
      if (!note.textContent) { note.textContent = BLIND; } // or after what is there
      return;
    }
    view.seen = true;
    if (warning === BLIND) { warning = ""; }
    if (note.textContent === BLIND) { note.textContent = ""; }
    var mine = view, say = function () { if (view === mine) { notices(mine.notices); } };
    if (v.requestVideoFrameCallback) { v.requestVideoFrameCallback(say); } else { say(); }
  }

  // The keys: space stops the film and goes on, the arrows go 10 seconds back
  // and forward, wherever the focus is. Not in a menu or a field, not on
  // something reached with Tab, where they do what they always do, and not on the
  // buttons of a cover. Elsewhere the key is taken on its way down, before what
  // has the focus. On the bar they are the same as elsewhere, with a minute for
  // the pages, and the two ends.
  var SKIP = 10;                 // seconds
  var tabbing = false, reached = null; // the last way to move the focus was the Tab key; what it reached
  var ENDS = ["Home", "End", "PageUp", "PageDown", "ArrowUp", "ArrowDown"]; // on the bar only
  function ours(e) {
    if (!el("player").open || e.ctrlKey || e.metaKey || e.altKey) { return false; }
    var bar = e.target === el("player-line");
    if (e.key !== " " && e.key !== "ArrowLeft" && e.key !== "ArrowRight" && !(bar && ENDS.indexOf(e.key) >= 0)) { return false; }
    if (e.target.closest && e.target.closest("input, select, textarea, [contenteditable]")) { return false; }
    return (bar || !(reached && reached === e.target)) && (el("player-cover").hidden || !el("player-buttons").firstChild);
  }
  function key(e) {
    if (!ours(e)) { return; }
    e.preventDefault();
    e.stopPropagation();
    alone = 0;
    if (!free()) { return; }
    moved();
    if (e.key === " ") { if (!e.repeat) { toggle(); } return; }
    if (e.key === "Home") { go(0); return; }
    if (e.key === "End") { go(length()); return; }
    if (e.key === "PageUp" || e.key === "PageDown") { skip(e.key === "PageUp" ? 60 : -60); return; }
    skip(e.key === "ArrowLeft" || e.key === "ArrowDown" ? -SKIP : SKIP);
  }

  document.addEventListener("DOMContentLoaded", function () {
    var v = video();
    if (!v) { return; }
    document.addEventListener("keydown", function (e) { if (e.key === "Tab") { tabbing = true; } }, true);
    document.addEventListener("pointerdown", function () { tabbing = false; reached = null; }, true);
    document.addEventListener("focusin", function (e) { reached = tabbing && e.target !== box() ? e.target : null; });
    document.addEventListener("keydown", key, true);
    document.addEventListener("keyup", function (e) { if (e.key === " " && ours(e)) { e.preventDefault(); e.stopPropagation(); } }, true); // some browsers press a button here
    el("player-full").hidden = !(box().requestFullscreen || box().webkitRequestFullscreen);
    document.addEventListener("fullscreenchange", wholeChanged);
    document.addEventListener("webkitfullscreenchange", wholeChanged);
    v.addEventListener("loadedmetadata", turn);
    touched(); film(); bar(); volume(); littleWindow(); cast(); tuning();
    document.addEventListener("pointerup", touched, true);
    el("player").addEventListener("pointerup", count);
    el("player-play").addEventListener("click", toggle);
    el("player-back").addEventListener("click", function () { skip(-SKIP); });
    el("player-on").addEventListener("click", function () { skip(SKIP); });
    [["player-mid-back", function () { skip(-SKIP); }], ["player-mid-play", toggle], ["player-mid-on", function () { skip(SKIP); }],
      ["player-next-go", function () { if (view && info.after) { seen(info.after); } }], ["player-next-no", function () { if (view) { view.alone = true; corner(); } }]].forEach(function (b) { el(b[0]).addEventListener("click", b[1]); });
    ["timeupdate", "seeked"].forEach(function (k) { v.addEventListener(k, corner); });
    v.addEventListener("seeking", function () { since = null; });
    if (window.ResizeObserver) { new ResizeObserver(fit).observe(box()); } else { window.addEventListener("resize", fit); }
    ["loadedmetadata", "resize"].forEach(function (k) { v.addEventListener(k, fit); });
    ["timeupdate", "progress", "durationchange", "seeking", "seeked", "play", "pause", "emptied"].forEach(function (k) { v.addEventListener(k, paint); });
    ["waiting", "stalled", "seeking", "seeked", "playing", "canplay", "play", "pause", "timeupdate", "emptied", "error"].forEach(function (k) { v.addEventListener(k, busy); });
    ["play", "pause"].forEach(function (k) { v.addEventListener(k, moved); });
    ["pointerdown", "keydown"].forEach(function (k) { el("player").addEventListener(k, function () { alone = 0; }); });
    v.addEventListener("enterpictureinpicture", function () { littleAt = performance.now(); decide(); });
    v.addEventListener("webkitpresentationmodechanged", function () {
      if (v.webkitPresentationMode === "picture-in-picture") { littleAt = performance.now(); decide(); }
    });
    v.addEventListener("ended", finished);
    v.addEventListener("seeked", function () { if (v.ended) { finished(); } }); // the bar moved there in pause: no «ended»
    v.addEventListener("error", function () { if (view) { broken(); } });
    v.addEventListener("seeking", function () {
      lastJump = performance.now(); jumping = true;
      if (Math.abs(v.currentTime - reopenedAt) > 1) { reopened = 0; }
      if (view && view.over && left() > 1) { again(); }
      if (!searching) { target = v.currentTime; tries = 0; } // asked by who watches, not by back
    });
    v.addEventListener("timeupdate", function () {
      if (!view) { return; }
      var moves = v.currentTime - lastTime;
      lastTime = v.currentTime;
      if (v.paused || v.seeking || moves <= 0 || moves > 2) { return; }
      if (view.over && !v.ended) { again(); }
      watched += moves;
      if (v.currentTime > reopenedAt + PAST) { reopened = 0; }
      lastMove = performance.now();
      if (!view.written && watched >= ENOUGH) { view.written = true; sign().catch(function () {}); }
      if (!view.shown) { shown(); }
      picture(moves);
      if (searching) { searching = false; uncover(); }
      if (jumping && performance.now() - lastJump > 2000) {
        jumping = false;
        if (info.jumps && performance.now() - lastJump < JUMP_WAIT) { jumps(jumps() === "pezzi" ? "pezzi" : "si"); }
      }
    });
    v.addEventListener("resize", function () { picture(0); }); // also in pause
    v.addEventListener("play", function () { going = true; });
    v.addEventListener("pause", function () {
      if (v.error) { return; } // not by hand: broken says what comes
      going = false;
      if (view && !v.ended) { alone = 0; } // by hand, also from the keys of the system
      if (view && !v.seeking) { sign().catch(function () {}); }
    });
    el("player-audio").addEventListener("change", function () {
      marks(this);
      if (!info) { return; }
      chosen.audio = byHand(info.audio, this.value);
      if (view && view.over) { anew(); } else if (view) { start(video().currentTime); }
    });
    el("player-subs").addEventListener("change", function () {
      marks(this);
      if (info) { chosen.subs = byHand(info.subtitles, this.value); }
      tell();
      subtitles();
    });
    el("player-tracks").addEventListener("click", function () { panel(el("player-panel").hidden); });
    // Esc closes the film on the whole screen too: where the browser gives the
    // key to the page, by the dialog itself.
    document.addEventListener("keydown", function (e) { if (e.key === "Escape") { escAt = performance.now(); } }, true);
    // The information of the video: Cmd+I or Ctrl+I, as in VLC, and I alone,
    // for Safari may keep the first for itself. In a menu a letter chooses.
    document.addEventListener("keydown", function (e) {
      if (!el("player").open || e.altKey || !e.key || e.key.toLowerCase() !== "i") { return; }
      if (!e.metaKey && !e.ctrlKey && e.target.closest && e.target.closest("input, select, textarea, [contenteditable]")) { return; }
      e.preventDefault();
      if (!e.repeat) { about(el("player-info").hidden); }
    });
    el("player").addEventListener("close", function () {
      round++;
      alone = 0;
      clearTimeout(idleTimer);
      drop();
      arm(false);
      info = null; media();
      panel(false);
      about(false);
      clearTimeout(tapTimer);
      rate(1);
      watchCast(false);
      closing = !!wholeElement(); // told after: the film may be open again by then
      leaveWhole();
      leave();
      away(false); // after leave: not a sound
      if (video().hasAttribute("src")) { empty(); } // closed between two episodes
    });
  });
  var pressed = false; // a click that also began on the dark
  document.addEventListener("pointerdown", function (e) {
    pressed = e.target === el("player");
    shut = !!el("player") && !el("player-panel").hidden && !e.target.closest(".playerpanel, .playerstrip");
    if (shut) { panel(false); shut = e.target === video(); }
  }, true);
  document.addEventListener("click", function (e) {
    var t = e.target.closest && e.target.closest("[data-guarda], [data-player-close], [data-player-full], [data-player-step], [data-player-info]"), dlg = el("player");
    if (!dlg || typeof dlg.showModal !== "function") { return; }
    if (e.target === dlg) {
      // Only on the dark around the window: the edge of the window is dlg too,
      // and so is where a drag of the bar ends when the finger leaves the video.
      var r = dlg.getBoundingClientRect();
      if (pressed && (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom)) { dlg.close(); }
      return;
    }
    if (!t) { return; }
    e.preventDefault();
    if (t.hasAttribute("data-guarda")) {
      chosen = {};
      open(t.getAttribute("data-guarda"), t.hasAttribute("data-subito"), t.getAttribute("data-titolo"));
      whole(); // the dialog is open now, and this is still the click
    } else if (t.hasAttribute("data-player-full")) {
      whole();
    } else if (t.hasAttribute("data-player-info")) {
      var show = el("player-info").hidden, row = !el("player-panel").hidden;
      panel(false);
      about(show);
      if (show && row) { el("player-info-shut").focus(); } // the row is gone
      if (!show) { el("player-tracks").focus({ preventScroll: true }); }
    } else if (t.hasAttribute("data-player-step")) {
      step(info && info[t.getAttribute("data-player-step")]);
    } else {
      dlg.close();
    }
  });
  // «Continua a guardare» and «Guarda» follow what is watched elsewhere: when the
  // page is seen again and every minute while it is, never with the player open.
  // The server answers 204 when nothing changed, and htmx leaves the page alone.
  var asked = 0;
  function renew() {
    var dlg = el("player");
    if (document.visibilityState !== "visible" || !dlg || dlg.open || performance.now() - asked < 1000) { return; }
    asked = performance.now();
    document.dispatchEvent(new CustomEvent("player:renew"));
  }
  setInterval(renew, 60000);
  window.addEventListener("focus", renew);
  document.addEventListener("visibilitychange", renew);
  // The page goes away, or a phone puts it to sleep: it may be the last chance.
  window.addEventListener("pagehide", function () { leave(true); });
  window.addEventListener("pageshow", function (e) {
    var dlg = el("player");
    if (e.persisted && dlg && dlg.open) { dlg.close(); } // back to a page whose film was closed
    if (dlg) { settle(e); }
  });
  document.addEventListener("visibilitychange", function () {
    if (document.visibilityState === "hidden" && view) {
      var f = place();
      f.guarda = video().paused ? "0" : "1";
      if (navigator.sendBeacon) { navigator.sendBeacon("player/segno", new URLSearchParams(f)); }
    }
  });
})();
