// The rain of words of the theme «Terminale»: only the Home of that theme has this script (layout.html), which draws on a canvas of its own behind
// the page. A decoration: not read aloud, no events, and without it nothing is missing. It moves only where it is seen: not with the tab hidden, not
// under an open window (the player, a trailer), not with prefers-reduced-motion, which has one still picture. While it is still nothing runs, neither
// a timer nor a frame.
(function () {
  "use strict";
  var PAUSE = 40;     // ms between two drawings, at least: never more than 25 a second
  var CELL = 16;      // px: the height of a letter
  var STEP = 24;      // px between two columns
  var LETTERS = 26;   // of a column
  var STRIPS = 32;    // different columns, drawn once and then only moved
  var WORDS = ["ITA", "1080p", "x265", "2160p", "HEVC", "MULTI", "S01E04", "WEB-DL", "AC3", "+100", "SEED", "PEER", "MAGNET", "HASH", "OK"];

  var calm = window.matchMedia("(prefers-reduced-motion: reduce)");
  var canvas = document.createElement("canvas");
  var pen = canvas.getContext("2d", { alpha: false });
  if (!pen) { return; }
  canvas.className = "rain";
  canvas.setAttribute("aria-hidden", "true");
  document.body.appendChild(canvas);

  var look = getComputedStyle(document.documentElement);
  function color(name) { return look.getPropertyValue(name).trim(); }
  var ground = color("--bg"), trail = color("--accent-warm"), head = color("--text"), font = getComputedStyle(document.body).fontFamily;

  var wide = 0, high = 0, dense = 1, strips = [], drops = [];
  var timer = 0, frame = 0, last = 0; // timer or frame is set while it moves: never both, never two of them

  function strip() {
    var s = document.createElement("canvas"), text = "";
    while (text.length < LETTERS) { text += WORDS[Math.floor(Math.random() * WORDS.length)] + (Math.random() < .5 ? "·" : ""); }
    s.width = Math.ceil(CELL * dense);
    s.height = Math.ceil(LETTERS * CELL * dense);
    var p = s.getContext("2d");
    p.scale(dense, dense);
    p.font = (CELL - 2) + "px " + font;
    p.textBaseline = "middle";
    p.textAlign = "center";
    for (var k = 0; k < LETTERS; k++) { // the last letter is the one that falls first, the brightest
      var first = k === LETTERS - 1;
      p.fillStyle = first ? head : trail;
      p.globalAlpha = first ? 1 : .45 * (k + 1) / LETTERS;
      p.fillText(text.charAt(k), CELL / 2, (k + .5) * CELL);
    }
    return s;
  }
  function drop(y) { return { y: y, speed: 28 + Math.random() * 60, strip: Math.floor(Math.random() * STRIPS) }; }

  // fit gives the canvas the size it has on the page; true when it changed. The bar of the address of a phone, which comes and goes, does not change it (100vh).
  function fit() {
    var w = canvas.clientWidth, h = canvas.clientHeight, d = Math.min(window.devicePixelRatio || 1, 1.5); // sharper costs more than it shows
    if (w === wide && h === high && d === dense && strips.length) { return false; }
    if (d !== dense || !strips.length) {
      dense = d;
      strips = [];
      for (var k = 0; k < STRIPS; k++) { strips.push(strip()); }
    }
    wide = w; high = h;
    canvas.width = Math.round(w * d);
    canvas.height = Math.round(h * d);
    var n = Math.ceil(w / STEP);
    drops.length = Math.min(drops.length, n);
    while (drops.length < n) { drops.push(drop(Math.random() * (h + LETTERS * CELL))); }
    return true;
  }
  function draw(seconds) {
    pen.fillStyle = ground;
    pen.fillRect(0, 0, canvas.width, canvas.height);
    for (var k = 0; k < drops.length; k++) {
      var d = drops[k];
      d.y += d.speed * seconds;
      if (d.y - LETTERS * CELL > high) { d = drops[k] = drop(-Math.random() * high * .5); }
      if (d.y > 0) { pen.drawImage(strips[d.strip], Math.round(k * STEP * dense), Math.round((d.y - LETTERS * CELL) * dense)); }
    }
  }

  function may() { return !document.hidden && !calm.matches && !document.querySelector("dialog[open]"); }
  function stop() {
    clearTimeout(timer);
    cancelAnimationFrame(frame);
    timer = frame = 0;
  }
  function wait() { timer = setTimeout(function () { timer = 0; frame = requestAnimationFrame(step); }, PAUSE); }
  function step(now) {
    frame = 0;
    if (!may()) { return; }
    draw(Math.min(now - last, 100) / 1000); // after a pause it goes on from where it was
    last = now;
    wait();
  }
  // look again: starts what may move, stops what may not; asked twice it is still one
  function again() {
    if (!may()) { stop(); return; }
    if (!timer && !frame) { last = performance.now(); wait(); }
  }

  window.addEventListener("resize", function () { if (fit()) { draw(0); } });
  document.addEventListener("visibilitychange", again);
  window.addEventListener("pagehide", stop);
  window.addEventListener("pageshow", again); // back to the Home, as it was left
  if (calm.addEventListener) { calm.addEventListener("change", again); }
  new MutationObserver(again).observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["open"] });
  fit();
  draw(0);
  again();
})();
