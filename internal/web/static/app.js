// The little script of the interface. htmx does the rest.
(function () {
  "use strict";

  // The key that jumps to the search field. The one place that names it. It is
  // compared with event.key, the character the key makes on the layout in use,
  // not with the physical key: a backslash is somewhere else on an Italian
  // keyboard. Cmd+K and Ctrl+K do the same.
  var FOCUS_KEY = "\\";

  // A key pressed in the open list of a menu, where an option has the focus, is
  // for the list: first of all the listeners, so that Escape closes the list and
  // not what is under it. What the browser does with the key stays.
  window.addEventListener("keydown", function (e) {
    if (e.target.tagName === "OPTION") { e.stopImmediatePropagation(); }
  }, true);

  // The second touch on an open menu closes it. A browser that closes the list at the first contact would open it again
  // with the mousedown (or the click) it makes after the touch: a menu open when the finger came down, and closed by
  // now, does not take them. A menu still open is closed by the browser, and an option touched is chosen as always.
  var touched = null;
  function menuOf(e) { return e.target.closest && !e.target.closest("option") ? e.target.closest("select") : null; }
  function isOpenMenu(m) { try { return m.matches(":open"); } catch (err) { return false; } }
  window.addEventListener("pointerdown", function (e) {
    var m = e.pointerType === "mouse" ? null : menuOf(e);
    touched = m && isOpenMenu(m) ? m : null;
  }, true);
  ["mousedown", "click"].forEach(function (n) {
    window.addEventListener(n, function (e) {
      if (touched && menuOf(e) === touched && !isOpenMenu(touched)) { e.preventDefault(); }
      if (n === "click") { touched = null; }
    }, true);
  });

  var searchBox = function () { return document.getElementById("q"); };

  // True when the focus is in a place where typing means typing: a text field,
  // a menu, a text area, anything editable. A shortcut must leave those alone.
  function typingIn(el) {
    if (!el) { return false; }
    if (el.isContentEditable) { return true; }
    var tag = el.tagName;
    if (tag === "TEXTAREA" || tag === "SELECT") { return true; }
    if (tag === "INPUT") {
      var type = (el.getAttribute("type") || "text").toLowerCase();
      return ["checkbox", "radio", "button", "submit", "reset", "range", "color", "file", "image"].indexOf(type) < 0;
    }
    return false;
  }

  document.addEventListener("keydown", function (e) {
    if (e.target && e.target.id === "q" && comboKey(e)) { return; }
    if (e.key === "Escape") { closeSuggestions(); return; }
    if (e.isComposing || e.defaultPrevented || typingIn(document.activeElement)) { return; }
    var box = searchBox();
    if (!box) { return; }
    var byKey = e.key === FOCUS_KEY && !((e.ctrlKey || e.metaKey) && !e.altKey);
    var byChord = (e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "k";
    if (byKey || byChord) {
      e.preventDefault();
      box.focus();
      box.select();
    }
  });

  // The hint of the shortcut, from the same constant.
  document.addEventListener("DOMContentLoaded", function () {
    var box = searchBox();
    if (box) {
      box.setAttribute("aria-keyshortcuts", FOCUS_KEY + " Control+K Meta+K");
      // only where there is a keyboard to press it on: not on a phone
      if (window.matchMedia("(pointer: fine)").matches) { box.setAttribute("placeholder", box.getAttribute("placeholder") + " (" + FOCUS_KEY + ")"); }
    }
  });

  // A page that refreshes itself (data-poll) does not ask while its tab is hidden.
  document.addEventListener("htmx:beforeRequest", function (e) {
    var el = e.detail && e.detail.elt;
    if (document.hidden && el && el.hasAttribute && el.hasAttribute("data-poll")) {
      e.preventDefault();
    }
  });

  // A block that refreshes itself and has not changed is not swapped (data-nochange): it carries the fingerprint of
  // what it shows (data-fp, written by the server) and sends it with every poll (fp); the server answers 204, which
  // htmx does not swap, when it would render the same. Swapping it anyway redraws every picture in it.
  document.addEventListener("htmx:configRequest", function (e) {
    var d = e.detail, el = d && d.elt;
    if (!el || !el.hasAttribute || !el.hasAttribute("data-nochange") || String(d.verb).toLowerCase() !== "get") { return; }
    var fp = el.getAttribute("data-fp");
    if (fp) { d.parameters["fp"] = fp; }
  });

  // A row that is swapped by the refresh keeps the place it was scrolled to.
  var scrolled = {};
  document.addEventListener("htmx:beforeSwap", function (e) {
    scrolled = {};
    var target = e.detail && e.detail.target;
    if (!target || !target.querySelectorAll) { return; }
    target.querySelectorAll(".rowscroll[id]").forEach(function (el) { scrolled[el.id] = el.scrollLeft; });
  });
  document.addEventListener("htmx:afterSwap", function () {
    Object.keys(scrolled).forEach(function (id) {
      var el = document.getElementById(id);
      if (el) { el.scrollLeft = scrolled[id]; }
    });
    scrolled = {};
  });

  // «Segui la serie» and «Non seguire più» change the box in place (R22b). The page stays where it was: while
  // the box is swapped the browser may not anchor the scroll to what it finds there (Chromium moved the page by
  // more than the box grew). The button that was pressed goes with the old box, so a focus that was in the box
  // goes to the control of the new one, without scrolling.
  var focusBox = false;
  function anchorAgain() { document.documentElement.style.overflowAnchor = ""; }
  document.addEventListener("htmx:beforeRequest", function (e) {
    var elt = e.detail && e.detail.elt, box = document.getElementById("stagioni");
    if (!(box && elt && box.contains(elt))) { return; }
    focusBox = box.contains(document.activeElement);
    document.documentElement.style.overflowAnchor = "none";
  });
  document.addEventListener("htmx:afterSettle", function () {
    anchorAgain();
    if (!focusBox) { return; }
    focusBox = false;
    var c = document.querySelector("#stagioni .followacts button, #stagioni .reqsend button");
    if (c) { c.focus({ preventScroll: true }); }
  });
  ["htmx:sendError", "htmx:timeout", "htmx:responseError"].forEach(function (n) {
    document.addEventListener(n, function () { focusBox = false; anchorAgain(); });
  });

  // A list that a filter or a heading that sorts asks again (data-inplace, the template «inplace»): only the list is
  // swapped, and the page and the focus stay where they were. While it waits the list is lighter; an answer that is an
  // error leaves the list as it is and says so over it.
  var stay = null;
  function askedBy(e) { // on htmx:beforeSwap detail.elt is the target, not who asked
    var d = e.detail || {};
    return (d.requestConfig && d.requestConfig.elt) || d.elt;
  }
  function placeOf(e) {
    var elt = askedBy(e);
    if (!elt || !elt.closest || elt.hasAttribute("data-inplace") || !elt.closest("[hx-boost]")) { return null; }
    return elt.closest("[data-inplace]");
  }
  document.addEventListener("htmx:configRequest", function (e) {
    // The address without its #part, which is for the page without this script: htmx would scroll there.
    if (placeOf(e)) { e.detail.path = e.detail.path.split("#")[0]; }
  });
  document.addEventListener("htmx:beforeRequest", function (e) {
    var part = placeOf(e);
    if (part) { part.classList.add("waiting"); }
  });
  document.addEventListener("htmx:afterRequest", function (e) {
    var part = placeOf(e);
    if (part) { part.classList.remove("waiting"); }
  });
  document.addEventListener("htmx:beforeSwap", function (e) {
    var d = e.detail, part = placeOf(e);
    if (!part) {
      // A list that refreshes itself (Cerca torrent) waits for the choice on its way, which would be lost.
      var self = askedBy(e);
      if (self && self.matches && self.matches("[data-inplace].waiting")) { d.shouldSwap = false; }
      return;
    }
    part.querySelectorAll(".partfail").forEach(function (p) { p.remove(); });
    if (d.xhr.status >= 400) {
      d.shouldSwap = false;
      var said = new DOMParser().parseFromString(d.xhr.responseText || "", "text/html").querySelector(".notice.error");
      var p = document.createElement("p");
      p.className = "notice error partfail";
      p.setAttribute("role", "alert");
      p.textContent = "Elenco non aggiornato. " + (said ? said.textContent.trim() : "Riprova fra poco.");
      var at = askedBy(e).closest("form, nav, p, .tablewrap, .ixtablewrap") || part.firstElementChild;
      at.insertAdjacentElement("beforebegin", p);
      return;
    }
    var a = document.activeElement, on = a && part.contains(a) ? a : null;
    stay = { id: part.id, y: window.scrollY, focus: !!on, on: on && on.id, sort: on && on.getAttribute("data-sort"),
      chip: !!on && on.matches(".chip"), other: part.getAttribute("data-inplace") };
    document.documentElement.style.overflowAnchor = "none";
  });
  document.addEventListener("htmx:afterSettle", function () {
    if (!stay) { return; }
    var s = stay, part = document.getElementById(s.id);
    stay = null;
    if (part) {
      // A shorter list may leave the page too short to stay where it was.
      var miss = s.y + window.innerHeight - document.documentElement.scrollHeight;
      if (miss > 0) { part.style.minHeight = Math.ceil(part.getBoundingClientRect().height + miss) + "px"; }
      window.scrollTo({ left: window.scrollX, top: s.y, behavior: "instant" });
      if (s.focus && !part.contains(document.activeElement)) {
        var to = (s.on && document.getElementById(s.on)) || (s.sort && part.querySelector('[data-sort="' + s.sort + '"]')) ||
          (s.chip && part.querySelector(".chip[aria-current]")) || (s.other && document.getElementById(s.other)) || part.querySelector("[data-sort]");
        if (to) { to.focus({ preventScroll: true }); }
      }
    }
    document.documentElement.style.overflowAnchor = "";
  });

  // A form marked data-autosubmit sends itself when a menu or a choice
  // changes. Without this script the button does the same.
  document.addEventListener("change", function (e) {
    var form = e.target.closest && e.target.closest("form[data-autosubmit]");
    if (form && e.target.matches("select, input[type=radio]")) { form.requestSubmit(); }
  });

  // The menus «Qualità» and «Scelta» of a title: the line under them says the choice, also
  // before the request, when nothing is sent. The button that requests it follows «Scelta» (message 684).
  var NOTES = { "qualita": "qualita-nota", "chisceglie": "scelta-nota" };
  var FORMS_OF = { "qualita-form": "qualita-nota", "scelta-form": "scelta-nota" };
  // What the button promises goes with it (the server takes nothing automatic from «Cerca e scegli»).
  function askLabel(menu) {
    var page = menu && menu.closest(".title"), label = page && page.getAttribute("data-ask-" + menu.value), shown = document.getElementById("scelta-mostrata");
    if (label && shown) { shown.value = menu.value; }
    if (label) { page.querySelectorAll('a[href^="titolo/"][href*="/torrent"]').forEach(function (a) { a.setAttribute("href", a.getAttribute("href").split("?")[0] + "?chisceglie=" + encodeURIComponent(menu.value)); }); } // the form of a torrent makes the request too
    if (label) { page.querySelectorAll("#richiedi .primary, .primary[form=stagioni], .reqsend .primary").forEach(function (b) { b.textContent = label; }); }
  }
  document.addEventListener("change", function (e) {
    var note = NOTES.hasOwnProperty(e.target.id) && document.getElementById(NOTES[e.target.id]);
    if (note) { note.textContent = e.target.selectedOptions[0].dataset.note; briefNote(); }
    if (e.target.id === "chisceglie") { askLabel(e.target); }
  });
  // A page that comes back with a choice of before the click (the browser keeps the menus): the button goes with it.
  window.addEventListener("pageshow", function () { askLabel(document.getElementById("chisceglie")); });
  // A choice that was not saved is not left on the screen: the menu goes back to the saved one, and the line says so.
  // Unless nobody knows which one is saved: a choice whose answer never came may have arrived.
  var unsure = {};
  document.addEventListener("htmx:sendAbort", function (e) { if (e.detail && e.detail.elt && FORMS_OF.hasOwnProperty(e.detail.elt.id)) { unsure[e.detail.elt.id] = true; } });
  document.addEventListener("htmx:afterSwap", function (e) {
    if (!e.target || !FORMS_OF.hasOwnProperty(e.target.id)) { return; }
    delete unsure[e.target.id];
    if (e.target.id === "scelta-form") { askLabel(e.target.querySelector("#chisceglie")); } // what is saved now, which may not be what was asked
  });
  ["htmx:sendError", "htmx:timeout", "htmx:responseError"].forEach(function (n) {
    document.addEventListener(n, function (e) {
      var form = e.detail && e.detail.elt;
      if (!form || !FORMS_OF.hasOwnProperty(form.id) || !form.isConnected) { return; }
      var note = document.getElementById(FORMS_OF[form.id]);
      unsure[form.id] = unsure[form.id] || n === "htmx:timeout";
      if (!unsure[form.id]) {
        form.reset();
        // The button and the sentence under it («La release la scegli tu…») go back with the menu.
        var seasons = form.id === "scelta-form" && document.getElementById("stagioni");
        if (form.id === "scelta-form") { askLabel(form.querySelector("#chisceglie")); }
        if (seasons && seasons.hasAttribute("hx-get")) { window.htmx.trigger(seasons, "change"); }
      }
      if (note) { if (form.id === "qualita-form") { clearTimeout(briefTimer); } note.textContent = unsure[form.id] ? "La linea è caduta: ricarica la pagina per vedere quale scelta è salvata." : "Scelta non salvata: resta quella di prima. Riprova."; }
    });
  });
  // With a request the line is there for a moment, to confirm, and then in «Dettagli» (data-brief, message 662).
  var briefTimer = null;
  function briefNote() {
    var note = document.getElementById("qualita-nota");
    if (!note || !note.hasAttribute("data-brief") || !note.textContent) { return; }
    clearTimeout(briefTimer);
    briefTimer = setTimeout(function () {
      var now = document.getElementById("qualita-nota");
      if (now) { now.textContent = ""; }
    }, 6000);
  }
  document.addEventListener("htmx:afterSwap", function (e) {
    if (e.target && e.target.id === "qualita-form") { briefNote(); }
  });

  // «Dettagli», beside the status of a request: Escape, × and a click outside close it. Its part of the page refreshes
  // itself: when its text changes the box stays open and the focus where it was (message 662).
  (function () {
    var kept = null;
    function box() { return document.getElementById("dettagli"); }
    function stops(d) { return Array.prototype.slice.call(d.querySelectorAll("summary, button, a")); }
    function ready(d) { d.querySelector("[data-details-close]").hidden = false; }
    function close(d, back) {
      d.open = false;
      if (back) { d.querySelector("summary").focus(); }
    }
    document.addEventListener("toggle", function (e) { if (e.target.id === "dettagli" && e.target.open) { ready(e.target); } }, true);
    document.addEventListener("click", function (e) {
      var d = box();
      if (!d || !d.open) { return; }
      if (e.target.closest && e.target.closest("[data-details-close]")) { close(d, true); } else if (!d.contains(e.target)) { close(d, false); }
    }, true);
    document.addEventListener("keydown", function (e) {
      var d = box();
      if (e.key !== "Escape" || !d || !d.open || document.querySelector("dialog[open]")) { return; }
      e.preventDefault();
      close(d, true);
    });
    document.addEventListener("htmx:beforeSwap", function () {
      var d = box();
      kept = d && d.open ? { node: d, at: stops(d).indexOf(document.activeElement) } : null;
    });
    document.addEventListener("htmx:afterSwap", function () {
      var d = box(), was = kept;
      kept = null;
      if (!was || !d || d === was.node) { return; }
      d.open = true;
      ready(d);
      var s = stops(d);
      if (was.at >= 0) { (s[was.at] || s[0]).focus({ preventScroll: true }); }
    });
  })();

  // The arrows of a row (a mouse on a wide screen): they move a whole page of
  // elements, are off at the ends, and are shown only when the row overflows.
  // With a finger a row of filters has them at every width (message 684): app.css gives it --arrow, the width that the arrow takes.
  var fine = window.matchMedia && window.matchMedia("(min-width: 701px) and (hover: hover) and (pointer: fine)");
  function px(el, name) { return parseFloat(getComputedStyle(el).getPropertyValue(name)) || 0; }
  // A row of filters changes also without a swap: the numbers in the chips of Download grow, a font arrives.
  var chipSizes = window.ResizeObserver && new ResizeObserver(function (entries) {
    var seen = [];
    entries.forEach(function (x) {
      var wrap = x.target.closest(".rowwrap");
      if (wrap && seen.indexOf(wrap) < 0) { seen.push(wrap); updateArrows(wrap); }
    });
  });
  function updateArrows(wrap) {
    var row = wrap.querySelector(".row, .genrechips");
    if (!row) { return; }
    var scrollable = row.scrollWidth > row.clientWidth + 2;
    var over = scrollable && ((fine && fine.matches) || px(wrap, "--arrow") > 0);
    wrap.classList.toggle("more-left", scrollable && row.scrollLeft > 1);
    wrap.classList.toggle("more-right", scrollable && row.scrollLeft + row.clientWidth < row.scrollWidth - 2);
    // An arrow is there only when there is something to go to: no left arrow over the first element at the start, no right one at the end.
    var focused = document.activeElement;
    wrap.querySelectorAll(".rowarrow").forEach(function (b) {
      var dir = Number(b.getAttribute("data-scroll"));
      var done = dir < 0 ? row.scrollLeft <= 1 : row.scrollLeft + row.clientWidth >= row.scrollWidth - 2;
      b.hidden = !over || done;
    });
    if (focused && focused.classList && focused.classList.contains("rowarrow") && focused.hidden) { // the focus does not fall to the page: it goes to the arrow that is left
      var other = wrap.querySelector(".rowarrow:not([hidden])");
      if (other) { other.focus(); }
    }
  }
  // The penumbra of a row: where an element is dim, the ring of its focus would be too. An element that the keyboard brings in there is moved out,
  // so that it is seen whole: out of the fade on the left (the margin of the page and a bit) and out of what peeks out on the right.
  document.addEventListener("focusin", function (e) {
    var item = e.target.closest && e.target.closest(".row > li, .genrechips > li");
    var row = item && item.parentNode;
    var wrap = row && row.closest(".rowwrap");
    if (!wrap) { return; }
    var phone = window.matchMedia && window.matchMedia("(max-width: 700px)").matches;
    var arrow = px(wrap, "--arrow"); // with a finger the fade of the filters ends before the arrow
    var padL = parseFloat(getComputedStyle(row).paddingLeft) || 0;
    var fadeL = arrow ? arrow + px(wrap, "--fade") : phone ? 56 : padL + 24;
    var fadeR = arrow ? arrow + px(wrap, "--fade") : phone ? 56 : (row.classList.contains("row") ? item.offsetWidth * 0.4 : 56);
    var r = row.getBoundingClientRect(), b = item.getBoundingClientRect();
    var by = 0;
    if (wrap.classList.contains("more-left") && b.left < r.left + fadeL) { by = b.left - (r.left + fadeL); }
    else if (wrap.classList.contains("more-right") && b.right > r.right - fadeR) { by = b.right - (r.right - fadeR); }
    if (by && arrow && b.width > r.width - fadeL - fadeR) { // too wide for the clear part: in the middle between the two arrows, never under one
      by = b.left - (r.left + Math.max(arrow, (r.width - b.width) / 2));
    }
    if (by) {
      var calm = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      row.scrollBy({ left: by, behavior: calm ? "auto" : "smooth" });
    }
  });
  // The width of the window without the scroll bar of the page: the rows go to the edge of what is seen, not to 100vw (which is wider by the bar).
  function setVW() { document.documentElement.style.setProperty("--vw", document.documentElement.clientWidth + "px"); }
  setVW();
  window.addEventListener("resize", setVW);
  function updateAllArrows() {
    document.querySelectorAll(".rowwrap").forEach(function (wrap) {
      updateArrows(wrap);
      if (chipSizes) { wrap.querySelectorAll(".genrechips, .genrechips > li").forEach(function (el) { chipSizes.observe(el); }); }
    });
  }
  // How far an arrow of the filters goes with a finger: the first chip that is not seen whole becomes the first one that is, so that none is skipped.
  // Up to the middle of the fade (edge) a chip is read. One wider than what is between the two edges goes by as much as that.
  function chipStep(row, dir, edge) {
    var r = row.getBoundingClientRect(), from = r.left + edge, to = r.right - edge, by = 0;
    var chips = Array.prototype.slice.call(row.children).map(function (li) { return li.getBoundingClientRect(); });
    if (dir > 0) {
      chips.some(function (b) { by = b.left - from; return b.right > to + 1; });
    } else {
      chips.reverse().some(function (b) { by = b.right - to; return b.left < from - 1; });
    }
    return by * dir > 1 ? by : dir * Math.max(edge, to - from);
  }
  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest(".rowarrow");
    if (!b) { return; }
    var row = document.getElementById(b.getAttribute("aria-controls"));
    if (!row) { return; }
    var dir = Number(b.getAttribute("data-scroll")), arrow = px(b.parentNode, "--arrow");
    var by = arrow ? chipStep(row, dir, arrow + px(b.parentNode, "--fade") / 2) : dir * Math.round(row.clientWidth * 0.8); // most of what is seen, and the row stays where it lands
    var calm = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    row.scrollBy({ left: by, behavior: calm ? "auto" : "smooth" });
  });
  document.addEventListener("scroll", function (e) {
    var wrap = e.target.classList && (e.target.classList.contains("row") || e.target.classList.contains("genrechips")) && e.target.closest(".rowwrap");
    if (wrap) { updateArrows(wrap); }
  }, true);
  window.addEventListener("resize", function () { updateAllArrows(); });
  document.addEventListener("DOMContentLoaded", function () { updateAllArrows(); });
  document.addEventListener("htmx:afterSwap", function () { updateAllArrows(); }); // the new row has no fade and no arrow of its own: at once, or it blinks at every refresh
  document.addEventListener("htmx:afterSettle", function () { updateAllArrows(); });
  window.addEventListener("load", function () { updateAllArrows(); });

  // The row of a season opens the list of its episodes (a details in the row
  // below, D50; message 670). The server writes the season as text; here it
  // becomes a button, which follows the state of the list, also after the panel
  // refreshes itself (the list is kept as it was). One list at a time.
  function syncFolds() {
    document.querySelectorAll("tr[data-fold]").forEach(function (tr) {
      var cell = tr.cells[0], id = tr.getAttribute("data-fold");
      var d = document.getElementById(id);
      var b = cell.querySelector(".epfold");
      if (!b) {
        var words = document.createElement("span");
        b = document.createElement("button");
        b.type = "button";
        b.className = "epfold";
        b.setAttribute("aria-controls", id);
        if (!cell.querySelector(".sr")) { b.setAttribute("aria-label", "stagione " + cell.textContent); } // a number alone says nothing
        while (cell.firstChild) { words.appendChild(cell.firstChild); }
        b.appendChild(words);
        cell.appendChild(b);
      }
      b.setAttribute("aria-expanded", d && d.open ? "true" : "false");
    });
  }
  // The rest of the row opens it too, for who points. Not what has something of its own to do («Elimina»,
  // «Risolvi…»), not a press that began there or in another row, and not the end of a selection.
  var foldDown = null;
  document.addEventListener("pointerdown", function (e) { foldDown = e.target; }, true);
  document.addEventListener("click", function (e) {
    var tr = e.target.closest && e.target.closest("tr[data-fold]"), b = tr && tr.querySelector(".epfold");
    if (!b || e.defaultPrevented) { return; }
    if (!b.contains(e.target)) {
      var other = function (n) { var c = n && n.closest && n.closest("a, button, input, select, label"); return c && c !== b; };
      var sel = window.getSelection();
      if (other(e.target) || other(foldDown) || (sel && !sel.isCollapsed && sel.containsNode(tr, true))) { return; }
    }
    var d = document.getElementById(b.getAttribute("aria-controls"));
    if (d) { d.open = !d.open; }
  });
  // The panel refreshes itself under who uses the keyboard: the focus on a season, or in its list, stays there.
  var foldFocus = null;
  document.addEventListener("htmx:beforeSwap", function () {
    var a = document.activeElement;
    foldFocus = a && a.closest && a.closest(".epfold, details.seasonfold, details.openseason, tr[data-fold] a") ? a : null;
  });
  function refocusFold() {
    var a = foldFocus;
    foldFocus = null;
    if (!a || (document.activeElement && document.activeElement !== document.body)) { return; }
    if (!a.isConnected && a.classList.contains("epfold")) { a = document.querySelector('.epfold[aria-controls="' + a.getAttribute("aria-controls") + '"]'); }
    if (a && !a.isConnected && a.matches("tr a")) { a = document.querySelector('tr[data-fold] a[href="' + CSS.escape(a.getAttribute("href")) + '"]'); }
    if (a && a.isConnected) { a.focus({ preventScroll: true }); }
  }
  document.addEventListener("toggle", function (e) {
    var d = e.target;
    if (d.open && d.matches && d.matches("details.openseason, details.seasonfold")) {
      var table = d.closest("table");
      if (table) {
        table.querySelectorAll("details.openseason[open], details.seasonfold[open]").forEach(function (o) { if (o !== d) { o.open = false; } });
      }
    }
    syncFolds();
  }, true);
  document.addEventListener("htmx:afterSettle", syncFolds);
  // Also right after the swap, before the browser paints: waiting for the settle (20 ms) showed the plain text of
  // the season for a frame or more, and the column changed width at every refresh of the table.
  document.addEventListener("htmx:afterSwap", syncFolds);
  document.addEventListener("htmx:afterSwap", refocusFold);
  document.addEventListener("DOMContentLoaded", syncFolds);

  // The trailer: a window over the page with a preview. The player of YouTube
  // (youtube-nocookie.com, the only site the CSP lets the page frame) is made
  // only when play is pressed, and taken away when the window closes. Without
  // <dialog>, or if the video cannot be embedded, the link to YouTube is there.
  var EMBED = "https://www.youtube-nocookie.com";
  function trailerDialog() { return document.getElementById("trailer"); }
  function trailerReset(dlg) {
    var box = document.getElementById("trailer-box");
    if (box && dlg.__preview) { box.innerHTML = ""; box.appendChild(dlg.__preview); }
    var note = document.getElementById("trailer-note");
    if (note && dlg.__note) { note.textContent = ""; note.appendChild(dlg.__note); }
  }
  function trailerFallback(dlg) {
    var box = document.getElementById("trailer-box");
    if (!box) { return; }
    box.innerHTML = "";
    var p = document.createElement("p");
    p.className = "notice";
    p.textContent = "Questo video non si può guardare qui. ";
    var a = document.createElement("a");
    a.href = dlg.getAttribute("data-link");
    a.target = "_blank";
    a.rel = "noopener noreferrer";
    a.textContent = "Guardalo su YouTube";
    p.appendChild(a);
    box.appendChild(p);
  }
  document.addEventListener("click", function (e) {
    var t = e.target.closest && e.target.closest("[data-trailer], [data-trailer-play], [data-trailer-close]");
    var dlg = trailerDialog();
    if (!t || !dlg || typeof dlg.showModal !== "function") { return; }
    if (t.hasAttribute("data-trailer")) {
      e.preventDefault();
      var box = document.getElementById("trailer-box");
      var note = document.getElementById("trailer-note");
      dlg.__preview = dlg.__preview || (box && box.firstElementChild);
      dlg.__note = dlg.__note || (note && note.firstElementChild);
      dlg.showModal();
    } else if (t.hasAttribute("data-trailer-close")) {
      dlg.close();
    } else if (t.hasAttribute("data-trailer-play")) {
      var key = dlg.getAttribute("data-key");
      var frame = document.createElement("iframe");
      frame.src = EMBED + "/embed/" + encodeURIComponent(key) + "?autoplay=1&rel=0&enablejsapi=1";
      frame.title = "Trailer";
      frame.allow = "autoplay; encrypted-media; picture-in-picture; fullscreen";
      frame.setAttribute("allowfullscreen", "");
      frame.referrerPolicy = "strict-origin-when-cross-origin";
      frame.setAttribute("sandbox", "allow-scripts allow-same-origin allow-presentation allow-popups allow-popups-to-escape-sandbox");
      // YouTube says when a video cannot be embedded, if it is asked to listen.
      frame.addEventListener("load", function () {
        try { frame.contentWindow.postMessage(JSON.stringify({ event: "listening", id: 1, channel: "widget" }), EMBED); } catch (err) { /* the link is below */ }
      });
      var boxEl = document.getElementById("trailer-box");
      boxEl.innerHTML = "";
      boxEl.appendChild(frame);
    }
  });
  window.addEventListener("message", function (e) {
    if (e.origin !== EMBED) { return; }
    var dlg = trailerDialog();
    if (!dlg) { return; }
    var data;
    try { data = typeof e.data === "string" ? JSON.parse(e.data) : e.data; } catch (err) { return; }
    if (data && data.event === "onError") { trailerFallback(dlg); }
  });
  var onDark = false; // a click that also began on the dark around the window
  document.addEventListener("pointerdown", function (e) { onDark = e.target === trailerDialog(); }, true);
  document.addEventListener("click", function (e) {
    // a click on the dark around the window closes it; its edge is dlg too, and
    // so is where a drag that began inside ends
    var dlg = trailerDialog();
    if (!dlg || e.target !== dlg || !onDark) { return; }
    var r = dlg.getBoundingClientRect();
    if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) { dlg.close(); }
  });
  document.addEventListener("close", function (e) {
    if (e.target && e.target.id === "trailer") { trailerReset(e.target); }
  }, true);

  // The three choices of the form of the seasons («Tutte le stagioni», «Solo
  // l'ultima», «Scelgo io») are radios: they need this script to set the boxes
  // of the list, so they are hidden until the script shows them. The boxes are
  // the real fields (the server reads the seasons from them): touching one
  // moves the choice to «Scelgo io».
  function seasonBoxes(form) { return form.querySelectorAll("input[name=stagione]"); }
  function modeRadio(form, mode) { return form.querySelector("input[data-mode=" + mode + "]"); }
  // The boxes that need this script show when it is there, also on a form that htmx swaps in.
  function showSeasonTools() {
    document.querySelectorAll("input[data-mode]").forEach(function (r) {
      r.closest("label").hidden = false;
    });
  }
  document.addEventListener("htmx:afterSettle", showSeasonTools);
  document.addEventListener("DOMContentLoaded", function () {
    showSeasonTools();
  });
  // (In the capture phase: the boxes must be set before htmx, which listens
  // on the form, reads them to ask for the summary.)
  document.addEventListener("change", function (e) {
    var t = e.target;
    var form = t.closest && t.closest("form");
    if (!form || !t.matches) { return; }
    if (t.matches("input[data-mode]")) {
      var mode = t.getAttribute("data-mode");
      var list = form.querySelector("details.seasonlist");
      if (mode === "all") {
        seasonBoxes(form).forEach(function (b) { b.checked = true; });
      } else if (mode === "last") {
        var n = t.getAttribute("data-lastseason");
        seasonBoxes(form).forEach(function (b) { b.checked = b.value === n; });
      }
      // «Scelgo io» opens the list, the other two close it (the boxes follow the choice).
      if (list) { list.open = mode === "pick"; }
    } else if (t.matches("input[name=stagione]")) {
      var pick = modeRadio(form, "pick");
      if (pick) { pick.checked = true; }
    }
  }, true);

  // The search field is a combobox: the suggestions under it are a listbox
  // that the arrows walk (the focus stays in the field, aria-activedescendant
  // says which option is the current one), Enter opens it, Esc closes. Without
  // a current option Enter sends the form, to the complete results. The mouse
  // does the same: pointing at an option makes it the current one, a click opens it.
  var active = -1;
  function comboOptions() {
    var box = document.getElementById("suggerimenti");
    return box ? Array.prototype.slice.call(box.querySelectorAll("[role=option]")) : [];
  }
  function setActive(i) {
    var input = searchBox();
    var opts = comboOptions();
    active = i < 0 || i >= opts.length ? -1 : i;
    opts.forEach(function (o, n) {
      var on = n === active;
      o.setAttribute("aria-selected", on ? "true" : "false");
      o.classList.toggle("active", on);
    });
    if (!input) { return; }
    if (active >= 0) {
      input.setAttribute("aria-activedescendant", opts[active].id);
      if (opts[active].scrollIntoView) { opts[active].scrollIntoView({ block: "nearest" }); }
    } else {
      input.removeAttribute("aria-activedescendant");
    }
  }
  // syncCombo is called when the suggestions change: new ones (htmx swapped
  // them in) or none (they were closed).
  function syncCombo() {
    var input = searchBox();
    if (!input) { return; }
    var n = comboOptions().length;
    input.setAttribute("aria-expanded", n > 0 ? "true" : "false");
    setActive(-1);
    var status = document.getElementById("sug-status");
    if (status) {
      var empty = document.querySelector("#suggerimenti .suggest-empty");
      status.textContent = n > 0 ? (n + (n === 1 ? " suggerimento" : " suggerimenti") + ", usa le frecce su e giù") : (empty ? "Nessun risultato" : "");
    }
  }
  // comboKey handles the keys of the combobox; true when it took the key.
  function comboKey(e) {
    var opts = comboOptions();
    switch (e.key) {
    case "ArrowDown":
      if (!opts.length) { return false; }
      e.preventDefault();
      setActive(active + 1 >= opts.length ? 0 : active + 1);
      return true;
    case "ArrowUp":
      if (!opts.length) { return false; }
      e.preventDefault();
      setActive(active <= 0 ? opts.length - 1 : active - 1);
      return true;
    case "Enter":
      if (active < 0 || !opts[active]) { return false; } // the form is sent: the complete results
      var link = opts[active].querySelector("a");
      if (!link) { return false; }
      e.preventDefault();
      link.click();
      return true;
    case "Escape":
      if (opts.length) { e.preventDefault(); } // closes the list; a search field would also empty itself
      closeSuggestions();
      return true;
    }
    return false;
  }
  document.addEventListener("htmx:afterSwap", function (e) {
    if (e.detail && e.detail.target && e.detail.target.id === "suggerimenti") { syncCombo(); }
  });
  document.addEventListener("mousemove", function (e) {
    var opt = e.target.closest && e.target.closest("#suggerimenti [role=option]");
    if (opt) { setActive(comboOptions().indexOf(opt)); }
  });
  document.addEventListener("mouseout", function (e) {
    if (e.target.closest && e.target.closest("#suggerimenti [role=option]") && !(e.relatedTarget && e.relatedTarget.closest && e.relatedTarget.closest("#suggerimenti"))) { setActive(-1); }
  });

  function closeSuggestions() {
    var box = document.getElementById("suggerimenti");
    if (box) { box.innerHTML = ""; }
    syncCombo();
  }
  document.addEventListener("click", function (e) {
    if (!e.target.closest || !e.target.closest(".search")) { closeSuggestions(); }
  });

  // The gear menu of the header: a button that opens a list of links. Enter,
  // Space and the arrows open it, the arrows move, Home and End jump, Escape
  // closes it and gives the focus back to the button.
  (function () {
    var btn = document.getElementById("gear-btn");
    var menu = document.getElementById("gear-menu");
    if (!btn || !menu) { return; }
    // the items on the screen only: «Cerca torrent» is hidden above 480 px
    function items() { return Array.prototype.slice.call(menu.querySelectorAll("a[role=menuitem]")).filter(function (a) { return a.getClientRects().length > 0; }); }
    function isOpen() { return !menu.hidden; }
    function open(focusIndex) {
      menu.hidden = false;
      btn.setAttribute("aria-expanded", "true");
      var list = items();
      if (focusIndex !== undefined && list.length) { list[(focusIndex + list.length) % list.length].focus(); }
    }
    function close(back) {
      menu.hidden = true;
      btn.setAttribute("aria-expanded", "false");
      if (back) { btn.focus(); }
    }
    btn.addEventListener("click", function () { if (isOpen()) { close(false); } else { open(); } });
    btn.addEventListener("keydown", function (e) {
      if (e.key === "ArrowDown") { e.preventDefault(); open(0); }
      else if (e.key === "ArrowUp") { e.preventDefault(); open(-1); }
      else if (e.key === "Escape" && isOpen()) { e.preventDefault(); close(true); }
    });
    menu.addEventListener("keydown", function (e) {
      var list = items();
      var at = list.indexOf(document.activeElement);
      switch (e.key) {
      case "ArrowDown": e.preventDefault(); list[(at + 1) % list.length].focus(); break;
      case "ArrowUp": e.preventDefault(); list[(at - 1 + list.length) % list.length].focus(); break;
      case "Home": e.preventDefault(); list[0].focus(); break;
      case "End": e.preventDefault(); list[list.length - 1].focus(); break;
      case "Escape": e.preventDefault(); close(true); break;
      case "Tab": close(false); break;
      }
    });
    document.addEventListener("click", function (e) {
      if (isOpen() && !e.target.closest(".gear")) { close(false); }
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && isOpen() && !menu.contains(document.activeElement) && document.activeElement !== btn) { close(false); }
    });
  })();

  // The hero of the home turns through its titles. The first is in the page;
  // the others are in <template>s and are made real one at a time, with their
  // picture already loaded, so that the fade shows a picture and not a hole.
  // It does not turn while the pointer or the focus is on it, while the tab is
  // hidden, while a window (the trailer) is open, after the pause button, or
  // at all with prefers-reduced-motion (the dots still work).
  var heroState = null;
  var reduceMotion = window.matchMedia ? window.matchMedia("(prefers-reduced-motion: reduce)") : { matches: false };

  function heroPick(slide) {
    // the picture the browser would take from <picture>, for a preload
    var img = slide.querySelector("img");
    var sources = slide.querySelectorAll("source");
    for (var k = 0; k < sources.length; k++) {
      if (!sources[k].media || (window.matchMedia && window.matchMedia(sources[k].media).matches)) { return sources[k].getAttribute("srcset"); }
    }
    return img ? img.getAttribute("src") : "";
  }
  function heroLoad(n) {
    // makes the slide n ready: a copy of its markup and its picture in the cache
    var st = heroState;
    if (st.ready[n]) { return st.ready[n]; }
    var el = st.sources[n].cloneNode(true);
    var done = new Promise(function (resolve) {
      var url = heroPick(el);
      if (!url) { resolve(true); return; }
      var pre = new Image();
      var timer = setTimeout(function () { resolve(false); }, 8000);
      pre.onload = function () { clearTimeout(timer); resolve(true); };
      pre.onerror = function () { clearTimeout(timer); resolve(false); };
      pre.src = url;
    });
    st.ready[n] = { el: el, loaded: done };
    return st.ready[n];
  }
  function heroShow(n) {
    var st = heroState;
    if (n === st.at || st.busy) { return; }
    st.busy = true;
    var item = heroLoad(n);
    item.loaded.then(function (ok) {
      st.busy = false;
      if (!ok) { st.broken[n] = true; heroArm(); return; }
      var box = st.hero.querySelector(".heroslides");
      var old = box.querySelector(".heroslide.on");
      var next = item.el;
      delete st.ready[n];
      next.classList.remove("on");
      // two windows of the trailer would have the same id
      if (old) {
        var dlg = old.querySelector("dialog");
        if (dlg) { dlg.remove(); }
        old.setAttribute("inert", "");
        old.classList.remove("on");
        setTimeout(function () { old.remove(); }, 1200);
      }
      box.appendChild(next);
      void next.offsetWidth; // the start of the fade
      next.classList.add("on");
      st.at = n;
      st.hero.querySelectorAll("[data-hero-go]").forEach(function (b, k) {
        if (k === n) { b.setAttribute("aria-current", "true"); } else { b.removeAttribute("aria-current"); }
      });
      heroArm();
      // the next one is made ready now, a little later
      setTimeout(function () { if (heroState === st && st.sources.length > 1) { heroLoad(heroNext(st.at)); } }, 1500);
    });
  }
  function heroNext(from) {
    var st = heroState;
    for (var k = 1; k <= st.sources.length; k++) {
      var n = (from + k) % st.sources.length;
      if (!st.broken[n]) { return n; }
    }
    return from;
  }
  function heroCanTurn() {
    var st = heroState;
    return !st.paused && !st.hover && !st.focus && !document.hidden && !reduceMotion.matches && !document.querySelector("dialog[open]");
  }
  function heroArm() {
    var st = heroState;
    clearTimeout(st.timer);
    if (!st || !document.body.contains(st.hero)) { return; }
    if (!heroCanTurn()) { return; }
    st.timer = setTimeout(function () {
      if (!document.body.contains(st.hero)) { return; }
      if (!heroCanTurn()) { heroArm(); return; }
      heroShow(heroNext(st.at));
    }, st.ms);
  }
  function heroLive(on) {
    var box = heroState.hero.querySelector(".heroslides");
    if (box) { box.setAttribute("aria-live", on ? "polite" : "off"); }
  }
  function heroInit() {
    var hero = document.getElementById("hero");
    if (!hero || !hero.hasAttribute("data-hero") || hero.__heroInit) { return; }
    hero.__heroInit = true;
    var first = hero.querySelector(".heroslide");
    var tpls = hero.querySelectorAll("template[data-hero-next]");
    var controls = hero.querySelector(".herocontrols");
    if (!first || !tpls.length || !controls) { return; }
    var sources = [first.cloneNode(true)];
    tpls.forEach(function (t) { sources.push(t.content.firstElementChild); });
    heroState = { hero: hero, sources: sources, ready: {}, broken: {}, at: 0, busy: false, paused: false, hover: false, focus: false, timer: null, ms: parseInt(hero.getAttribute("data-hero-ms"), 10) || 9000 };
    controls.hidden = false;
    var pause = controls.querySelector("[data-hero-pause]");
    if (reduceMotion.matches && pause) { pause.hidden = true; }
    hero.addEventListener("mouseenter", function () { heroState.hover = true; heroArm(); });
    hero.addEventListener("mouseleave", function () { heroState.hover = false; heroArm(); });
    hero.addEventListener("focusin", function () { heroState.focus = true; heroArm(); });
    hero.addEventListener("focusout", function (e) {
      if (!e.relatedTarget || !hero.contains(e.relatedTarget)) { heroState.focus = false; heroArm(); }
    });
    hero.addEventListener("click", function (e) {
      var go = e.target.closest && e.target.closest("[data-hero-go]");
      var ps = e.target.closest && e.target.closest("[data-hero-pause]");
      if (go) {
        heroLive(true);
        heroShow(parseInt(go.getAttribute("data-hero-go"), 10));
      } else if (ps) {
        heroState.paused = !heroState.paused;
        ps.setAttribute("aria-pressed", heroState.paused ? "true" : "false");
        ps.setAttribute("aria-label", heroState.paused ? "Riprendi la rotazione dei titoli" : "Ferma la rotazione dei titoli");
        heroLive(heroState.paused);
        heroArm();
      }
    });
    document.addEventListener("visibilitychange", function () { if (heroState && heroState.hero === hero) { heroArm(); } });
    document.addEventListener("close", function () { if (heroState && heroState.hero === hero) { heroArm(); } }, true);
    if (reduceMotion.addEventListener) { reduceMotion.addEventListener("change", function () { if (heroState && heroState.hero === hero) { heroArm(); } }); }
    // the first picture is loaded: the next is made ready after a pause
    setTimeout(function () { if (heroState && heroState.hero === hero) { heroLoad(heroNext(0)); heroArm(); } }, 1500);
  }
  document.addEventListener("DOMContentLoaded", heroInit);
  document.addEventListener("htmx:afterSettle", heroInit);

  // On the page of Esplora the genre that is chosen is brought into view in the row that scrolls. Not again at every refresh, where the row
  // keeps the place it was scrolled to («Cerca torrent»): there only when another one is chosen.
  var shownChip = {};
  function showCurrentGenre() {
    var cur = document.querySelector(".genrechips [aria-current]");
    if (!cur) { return; }
    var box = cur.closest(".genrechips");
    if (box && box.classList.contains("rowscroll")) {
      if (shownChip[box.id] === cur.getAttribute("href")) { return; }
      shownChip[box.id] = cur.getAttribute("href");
    }
    if (box && box.scrollWidth > box.clientWidth) { box.scrollLeft = cur.offsetLeft - (box.clientWidth - cur.offsetWidth) / 2; }
  }
  document.addEventListener("DOMContentLoaded", showCurrentGenre);
  document.addEventListener("htmx:afterSettle", showCurrentGenre);

  // The pages of Esplora fill the screen: the server sends the first titles as always, and when the grid does not reach the
  // bottom of the window the script asks again for whole rows (columns, rows of a screen and titles in the address; the
  // server reads the pages of TMDB it needs). It only adds, never removes: on a resize it asks for more if the window grew.
  function fillExplore() {
    var box = document.getElementById("risultati");
    var base = box && box.getAttribute("data-fill");
    if (!base || box.getAttribute("data-more") !== "1" || !window.htmx) { return; }
    var grid = box.querySelector(".grid");
    if (!grid || !grid.children.length) { return; }
    var style = getComputedStyle(grid);
    var cols = style.gridTemplateColumns.split(" ").filter(Boolean).length;
    var rowH = grid.children[0].getBoundingClientRect().height + (parseFloat(style.rowGap) || 0);
    if (!cols || !(rowH > 0)) { return; }
    var top = grid.getBoundingClientRect().top + window.pageYOffset;
    var perScreen = Math.max(1, Math.floor(window.innerHeight / rowH));
    var toFill = Math.max(0, Math.ceil((window.innerHeight - top) / rowH));
    var want = cols * (toFill + 1); // a row more than the screen has room for
    var loaded = Number(box.getAttribute("data-loaded")) || 0;
    var asked = Number(box.getAttribute("data-asked")) || 0;
    if (want <= loaded || want <= asked) { return; }
    var target = document.getElementById("esplora-app") ? "#esplora-app" : "#risultati";
    window.htmx.ajax("GET", base + (base.indexOf("?") < 0 ? "?" : "&") + "colonne=" + cols + "&righe=" + perScreen + "&titoli=" + want,
      { target: target, select: target, swap: "outerHTML" });
  }
  var fillTimer = 0;
  document.addEventListener("DOMContentLoaded", fillExplore);
  document.addEventListener("htmx:afterSettle", fillExplore);
  window.addEventListener("resize", function () { clearTimeout(fillTimer); fillTimer = setTimeout(fillExplore, 300); });

  // Film | Serie is not swapped with the page: after a swap its mark is moved to the kind the page shows
  // (the mark slides, it is a transition of the CSS), and the arrows left and right choose.
  function syncSeg() {
    var app = document.getElementById("esplora-app");
    var seg = document.querySelector("[data-seg]");
    if (!app || !seg) { return; }
    var kind = app.getAttribute("data-kind");
    seg.setAttribute("data-kind", kind);
    seg.querySelectorAll(".segbtn").forEach(function (a, i) {
      if ((i === 1) === (kind === "serie")) { a.setAttribute("aria-current", "true"); } else { a.removeAttribute("aria-current"); }
    });
  }
  document.addEventListener("htmx:afterSettle", syncSeg);
  document.addEventListener("keydown", function (e) {
    var a = e.target.closest && e.target.closest("[data-seg] .segbtn");
    if (!a || (e.key !== "ArrowLeft" && e.key !== "ArrowRight")) { return; }
    var links = a.parentNode.querySelectorAll(".segbtn");
    var to = links[e.key === "ArrowRight" ? 1 : 0];
    e.preventDefault();
    if (to !== a) { to.click(); }
    to.focus();
  });
  // The notice of a lost connection: shown while the server does not answer,
  // for the refresh of the Download section and for htmx on every page. Not
  // answering is no answer at all, an answer that does not come in time (the
  // parts that refresh themselves wait 10 s, hx-request), or a 502, 503 or
  // 504 that is not ours: a reverse proxy in front of a server that is down.
  // Ours always come with HX-Retarget (failWith), to show their message, or,
  // the list of «Usa questa» that could not have a file (502, a whole page for
  // the body), with HX-Replace-Url (R23).
  var down = false;
  var linkDown = window.eminenzaLinkDown = function (on) {
    if (on === down) { return; }
    down = on;
    var el = document.getElementById("linkdown");
    if (el) { el.hidden = !on; }
  };
  function gatewayError(xhr) {
    return !!xhr && (xhr.status === 502 || xhr.status === 503 || xhr.status === 504) && !xhr.getResponseHeader("HX-Retarget") && !xhr.getResponseHeader("HX-Replace-Url");
  }
  document.addEventListener("htmx:sendError", function () { linkDown(true); });
  document.addEventListener("htmx:timeout", function () { linkDown(true); });
  document.addEventListener("htmx:beforeSwap", function (e) {
    // The page of the proxy never takes the place of what is on the screen.
    if (e.detail && gatewayError(e.detail.xhr)) { e.detail.shouldSwap = false; }
  });
  document.addEventListener("htmx:afterRequest", function (e) {
    var xhr = e.detail && e.detail.xhr;
    if (!xhr || xhr.status === 0) { return; }
    linkDown(gatewayError(xhr));
  });

  // «Usa questa»: while the file of the release is fetched, the amber notice
  // in place of the errors counts down from the limit the server gives
  // (data-limite, INDEXER_TIMEOUT), then says to wait a moment more (the
  // server waits 15 s longer). The button of that form is off; another
  // click, on any release, starts again. The form is sent by htmx (R23), so
  // that the page stays alive while the server works: Safari did not count
  // while a native form was being posted. The page that comes back (the plan,
  // or the list with the red notice) takes the place of the body; an error
  // that is a fragment takes the place of the notice (failWith). Without
  // htmx the form is posted as always.
  var chooseTimer = null, chooseForm = null;
  function chooseOff() {
    clearInterval(chooseTimer);
    chooseForm = null;
    var box = document.getElementById("avvisi");
    if (box && box.querySelector(".notice.wait")) { box.replaceChildren(); }
    document.querySelectorAll("form.scegli button[data-attesa]").forEach(function (b) {
      b.disabled = false;
      b.removeAttribute("data-attesa");
    });
  }
  function chooseNotice(form) {
    var box = document.getElementById("avvisi");
    if (!box) { return; }
    chooseForm = form;
    var from = form.getAttribute("data-indexer") || "l'indexer";
    var left = parseInt(form.getAttribute("data-limite"), 10) || 60;
    clearInterval(chooseTimer);
    document.querySelectorAll("form.scegli button[data-attesa]").forEach(function (b) {
      b.disabled = false;
      b.removeAttribute("data-attesa");
    });
    var btn = form.querySelector("button[type=submit]");
    if (btn) { btn.disabled = true; btn.setAttribute("data-attesa", ""); }
    var p = document.createElement("p");
    p.className = "notice wait";
    box.replaceChildren(p);
    var show = function () {
      p.textContent = "Scarico il torrent da " + from + "… " + (left > 0 ? "al massimo " + left + " s" : "ancora un momento…");
    };
    show();
    chooseTimer = setInterval(function () {
      if (left > 0) { left--; }
      show();
    }, 1000);
  }
  document.addEventListener("submit", function (e) {
    var form = e.target;
    if (form && form.matches && form.matches("form.scegli")) { chooseNotice(form); }
  });
  // The answer comes (a page for the body, or an error for the notice), the
  // request ends without one (connection lost, aborted): the count is over.
  // Only for the form that is counting: a click on another release aborts
  // the one before it (hx-sync) and starts its own count.
  ["htmx:beforeSwap", "htmx:afterRequest"].forEach(function (n) {
    document.addEventListener(n, function (e) {
      if (chooseForm && e.detail && e.detail.elt === chooseForm) { chooseOff(); }
    });
  });
  // Back to the page from the history: nothing is being fetched any more.
  window.addEventListener("pageshow", function (e) {
    if (e.persisted) { chooseOff(); }
  });
  // The page htmx takes back from its own history cache was saved while
  // counting.
  document.addEventListener("htmx:historyRestore", chooseOff);

  // «Scarica» and «Usa questa» of «Cerca torrent»: a site may take tens of seconds to give the file or the magnet, so
  // after 3 s a line under the button says what is being waited for, and from whom (message 610). It goes with the
  // answer, and from a page the browser or htmx takes back.
  var asking = null;
  function askingOff() {
    clearTimeout(asking);
    document.querySelectorAll(".asking").forEach(function (p) { p.remove(); });
  }
  function isAsk(e) { var f = e.detail && e.detail.elt; return !!f && !!f.matches && f.matches("form.scarica, form.usa"); }
  document.addEventListener("htmx:beforeSend", function (e) {
    if (!isAsk(e)) { return; }
    var form = e.detail.elt;
    askingOff();
    asking = setTimeout(function () {
      if (!form.isConnected) { return; }
      var p = document.createElement("p");
      p.className = "sub asking";
      p.setAttribute("role", "status");
      form.appendChild(p);
      var from = form.getAttribute("data-indexer");
      p.textContent = "Chiedo il file" + (from ? " a " + from : "") + "…";
    }, 3000);
  });
  document.addEventListener("htmx:afterRequest", function (e) { if (isAsk(e)) { askingOff(); } });
  window.addEventListener("pageshow", function (e) { if (e.persisted) { askingOff(); } });
  document.addEventListener("htmx:historyRestore", askingOff);

  // «Release trovate» and «Cerca torrent»: when the copies compared in the background joined some rows (the button is there),
  // the list is asked again: by the button, or by itself only while the page is out of sight, so that no row moves
  // under a finger. Back in sight the state is asked at once (hidden, the timers of the browser are slow or stopped)
  // and that one answer may still change the list by itself. Never with a form on its way.
  var posting = 0, leaving = false, listing = false, returning = false;
  function isPost(e) { return e.detail && e.detail.requestConfig && String(e.detail.requestConfig.verb).toLowerCase() !== "get"; }
  document.addEventListener("htmx:beforeSend", function (e) { if (isPost(e)) { posting++; } });
  document.addEventListener("htmx:afterRequest", function (e) { if (isPost(e) && posting > 0) { posting--; } });
  window.addEventListener("submit", function (e) { if (!e.defaultPrevented) { leaving = true; } });
  window.addEventListener("pageshow", function () { leaving = false; });
  function sameRelease(root, id) {
    return id ? Array.prototype.filter.call(root.querySelectorAll("[data-release]"), function (el) { return el.getAttribute("data-release") === id; }) : [];
  }
  // The part of the page that asks how the comparison goes; in «Cerca torrent» it stops asking when it is over.
  function comparingPart() { return document.getElementById("schede") || document.getElementById("ctcopie"); }
  function refreshList() {
    var old = document.getElementById("elenco");
    if (!old || listing || posting || leaving || old.closest(".waiting")) { return; }
    listing = true;
    fetch(old.getAttribute("data-indirizzo"), { credentials: "same-origin" }).then(function (r) {
      if (!r.ok) { throw new Error("list not read"); }
      return r.text();
    }).then(function (text) {
      var page = new DOMParser().parseFromString(text, "text/html");
      var fresh = page.getElementById("elenco");
      if (!fresh || !old.isConnected || posting || leaving || old.closest(".waiting")) { return; }
      fresh = document.importNode(fresh, true);
      // The groups that are open stay open, also joined to another row, and the first row in sight stays where it is.
      old.querySelectorAll("details.relcopies[open] [data-release]").forEach(function (li) {
        sameRelease(fresh, li.getAttribute("data-release")).forEach(function (el) {
          var row = el.closest("tr"), d = row && row.querySelector("details.relcopies");
          if (d) { d.open = true; }
        });
      });
      var first = Array.prototype.find.call(old.querySelectorAll("tbody tr"), function (tr) { return tr.getBoundingClientRect().bottom > 0; });
      var top = first ? first.getBoundingClientRect().top : 0, id = first && first.lastElementChild.getAttribute("data-release");
      var focus = old.contains(document.activeElement);
      document.querySelectorAll(".copienuove").forEach(function (p) { p.remove(); }); // before the position is put back: it is above the list
      old.replaceWith(fresh);
      window.htmx.process(fresh);
      if (first && window.scrollY > 0) {
        var now = sameRelease(fresh, id)[0];
        now = now && now.closest("tr"); // the top of the row, not of its cell: on a phone the cell is the last thing of the row
        if (now) { window.scrollBy({ left: 0, top: now.getBoundingClientRect().top - top, behavior: "instant" }); }
      }
      if (focus) { fresh.setAttribute("tabindex", "-1"); fresh.focus({ preventScroll: true }); }
      var when = document.getElementById("cercata"), newer = page.getElementById("cercata");
      if (when && newer) { when.textContent = newer.textContent; }
    }).catch(function () { /* the button stays: the next answer of the tabs, or a click, tries again */ }).then(function () { listing = false; });
  }
  function listByItself() {
    if (document.getElementById("aggiornaelenco") && (document.hidden || returning)) { refreshList(); }
  }
  document.addEventListener("click", function (e) {
    if (!e.target.closest || !e.target.closest("#aggiornaelenco") || e.ctrlKey || e.metaKey || e.shiftKey) { return; }
    e.preventDefault(); // in «Cerca torrent» it is a link, for a page with no script: before htmx sees it
    e.stopPropagation();
    refreshList();
  }, true);
  document.addEventListener("htmx:afterSettle", function (e) {
    if (!e.target || e.target.id !== "schede" && e.target.id !== "ctcopie") { return; }
    listByItself();
    returning = false;
  });
  document.addEventListener("visibilitychange", function () {
    var tabs = comparingPart();
    if (!tabs) { return; }
    returning = !document.hidden;
    listByItself();
    if (!tabs.getAttribute("hx-get")) { returning = false; }
    if (returning) { window.htmx.ajax("GET", tabs.getAttribute("hx-get"), { source: tabs, target: tabs, swap: "outerHTML" }); }
  });

  document.addEventListener("click", function (e) {
    var b = e.target.closest && e.target.closest("#demo-fail");
    if (!b) { return; }
    fetch("demo/guasto", { method: "POST", credentials: "same-origin" });
  });

})();

