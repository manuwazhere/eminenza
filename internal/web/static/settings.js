// The Settings page: a box «Usa il predefinito» / «Usa il valore
// dell'ambiente» does not save anything by itself. Ticked, it puts in the
// field the value that comes back, with a note, and «Salva» removes the
// setting from the database together with the rest; unticked, the field has
// again what was in it. Without the script the box works the same at the
// save (the field is then not read).
(function () {
  "use strict";

  function sync(box) {
    var field = document.getElementById(box.dataset.field);
    var note = document.getElementById("r-" + box.value);
    if (!field) { return; }
    if (box.checked) {
      if (field.dataset.typed === undefined) { field.dataset.typed = field.value; }
      field.value = box.dataset.back;
      field.disabled = true; // not sent: the server does not read it anyway
    } else {
      if (field.dataset.typed !== undefined) {
        field.value = field.dataset.typed;
        delete field.dataset.typed;
      }
      field.disabled = false;
    }
    if (note) { note.hidden = !box.checked; }
    field.dispatchEvent(new Event("input"));
  }

  // The table of MAX_BITRATE, again while the person types: every number comes
  // from the markup (view.BitrateTable). Empty, or the value shown for them, is
  // the limits of the profile; what is not a number leaves the table as it is.
  function oneDecimal(n) {
    return (Math.floor(n * 10 + 0.5 + 1e-6) / 10).toFixed(1).replace(".", ",");
  }

  function rates(table) {
    var field = document.getElementById(table.dataset.field);
    if (!field) { return; }
    var typed = field.value.trim().replace(".", ",");
    var profile = typed === "" || typed === table.dataset.default;
    if (!profile && !/^[0-9]+(,([0-9]{1,2}|[0-9]{4,}))?$/.test(typed)) { return; }
    var value = Number(profile ? table.dataset.exact : typed.replace(",", "."));
    var none = false;
    table.querySelectorAll("td[data-factor]").forEach(function (cell) {
      var rate = 0;
      if (profile || value > 0) {
        rate = cell.dataset.fixed ? Number(cell.dataset.fixed) : value * Number(cell.dataset.factor);
      }
      cell.textContent = rate > 0 ? oneDecimal(rate) : "—";
      cell.nextElementSibling.textContent = rate > 0 ? oneDecimal(rate * Number(table.dataset.gib)) + " GiB" : "—";
      none = none || !(rate > 0);
    });
    var note = table.closest(".setdesc").querySelector(".ratenone");
    if (note) { note.hidden = !none; }
  }

  // «Cambia porta»: asks the server for another port for what is written now in
  // the page, saved or not, and says how it went. A port to save is written in
  // the field, for «Salva»; nothing is saved here. With no script there is no
  // button. While it searches it is only marked as disabled (aria-disabled): a
  // button disabled for real would lose the focus of the keyboard. The page
  // closed ends the search.
  var SEARCH_WAIT = 30000; // more than the server takes

  function writePort(field, port) {
    document.querySelectorAll('input[name="ripristina"]').forEach(function (box) {
      if (box.checked && box.dataset.field === field.id) {
        box.checked = false; // the port found takes the place of the value that came back
        sync(box);
      }
    });
    field.value = port;
    field.dispatchEvent(new Event("input"));
  }

  function changePort(button) {
    var field = document.getElementById(button.dataset.field);
    var said = document.getElementById(button.dataset.said);
    var running = null;
    if (!field || !said) { return; }
    button.hidden = false;
    button.addEventListener("click", function () {
      if (running) { return; }
      var sent = new URLSearchParams();
      button.dataset.send.split(" ").forEach(function (id) {
        var el = document.getElementById(id);
        sent.append(el.name, el.value);
      });
      var ctl = running = new AbortController();
      var timer = setTimeout(function () { ctl.abort(); }, SEARCH_WAIT);
      button.setAttribute("aria-disabled", "true");
      field.readOnly = true;
      said.textContent = "Cerco una porta…";
      fetch(button.dataset.url, { method: "POST", body: sent, credentials: "same-origin", cache: "no-store", signal: ctl.signal }).then(function (r) {
        if (!r.ok) { throw new Error("port not searched"); }
        return r.json();
      }).then(function (got) {
        var router = document.getElementById(button.dataset.router);
        if (got.port) { writePort(field, String(got.port)); }
        if (router && got.router) { router.textContent = got.router; }
        said.textContent = got.text;
      }).catch(function () {
        said.textContent = "La ricerca non è arrivata in fondo: riprova.";
      }).then(function () {
        clearTimeout(timer);
        running = null;
        field.readOnly = false;
        button.removeAttribute("aria-disabled");
      });
    });
    window.addEventListener("pagehide", function () { if (running) { running.abort(); } });
  }

  // The values written and not saved, which a restart loses: their names go in
  // the links to its plan, and the plan says them (web.typedParam). A value is
  // compared with the one the page was loaded with, as at the save; a box of a
  // reset that is ticked was not saved either.
  function noteTyped() {
    var form = document.querySelector("form.settings"), names = [];
    if (!form) { return; }
    form.querySelectorAll('input[name^="era."]').forEach(function (was) {
      var key = was.name.slice(4), field = document.getElementById("f-" + key);
      var box = form.querySelector('input[name="ripristina"][value="' + key + '"]');
      if ((box && box.checked) || (field && field.value.trim() !== was.value.trim())) { names.push(key); }
    });
    document.querySelectorAll('a[href^="impostazioni/riavvia"]').forEach(function (a) {
      a.setAttribute("href", "impostazioni/riavvia" + (names.length ? "?scritti=" + names.join(",") : ""));
    });
  }

  // On the page of the plan (a phone) «Indietro» goes back in the history: the
  // link would load the settings again, without what was written.
  function backToTyped(link) {
    link.addEventListener("click", function (e) {
      var from = document.referrer && new URL(document.referrer);
      if (!from || from.origin !== location.origin || from.pathname !== new URL(link.href).pathname || history.length < 2) { return; }
      e.preventDefault();
      history.back();
    });
  }

  // The restart: asks who answers until it is another start of the program,
  // then goes back to the settings. Nobody answering, or the program that is
  // about to close still answering, is not yet. After a minute it says so, and
  // goes on asking, more slowly; late(true) tells the window of app.js.
  var ASK_EVERY = 500, ASK_SLOWLY = 5000, ASK_WAIT = 3000, TOO_LONG = 60000;

  function waitRestart(part, late) {
    var said = part.querySelector(".restartsaid"), words = said.textContent;
    var began = performance.now(), timer = 0, asking = false, retry = null;

    function tooLong() {
      said.textContent = "Dopo un minuto Eminenza non è ancora ripartita. Continuo a provare; se non torna, guarda il servizio e il suo log.";
      retry = document.createElement("button");
      retry.type = "button";
      retry.className = "btn primary";
      retry.textContent = "Riprova";
      retry.addEventListener("click", function () {
        retry.remove();
        retry = null;
        said.textContent = words;
        began = performance.now();
        if (late) { late(false); }
        clearTimeout(timer);
        ask();
      });
      said.after(retry);
      if (late) { late(true); }
      retry.focus();
    }

    function ask() {
      if (asking || !part.isConnected) { return; }
      asking = true;
      var ctl = new AbortController(), wait = setTimeout(function () { ctl.abort(); }, ASK_WAIT);
      fetch(part.dataset.url, { credentials: "same-origin", cache: "no-store", signal: ctl.signal }).then(function (r) {
        return r.ok ? r.json() : null;
      }).then(function (got) { return got && got.avvio; }).catch(function () { return ""; }).then(function (boot) {
        clearTimeout(wait);
        asking = false;
        if (!part.isConnected) { return; }
        if (boot && boot !== part.dataset.avvio) {
          location.replace(new URL(part.dataset.back + encodeURIComponent(boot), document.baseURI).href);
          return;
        }
        if (!retry && performance.now() - began > TOO_LONG) { tooLong(); }
        timer = setTimeout(ask, retry ? ASK_SLOWLY : ASK_EVERY);
      });
    }
    ask();
  }
  window.eminenzaWaitRestart = waitRestart;

  document.addEventListener("DOMContentLoaded", function () {
    document.querySelectorAll("[data-avvio]").forEach(function (part) { waitRestart(part); });
    document.querySelectorAll("button.newport").forEach(changePort);
    document.querySelectorAll("table.ratetab").forEach(function (table) {
      var field = document.getElementById(table.dataset.field);
      if (field) { field.addEventListener("input", function () { rates(table); }); }
    });
    document.querySelectorAll('input[name="ripristina"]').forEach(function (box) {
      if (box.checked) { sync(box); }
      box.addEventListener("change", function () { sync(box); });
    });
    document.querySelectorAll("a[data-typed]").forEach(backToTyped);
    var form = document.querySelector("form.settings");
    if (form) {
      ["input", "change"].forEach(function (n) { form.addEventListener(n, noteTyped, true); }); // sync and writePort tell the field alone: it does not bubble
      window.addEventListener("pageshow", noteTyped); // also with what the browser put back in the fields
    }
  });
})();
