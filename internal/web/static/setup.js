// The key of TMDB and the folders, in the page of the first start and in the
// Settings page (message 687): «Prova» without loading the page again, the
// folders looked at as they change, and «Sfoglia…» in a window. The part of the
// page they are in has data-setup, the prefix of the addresses that answer.
// The restore from a copy (message 687, 4) has them too: its folder in the same
// window, the files counted again when a folder changes, and the copy that goes
// up with its progress. Without this file the first start works with its buttons (firstrun.go) and
// the settings check everything at the save. The key goes only in the body of
// a POST, and is written nowhere.
(function () {
  "use strict";
  var KEY_WAIT = 15000, DISK_WAIT = 25000; // more than the server takes
  var SILENT = "Eminenza non risponde: riprova.";

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) { e.className = cls; }
    if (text) { e.textContent = text; }
    return e;
  }

  // The last answer asked for is the only one that counts: a new one stops it.
  function asker(wait, page) {
    var ctl = null;
    function stop() { if (ctl) { ctl.abort(); ctl = null; } }
    function ask(url, body, done) {
      stop();
      var mine = ctl = new AbortController(), timer = setTimeout(function () { mine.late = true; mine.abort(); }, wait);
      fetch(url, { method: body ? "POST" : "GET", body: body, credentials: "same-origin", cache: "no-store", signal: mine.signal }).then(function (r) {
        if (!r.ok || r.redirected) { throw new Error("no answer"); }
        return page ? r.text() : r.json();
      }).then(function (got) { return got; }, function () { return null; }).then(function (got) {
        clearTimeout(timer);
        if (ctl !== mine) { return; }
        ctl = null;
        done(got);
      });
    }
    return { ask: ask, stop: stop };
  }

  function note(input) { return document.getElementById("e-" + input.name); }

  function say(input, text, bad) {
    var p = note(input), row = input.closest(".setrow");
    p.textContent = text;
    p.classList.toggle("bad", !!bad);
    p.classList.toggle("seterr", !!bad && !!row);
    if (bad) { input.setAttribute("aria-invalid", "true"); } else { input.removeAttribute("aria-invalid"); }
    if (row) { row.classList.toggle("haserr", !!bad); }
  }

  function key(part) {
    var input = part.querySelector("[data-key]"), button = part.querySelector("[data-try]");
    if (!input || !button) { return; }
    var tries = asker(KEY_WAIT), busy = false;
    function rest() { busy = false; button.removeAttribute("aria-disabled"); }
    button.hidden = false;
    button.addEventListener("click", function (e) {
      e.preventDefault();
      if (busy) { return; }
      busy = true;
      button.setAttribute("aria-disabled", "true"); // not disabled: it would lose the focus
      say(input, "Provo la chiave…");
      var sent = new URLSearchParams();
      sent.append(input.name, input.value);
      tries.ask(part.dataset.setup + "chiave", sent, function (got) {
        rest();
        say(input, got ? (got.ok ? "✓ " : "") + got.testo : SILENT, !got || !got.ok);
      });
    });
    input.addEventListener("input", function () { tries.stop(); rest(); say(input, ""); }); // what was said was of another key
  }

  var TYPING = 700, COUNT_WAIT = 60000;

  // The plan of a restore: what depends on the folders is asked again, and until
  // then it cannot be confirmed (the server would refuse a plan not shown).
  function planner(part) {
    var reads = asker(COUNT_WAIT, true), old = false, files = part.querySelector("#piano-file");
    function say(text) { files.replaceChildren(files.querySelector("h2"), el("p", "said", text)); }
    function stale() {
      reads.stop();
      if (old) { return; }
      old = true;
      say("Conto i file…");
      var go = part.querySelector('[value="conferma"]');
      if (go) { go.setAttribute("aria-disabled", "true"); }
    }
    function refresh(inputs) {
      if (!old) { return; }
      var q = new URLSearchParams();
      inputs.forEach(function (i) { q.append(i.name, i.value.trim()); });
      reads.ask(part.dataset.plan + "?" + q, null, function (got) {
        var page = got && new DOMParser().parseFromString(got, "text/html");
        if (!page || !page.getElementById("piano-fine")) { say(SILENT); return; }
        old = false;
        part.querySelectorAll("[data-fresh]").forEach(function (e) { e.replaceChildren.apply(e, page.getElementById(e.id).childNodes); });
        var said = page.querySelector(".notice.error"); // with these folders it cannot be done
        if (said) { say(said.textContent); }
      });
    }
    part.addEventListener("click", function (e) { if (old && e.target.closest('[value="conferma"]')) { e.preventDefault(); } });
    return { stale: stale, refresh: refresh };
  }

  function folders(part) {
    var inputs = Array.prototype.slice.call(part.querySelectorAll("[data-dir]")), box = part.querySelector("[data-dirs]");
    if (!inputs.length || !box) { return; }
    var looks = asker(DISK_WAIT), timer = 0, last = values(), plan = part.dataset.plan ? planner(part) : null;

    function values() { return inputs.map(function (i) { return i.value.trim(); }).join("\n"); }
    function make(input) { return part.querySelector('[data-make="' + input.id + '"]'); }
    function clear() {
      box.replaceChildren();
      inputs.forEach(function (i) { say(i, ""); make(i).hidden = true; });
    }

    function look(again) {
      clearTimeout(timer);
      var now = values();
      if (now === last && !again) { if (plan) { plan.refresh(inputs); } return; }
      if (plan) { plan.stale(); }
      last = now;
      var sent = new URLSearchParams();
      inputs.forEach(function (i) { sent.append(i.name, i.value.trim()); });
      if (!now.trim()) { looks.stop(); clear(); if (plan) { plan.refresh(inputs); } return; }
      looks.ask(part.dataset.setup + "cartelle", sent, function (got) {
        clear();
        if (plan) { plan.refresh(inputs); }
        if (!got) { box.append(el("p", "said bad", SILENT)); return; }
        inputs.forEach(function (i) {
          if (got.campi[i.name]) { say(i, got.campi[i.name], true); }
          make(i).hidden = got.mancano.indexOf(i.name) < 0;
        });
        if (got.testo) { box.append(el("p", "said" + (got.ok ? "" : " bad"), (got.ok ? "✓ " : "") + got.testo)); }
        got.avvisi.forEach(function (w) { box.append(el("p", "said", w)); });
      });
    }

    inputs.forEach(function (input) {
      if (plan) { input.addEventListener("keydown", function (e) { if (e.key === "Enter" && !e.isComposing) { e.preventDefault(); look(); } }); }
      input.addEventListener("input", function () { if (plan) { looks.stop(); plan.stale(); } clearTimeout(timer); timer = setTimeout(look, TYPING); });
      input.addEventListener("change", function () { look(); });
      var makes = asker(DISK_WAIT), button = make(input), open = part.querySelector('[data-browse="' + input.id + '"]');
      button.addEventListener("click", function (e) {
        e.preventDefault();
        var sent = new URLSearchParams();
        sent.append("percorso", input.value.trim());
        input.focus(); // the button goes away
        makes.ask(part.dataset.setup + "crea", sent, function (got) {
          if (got && got.ok) { look(true); } else { say(input, got ? got.testo : SILENT, true); }
        });
      });
      open.hidden = false;
      open.addEventListener("click", function (e) {
        e.preventDefault();
        browse(part.dataset.setup, input, function (path) {
          input.value = path;
          input.dispatchEvent(new Event("input", { bubbles: true })); // settings.js: a value written and not saved
          look(true);
        });
      });
    });
  }

  // «Sfoglia…»: the folders above and inside, a new one, and the one taken.
  // One window at a time, made again each time.
  function browse(prefix, input, done) {
    var label = document.querySelector('label[for="' + input.id + '"]').firstChild.textContent.trim(), title = input.dataset.title; // with a title: only to look in, no folder to make
    var dlg = el("dialog", "askwin dirwin"), at = "/", reads = asker(DISK_WAIT), makes = asker(DISK_WAIT), root = document.documentElement;
    var top = el("div", "askhead"), words = el("div"), head = el("h2", "", title || "Cartella «" + label + "»"), path = el("p", "asksub");
    var body = el("div", "askbody"), list = el("ul", "dirlist"), said = el("p", "said");
    var fresh = el("div", "dirnew"), name = el("input"), add = el("button", "btn", "Crea cartella");
    var foot = el("div", "askfoot"), back = el("button", "btn", "Annulla"), take = el("button", "btn primary", "Scegli questa"), cross = el("button", "detailsclose", "×");
    head.id = "sfoglia-titolo";
    dlg.setAttribute("aria-labelledby", head.id);
    path.setAttribute("role", "status");
    said.setAttribute("role", "status");
    cross.setAttribute("aria-label", "Chiudi");
    name.type = "text";
    name.placeholder = "Nome di una cartella nuova";
    name.setAttribute("aria-label", name.placeholder);
    name.autocomplete = "off";
    name.spellcheck = false;
    name.setAttribute("autocapitalize", "off");
    [add, back, take, cross].forEach(function (b) { b.type = "button"; });

    function tell(text, bad) { said.textContent = text; said.classList.toggle("bad", !!bad); }
    function step(text, to, cls) {
      var li = el("li"), b = el("button", cls, text);
      b.type = "button";
      b.addEventListener("click", function () { go(to); });
      li.append(b);
      list.append(li);
    }
    function show(got, first) {
      list.removeAttribute("aria-busy");
      if (!got) { tell(SILENT, true); return; }
      at = got.percorso;
      path.textContent = at;
      list.replaceChildren();
      if (got.su) { step("↑ Cartella sopra", got.su, "dirup"); }
      got.cartelle.forEach(function (d) { step(d.nome, d.percorso); });
      tell(got.errore || (got.altre ? "Ce ne sono altre: per quelle scrivi il percorso nel campo." : got.cartelle.length ? "" : "Qui dentro non ci sono altre cartelle."), !!got.errore);
      body.scrollTop = 0;
      (first && take || list.querySelector("button:not(.dirup)") || list.querySelector("button") || take).focus({ preventScroll: true });
    }
    function go(to, first) {
      makes.stop();
      list.setAttribute("aria-busy", "true");
      reads.ask(prefix + "sfoglia?percorso=" + encodeURIComponent(to), null, function (got) { show(got, first); });
    }
    function create() {
      var n = name.value.trim();
      if (!n || n === "." || n === ".." || n.indexOf("/") >= 0) { tell(n ? "Un nome solo, senza «/»." : "Scrivi il nome della cartella nuova.", true); name.focus(); return; }
      var to = (at === "/" ? "" : at) + "/" + n, sent = new URLSearchParams();
      sent.append("percorso", to);
      makes.ask(prefix + "crea", sent, function (got) {
        if (!got || !got.ok) { tell(got ? got.testo : SILENT, true); name.focus(); return; }
        name.value = "";
        go(to, true);
      });
    }

    add.addEventListener("click", create);
    name.addEventListener("keydown", function (e) { if (e.key === "Enter" && !e.isComposing) { e.preventDefault(); create(); } });
    back.addEventListener("click", function () { dlg.close(); });
    cross.addEventListener("click", function () { dlg.close(); });
    take.addEventListener("click", function () { var to = at; dlg.close(); done(to); });
    var onDark = false; // a click outside is one that also began there
    function outside(e) { var r = dlg.getBoundingClientRect(); return e.target === dlg && (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom); }
    dlg.addEventListener("pointerdown", function (e) { onDark = outside(e); });
    dlg.addEventListener("click", function (e) { if (onDark && outside(e)) { dlg.close(); } });
    dlg.addEventListener("close", function () { // Escape too: the focus goes back to «Sfoglia…» by itself
      reads.stop();
      makes.stop();
      root.classList.remove("asklock", "askgutter");
      dlg.remove();
    });

    words.append(head, path);
    top.append(words, cross);
    body.append(list, said);
    fresh.append(name, add);
    foot.append(back, take);
    dlg.append(top, body, foot);
    if (!title) { foot.before(fresh); }
    root.append(dlg);
    root.classList.toggle("askgutter", window.innerWidth > root.clientWidth);
    root.classList.add("asklock");
    dlg.showModal();
    // From the folder written or, with none, from the one beside it already chosen.
    var from = input.value.trim(), other = Array.prototype.find.call(document.querySelectorAll("[data-dir]"), function (i) { return i.value.trim().charAt(0) === "/"; });
    if (from.charAt(0) !== "/") { from = other ? other.value.trim().replace(/\/+[^\/]*\/*$/, "") : ""; }
    go(from || "/");
  }

  // Where the copies are: the folder taken is looked in at once.
  function find(form) {
    var input = form.querySelector('[name="cartella"]');
    form.querySelector("[data-find-browse]").addEventListener("click", function (e) {
      e.preventDefault();
      browse(form.dataset.find, input, function (path) { input.value = path; form.requestSubmit(); });
    });
  }

  // A copy from this computer: a file that cannot be one stops here, the server
  // judges the others.
  var UPLOAD_WAIT = 1800000, MOST = 2147483648;
  function upload(form) {
    var input = form.querySelector('[type="file"]'), button = form.querySelector("button"), bar = form.querySelector("progress"), said = form.querySelector("[role=status]"), name = button.textContent, sending = null;
    function tell(text, bad) { said.textContent = text; said.classList.toggle("bad", !!bad); }
    function end(text) { sending = null; bar.hidden = true; button.textContent = name; tell(text, true); }
    function send(file) {
      var x = sending = new XMLHttpRequest(), sent = new FormData();
      sent.append(input.name, file);
      x.open("POST", form.action);
      x.timeout = UPLOAD_WAIT;
      x.upload.onprogress = function (e) {
        if (!e.lengthComputable) { return; }
        var n = Math.floor(100 * e.loaded / e.total);
        bar.value = n;
        tell(n < 100 ? "Sto caricando: " + n + "%" : "Caricato. Controllo la copia…");
      };
      x.onload = function () {
        if (x.status === 200) { location.assign(x.responseURL); return; }
        var why = new DOMParser().parseFromString(x.responseText, "text/html").getElementById("esito");
        end(why ? why.textContent : SILENT);
      };
      x.onerror = x.ontimeout = function () { end("Il caricamento si è interrotto: riprova."); };
      x.onabort = function () { end(""); };
      bar.value = 0;
      bar.hidden = false;
      button.textContent = "Annulla";
      tell("Sto caricando…");
      x.send(sent);
    }
    input.addEventListener("change", function () { if (!sending) { tell(""); } });
    form.addEventListener("submit", function (e) {
      e.preventDefault();
      if (sending) { sending.abort(); return; }
      var file = input.files[0];
      if (!file) { tell("Scegli prima il file della copia.", true); return; }
      if (file.size > MOST) { tell("Questa copia è troppo grande.", true); return; }
      file.slice(0, 2).arrayBuffer().then(function (b) {
        var head = new Uint8Array(b);
        if (head[0] !== 0x1f || head[1] !== 0x8b) { tell("Questo file non è una copia di Eminenza.", true); return; }
        if (!sending) { send(file); }
      }, function () { tell("Il file non si riesce a leggere.", true); });
    });
  }

  // A button that takes a while says so, and does not go twice.
  function busy() {
    var sent = null;
    document.addEventListener("submit", function (e) {
      if (e.defaultPrevented || !e.submitter || !e.submitter.dataset.busy) { return; }
      if (sent) { e.preventDefault(); return; }
      sent = { button: e.submitter, name: e.submitter.textContent };
      sent.button.textContent = sent.button.dataset.busy;
    });
    window.addEventListener("pageshow", function () { if (sent) { sent.button.textContent = sent.name; sent = null; } });
  }

  document.addEventListener("DOMContentLoaded", function () {
    busy();
    document.querySelectorAll("[data-find]").forEach(find);
    document.querySelectorAll("[data-upload]").forEach(upload);
    document.querySelectorAll("[data-setup]").forEach(function (part) {
      key(part);
      folders(part);
      part.querySelectorAll("[data-noscript]").forEach(function (b) { b.hidden = true; });
      var start = part.querySelector("[data-start]");
      if (start) { // the check of the key and of the disks may take some seconds
        part.addEventListener("submit", function (e) {
          if (part.dataset.sent) { e.preventDefault(); return; }
          part.dataset.sent = "1";
          start.textContent = "Controllo…";
        });
        window.addEventListener("pageshow", function () { delete part.dataset.sent; start.textContent = "Inizia"; });
      }
    });
    var wrong = document.querySelector('[data-setup] [aria-invalid="true"]');
    if (wrong) { wrong.focus(); }
  });
})();