// The confirmations in a window (message 664), only with a mouse on a wide screen. The server is the one of the pages: this
// script asks for the page of a plan, shows what it says in a <dialog>, and sends the very form it was given. Anything it
// cannot read opens as the whole page, as without the script. The pages say what they are in a <template data-window> at their
// end: plan, done (all of it), failed (something is left) or wait (the program starts again).
(function () {
  "use strict";

  // What opens in the window: the links and the forms that only show a plan. The first one of a form is a POST too, and
  // changes nothing (the server only keeps the plan). STEPS are the forms inside a plan that lead to another plan; any
  // other form inside the window is a confirmation.
  var LINKS = /^(richieste\/\d+\/(elimina|import\/risolvi)|download\/elimina|orfani\/[^\/]+\/rimuovi|impostazioni\/riavvia)$/;
  var FORMS = /^(richieste\/\d+\/(torrent|release\/(scegli|annulla|serie)|import\/(risolvi|piano))|titolo\/(movie|tv)\/\d+\/torrent|cerca-torrent\/usa)$/;
  var STEPS = /^(richieste\/\d+|titolo\/(movie|tv)\/\d+)\/collega\/(sostituisci|subito)$/;

  var LOST = "Connessione caduta durante la conferma: può darsi che sia arrivata lo stesso.";
  var SHOW_AFTER = 150;    // a plan that comes at once does not show an empty window before
  var DEAF = 500;          // the second click of a double click never falls on what has just come
  var SLOW = 20000;
  var GIVE_UP = 180000;    // more than the server ever takes to answer

  var fine = window.matchMedia && window.matchMedia("(min-width: 701px) and (hover: hover) and (pointer: fine)");

  var dlg = null, head, sub, body, foot, cross;
  var state = "closed";    // closed, loading (nothing sent that counts), open, busy (a confirmation on its way)
  var seq = 0;             // the answers of an older request are dropped
  var ctl = null, timers = [];
  var source = null;       // the request that makes the plan on the screen again
  var parent = null;       // «Risolvi…», when the plan was opened from there
  var opener = null;       // what opened the window: { el, key }
  var sent = false;        // a confirmation left: the page under is old
  var stale = false;       // the page under asked to load again meanwhile
  var goTo = null;         // where the page of the outcome leads
  var shownAt = 0;
  var modified = false;    // the last click had Ctrl, Cmd or Shift

  // ---- addresses

  function rel(address) {
    var url = new URL(address, document.baseURI), base = new URL("./", document.baseURI);
    if (url.origin !== location.origin || url.pathname.indexOf(base.pathname) !== 0) { return null; }
    return url.pathname.slice(base.pathname.length);
  }
  function matches(re, address) {
    var p = address ? rel(address) : null;
    return p !== null && re.test(p);
  }
  function full(address) { return new URL(address, document.baseURI).href; }

  // The request a form makes, with the fields and the button that a browser would send.
  function requestOf(form, button) {
    var data = new FormData(form, button || null);
    var url = full(form.getAttribute("action"));
    if ((form.getAttribute("method") || "get").toLowerCase() !== "post") {
      var u = new URL(url);
      u.search = new URLSearchParams(data).toString();
      return { method: "GET", url: u.href };
    }
    return { method: "POST", url: url, body: form.enctype === "multipart/form-data" ? data : new URLSearchParams(data),
      from: form.getAttribute("data-indexer"), limit: parseInt(form.getAttribute("data-limite"), 10) || 0, form: form };
  }

  // The page under swaps its parts: the button that opened the window is found again by what it does.
  function keyOf(el) {
    if (el.tagName === "A") { return "a " + el.getAttribute("href"); }
    var form = el.form || (el.tagName === "FORM" ? el : null);
    if (!form) { return el.id ? "#" + el.id : ""; }
    return "f " + form.getAttribute("action") + "?" + new URLSearchParams(new FormData(form)).toString();
  }

  // ---- the window

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) { n.className = cls; }
    if (text) { n.textContent = text; }
    return n;
  }
  function button(cls, text, run) {
    var b = el("button", cls, text);
    b.type = "button";
    b.addEventListener("click", run);
    return b;
  }

  function build() {
    dlg = el("dialog", "askwin");
    dlg.id = "conferma";
    dlg.setAttribute("aria-labelledby", "conferma-titolo");
    dlg.tabIndex = -1;
    var top = el("div", "askhead"), words = el("div");
    head = el("h2");
    head.id = "conferma-titolo";
    sub = el("p", "asksub");
    words.append(head, sub);
    cross = button("detailsclose", "×", leave);
    cross.setAttribute("aria-label", "Chiudi");
    top.append(words, cross);
    body = el("div", "askbody");
    foot = el("div", "askfoot");
    body.addEventListener("toggle", reachable, true);
    dlg.append(top, body, foot);
    var onDark = false; // a click outside is one that also began there
    dlg.addEventListener("pointerdown", function (e) { onDark = e.target === dlg && outside(e); });
    dlg.addEventListener("click", function (e) { if (e.target === dlg && onDark && outside(e)) { leave(); } });
    dlg.addEventListener("cancel", function (e) { e.preventDefault(); leave(); });
    dlg.addEventListener("close", function () { if (state !== "closed" && dlg.isConnected) { dlg.showModal(); } });
    document.documentElement.appendChild(dlg); // outside the body, which htmx copies and swaps when the browser goes back
  }
  function outside(e) {
    var r = dlg.getBoundingClientRect();
    return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
  }

  function open() {
    if (dlg.open) { return; }
    var d = document.getElementById("dettagli");
    if (d) { d.open = false; }
    var root = document.documentElement;
    root.classList.toggle("askgutter", window.innerWidth > root.clientWidth);
    root.classList.add("asklock");
    dlg.showModal();
    shownAt = performance.now();
  }

  function stopWaiting() {
    timers.forEach(clearTimeout);
    timers = [];
    if (ctl) { ctl.abort(); ctl = null; }
    seq++;
  }

  // «Indietro», Escape, × and a click outside: nothing is changed. Not while a confirmation is on its way.
  function leave() {
    if (state === "closed") { return; }
    if (state === "busy") {
      say("La conferma è già partita: da qui non si annulla. Aspetto la risposta…");
      return;
    }
    stopWaiting();
    state = "closed";
    var from = opener, to = goTo, again = sent || stale;
    source = parent = opener = goTo = null;
    sent = stale = false;
    if (dlg) {
      dlg.remove(); // never in the copy of the page the browser or htmx keeps
      dlg = null;
    }
    document.documentElement.classList.remove("asklock", "askgutter");
    if (to) { location.href = to; return; }
    if (again) { location.reload(); return; }
    focusBack(from);
  }

  function focusBack(from) {
    if (!from) { return; }
    var t = from.el;
    if (!t.isConnected && from.key) {
      t = Array.prototype.find.call(document.querySelectorAll("a[href], form button[type=submit]"), function (x) { return keyOf(x) === from.key; });
    }
    if (t && t.isConnected && !t.disabled && t.getClientRects().length) { t.focus({ preventScroll: true }); return; }
    var main = document.getElementById("contenuto");
    if (main) { main.tabIndex = -1; main.focus({ preventScroll: true }); }
  }

  // say writes the line beside the buttons.
  function say(text) {
    var p = foot.querySelector(".askstatus");
    if (!p) {
      p = el("p", "askstatus");
      p.setAttribute("role", "status");
      foot.prepend(p);
    }
    p.textContent = text;
  }

  function fill(title, name, parts, buttons) {
    if (!dlg) { build(); }
    head.textContent = title;
    sub.textContent = name || "";
    sub.hidden = !name;
    body.replaceChildren.apply(body, parts);
    foot.replaceChildren.apply(foot, buttons);
    cross.disabled = false;
    body.scrollTop = 0;
    open();
    reachable();
    shownAt = performance.now();
  }

  // A long plan is scrolled with the keyboard too, also when it is long only since one of its lists is open.
  function reachable() {
    if (body.scrollHeight > body.clientHeight) {
      body.tabIndex = 0;
      body.setAttribute("role", "region");
      body.setAttribute("aria-label", "Piano");
    } else {
      body.removeAttribute("tabindex");
      body.removeAttribute("role");
      body.removeAttribute("aria-label");
    }
  }

  // ---- what the server answered

  // read says what an answer is. Only a page that says it is a plan or an outcome counts as one: that the request went
  // through means nothing by itself.
  function read(r, text) {
    var out = { kind: "unknown", status: r.status, url: r.url };
    if (new URL(r.url).origin !== location.origin || !/^text\/html/.test(r.headers.get("Content-Type") || "")) { return out; }
    var page = new DOMParser().parseFromString(text, "text/html");
    var mark = page.querySelector("#contenuto template[data-window]");
    var why = page.querySelector("#contenuto .errorpage .notice.error");
    var file = page.querySelector("#avvisi .choosefail");
    if (mark) {
      out.kind = mark.getAttribute("data-window");
      out.part = document.importNode(mark.parentNode, true);
    } else if (why) {
      out.kind = "error";
      out.message = why.textContent.trim();
    } else if (file) { // the list of the releases, when «Usa questa» could not have the file
      out.kind = "file";
      out.part = document.importNode(file, true);
    } else if (r.status >= 400 && (why = page.querySelector("#contenuto .notice.error"))) { // «Cerca torrent» again, with why
      out.kind = "error";
      out.message = why.textContent.trim();
    }
    return out;
  }

  function ask(req, signal) {
    return fetch(req.url, { method: req.method, body: req.body, credentials: "same-origin", cache: "no-store", signal: signal }).then(function (r) {
      return r.text().then(function (text) { return read(r, text); });
    });
  }

  // paint shows a plan or an outcome: its title and its name at the top, its buttons at the bottom, always in sight.
  function paint(got, opt) {
    var part = got.part, title = part.querySelector("h1"), name = part.querySelector(".lead");
    // On the page the choices go with the button that confirms; here a choice makes its plan at once, with a form of its own.
    part.querySelectorAll("form.planchoice [form]").forEach(function (n) { n.removeAttribute("form"); });
    // The ids are of the page this comes from: none may be the same as one of the page under.
    part.querySelectorAll("[id]").forEach(function (n) { n.id = "conferma-" + n.id; });
    part.querySelectorAll("[aria-labelledby]").forEach(function (n) { n.setAttribute("aria-labelledby", "conferma-" + n.getAttribute("aria-labelledby")); });
    if (!name) { // the plans of the torrents say the name inside
      var names = part.querySelectorAll("#conferma-h-orph, .planform h3");
      if (names.length === 1) { name = names[0]; }
    }
    if (name && name.id) { // a box named by the line that goes to the top
      part.querySelectorAll('[aria-labelledby="' + name.id + '"]').forEach(function (n) { n.setAttribute("aria-labelledby", "conferma-titolo"); });
    }
    if (title) { title.remove(); }
    if (name) { name.remove(); }

    var plan = got.kind === "plan", buttons = [], back, on = null, dest = null;
    var forms = part.querySelectorAll("form.confirm"), form = forms[forms.length - 1];
    if (plan && form) {
      form.id = "conferma-modulo";
      var go = form.querySelector("button[type=submit]"), link = form.querySelector(":scope > a.btn");
      go.setAttribute("form", form.id); // the button at the bottom sends the form it came with
      if (link && matches(LINKS, link.getAttribute("href"))) { back = link; } // back to the plan this one was opened from
      if (link) { link.remove(); }
      if (!form.classList.contains("planform")) { form.classList.add("askhidden"); }
      buttons.push(go);
    } else if (plan) {
      // A question before the plan can be confirmed: its answers are the buttons.
      var choices = part.querySelector(".planbox .choices");
      if (choices) {
        choices.querySelectorAll("a.btn").forEach(function (a) { // the last one is «Indietro»
          if (!matches(LINKS, a.getAttribute("href"))) { return; }
          if (a.matches(":last-child")) { back = a; } else { buttons.push(a); }
        });
        choices.remove();
      }
      if (parent && !choices) { on = parent; }
    } else {
      var first = part.querySelector("a.btn");
      dest = first && first.getAttribute("href");
    }
    // The links of the whole page to other pages: here there is «Indietro», or «Chiudi».
    part.querySelectorAll("p").forEach(function (p) {
      var links = p.querySelectorAll(":scope > a.btn");
      if (links.length && links.length === p.children.length && !Array.prototype.some.call(links, function (a) { return matches(LINKS, a.getAttribute("href")); })) { p.remove(); }
    });
    if (!back) {
      back = button("btn", plan ? "Indietro" : "Chiudi", function () {
        if (on) { var to = on; parent = null; load(to, {}); } else { leave(); }
      });
    }
    buttons.unshift(back);

    if (opt.notice) {
      var p = el("p", "notice", opt.notice);
      part.prepend(p);
    }
    if (opt.said) { part.querySelectorAll(":scope > .notice").forEach(function (n) { n.setAttribute("role", "alert"); }); }
    if (got.kind === "done") { goTo = destination(dest); }
    state = "open";
    fill(title ? title.textContent.trim() : "Conferma", name ? name.textContent.trim() : "", [part], buttons);
    var at = opt.focus && body.querySelector(opt.focus);
    (at || back).focus({ preventScroll: !at });
  }

  // Where the page goes when the window with the outcome closes: the library when the request is gone, the page the outcome
  // leads to when the one under was only for this (the form of a torrent, the page of one that is gone); null: it loads again.
  function destination(href) {
    if (!href) { return null; }
    var here = rel(location.href) || "";
    return rel(href) === "richieste" || /\/torrent$/.test(here) || /^download\/t\//.test(here) ? href : null;
  }

  function trouble(title, message, retry) {
    state = "open";
    var p = el("p", "notice error", message);
    p.setAttribute("role", "alert");
    var shut = button("btn", "Chiudi", leave), buttons = [shut];
    if (retry) { buttons.push(button("btn primary", "Riprova", retry)); }
    fill(title, "", [p], buttons);
    shut.focus();
  }

  // ---- the requests

  // load asks for a plan, or for another choice of it. Nothing is changed by it, so it can always be left.
  function load(req, opt) {
    stopWaiting();
    var mine = seq, first = state === "closed";
    ctl = new AbortController();
    state = "loading";
    if (matches(LINKS, req.url) || matches(FORMS, req.url)) { source = req; }
    if (matches(LINKS, req.url)) { parent = null; }
    var wait = function () {
      if (first || opt.wait || req.limit) {
        var p = el("p", req.limit ? "notice wait" : "note"), left = req.limit;
        var tell = function () {
          p.textContent = !req.limit ? opt.wait || "Preparo il piano…"
            : "Scarico il torrent da " + (req.from || "l'indexer") + "… " + (left > 0 ? "al massimo " + left + " s" : "ancora un momento…");
          left--;
          if (req.limit) { timers.push(setTimeout(tell, 1000)); }
        };
        tell();
        var b = button("btn", "Indietro", leave);
        fill("Un momento…", "", [p], [b]);
        b.focus();
      } else {
        say("Aggiorno il piano…");
      }
    };
    if (!first) { foot.querySelectorAll("button[form]").forEach(function (b) { b.disabled = true; }); } // the plan on the screen is no longer the one chosen
    timers.push(setTimeout(wait, SHOW_AFTER));
    ask(req, ctl.signal).then(function (got) {
      if (mine !== seq) { return; }
      stopWaiting();
      if (got.kind === "plan" || got.kind === "done" || got.kind === "failed") { paint(got, opt); return; }
      if (got.kind === "wait") { waitThere(got); return; }
      if (got.kind === "file") { noFile(got.part); return; }
      if (got.kind === "error") {
        if (sent && got.status === 404 && /^richieste\//.test(rel(source.url))) { goTo = full("richieste"); } // the request is gone
        trouble("Qualcosa non va", (opt.lost ? LOST + " Adesso: " : "") + got.message);
        return;
      }
      wholePage(req, got);
    }).catch(function () {
      if (mine !== seq) { return; }
      stopWaiting();
      trouble("Connessione caduta", (sent ? LOST + " Non riesco a rileggere il piano." : "Il piano non è arrivato: niente è cambiato.") +
        " «Riprova» lo chiede di nuovo e non conferma niente.", function () { load(source, sent ? { notice: LOST + " Ecco il piano di adesso: guardalo prima di confermare.", said: true, lost: true, wait: "Rileggo il piano…" } : { wait: "Preparo il piano…" }); });
    });
  }

  // An answer this script cannot read, to a request that changes nothing: the page as without the script.
  function wholePage(req, got) {
    if (req.method === "GET") { location.href = got.url; return; }
    if (req.form && req.form.isConnected) { req.form.submit(); return; }
    location.reload();
  }

  // The restart began: the window waits as the page does (settings.js, which the page under has), and cannot be left
  // until the program is there again, or does not come.
  function waitThere(got) {
    if (!window.eminenzaWaitRestart) { location.href = got.url; return; }
    var title = got.part.querySelector("h1");
    title.remove();
    state = "busy";
    source = null;
    sent = stale = false; // closed, the page under is not loaded again: nobody would answer
    fill(title.textContent, "", [got.part], []);
    cross.disabled = true;
    dlg.focus();
    window.eminenzaWaitRestart(got.part, function (late) {
      state = late ? "open" : "busy";
      cross.disabled = !late;
    });
  }

  function noFile(part) {
    var title = part.querySelector("p > strong"), name = title ? title.textContent : "";
    state = "open";
    part.setAttribute("role", "alert");
    var b = button("btn", "Indietro", leave);
    fill("File non scaricato", name, [part], [b]);
    b.focus();
  }

  // confirm sends the plan on the screen, once. Until there is an answer the window stays, and says so.
  function confirm(req) {
    stopWaiting();
    var mine = seq;
    state = "busy";
    sent = true;
    dlg.querySelectorAll("button, input, select").forEach(function (b) { b.disabled = true; });
    dlg.focus();
    say("Conferma inviata: aspetto la risposta…");
    timers.push(setTimeout(function () { say("Ci vuole più del solito: la conferma è partita, aspetto la risposta…"); }, SLOW));
    var lost = function () {
      if (mine !== seq) { return; }
      // Whether it arrived is not known: the plan of now says it, and only that one can be confirmed.
      load(source, { notice: LOST + " Ecco il piano di adesso: guardalo prima di confermare di nuovo.", said: true, lost: true, wait: "Connessione caduta: rileggo il piano…" });
    };
    timers.push(setTimeout(lost, GIVE_UP)); // not aborted: the server may still be at work
    ask(req).then(function (got) {
      if (mine !== seq) { return; }
      if (got.kind === "unknown") { lost(); return; }
      stopWaiting();
      if (got.kind === "wait") { waitThere(got); return; }
      if (got.kind === "error") {
        if (got.status === 410) {
          load(source, { notice: "Il piano era scaduto o già usato: ecco quello di adesso. Controllalo e conferma di nuovo.", said: true, wait: "Il piano è scaduto: ne preparo uno nuovo…" });
          return;
        }
        var again = source;
        trouble("Conferma non riuscita", got.message, function () { load(again, { wait: "Preparo il piano…" }); });
        return;
      }
      paint(got, { said: true });
    }).catch(lost);
  }

  // ---- the clicks

  // Not on the page of a confirmation itself, nor over another window.
  function here() {
    return state !== "closed" || !!(fine && fine.matches && window.HTMLDialogElement && HTMLDialogElement.prototype.showModal &&
      !document.querySelector("#contenuto template[data-window]") && !document.querySelector("dialog[open]"));
  }
  function start(req, from) {
    if (state !== "closed") {
      if (opener && opener.el === from) { return; } // a double click
      stopWaiting();
      state = "closed";
    }
    opener = { el: from, key: keyOf(from) };
    parent = goTo = null;
    sent = stale = false;
    load(req, {});
  }

  // For the buttons of the other scripts that go to a plan (downloads.js): true when the window takes it.
  window.eminenzaConfirm = function (address, from) {
    if (!here() || !matches(LINKS, address)) { return false; }
    start({ method: "GET", url: full(address) }, from);
    return true;
  };

  function inside(target) { return !!dlg && dlg.contains(target); }

  window.addEventListener("click", function (e) {
    modified = e.ctrlKey || e.metaKey || e.shiftKey || e.altKey;
    if (inside(e.target) && (state === "busy" || e.detail > 0 && performance.now() - shownAt < DEAF)) {
      e.preventDefault();
      e.stopImmediatePropagation();
      return;
    }
    var a = e.target.closest && e.target.closest("a[href]");
    if (!a || modified || e.button !== 0 || a.target === "_blank" || !matches(LINKS, a.getAttribute("href")) || !here()) { return; }
    e.preventDefault();
    var req = { method: "GET", url: full(a.getAttribute("href")) };
    if (!inside(a)) { start(req, a); return; }
    var nav = a.closest("nav[aria-label]");
    load(req, { focus: nav ? 'nav[aria-label="' + nav.getAttribute("aria-label") + '"] [aria-current]' : null });
  }, true);

  // Before htmx, which would send the same form and swap the page.
  window.addEventListener("submit", function (e) {
    var form = e.target, action = form.getAttribute("action"), mine = inside(form);
    if (!mine && (modified || !matches(FORMS, action) || form.method !== "post" || !here())) { return; }
    e.preventDefault();
    e.stopImmediatePropagation();
    if (mine && state !== "open") { return; }
    var req = requestOf(form, e.submitter);
    if (!mine) { start(req, e.submitter || form); return; }
    if (req.method === "GET") { load(req, { focus: ".planchoice button" }); return; }
    if (matches(FORMS, action) || matches(STEPS, action)) {
      if (/\/import\/piano$/.test(rel(action))) { parent = source; }
      load(req, {});
      return;
    }
    confirm(req);
  }, true);

  // A choice of the plan is made at once: the button that confirms, always in sight, never sends the plan of the choice before.
  document.addEventListener("change", function (e) {
    var form = inside(e.target) && e.target.closest("form.planchoice");
    if (!form || state === "busy") { return; }
    load(requestOf(form), { focus: '.planchoice [name="' + e.target.name + '"][value="' + e.target.value + '"]' });
  });

  window.addEventListener("keydown", function (e) {
    if (state === "closed") { return; }
    if (e.key === "Escape") { // also a second one, which the browser would not let a dialog refuse
      e.preventDefault();
      e.stopImmediatePropagation();
      leave();
      return;
    }
    // Enter presses what has the focus, and never sends a plan from one of its fields; held down, it is one press.
    if (dlg && e.key === "Enter" && (e.repeat || !(e.target.closest && e.target.closest("a, button, summary")))) { e.preventDefault(); }
  }, true);

  // Going back in the browser closes the window as «Indietro» does; a confirmation on its way keeps it until the answer.
  window.addEventListener("popstate", leave);

  // The page under goes on refreshing its parts, but does not load again, nor change whole, under the window: when it closes.
  document.addEventListener("htmx:beforeOnLoad", function (e) {
    if (state === "closed") { return; }
    var xhr = e.detail && e.detail.xhr;
    if (e.detail.target === document.body || xhr && ["HX-Refresh", "HX-Redirect", "HX-Location"].some(function (h) { return xhr.getResponseHeader(h); })) {
      e.preventDefault();
      stale = true;
    } else if (sent && xhr && xhr.status >= 400) {
      e.preventDefault(); // a part of what was just removed: the window says how it went
    }
  });
})();
