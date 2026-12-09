(function () {
  "use strict";

  var qa = function (sel, root) {
    return Array.prototype.slice.call((root || document).querySelectorAll(sel));
  };
  var q = function (sel, root) {
    return (root || document).querySelector(sel);
  };

  const payments = qa("[data-invoice-payment]");
  if (payments.length) {
    const channel = typeof BroadcastChannel === "function" ? new BroadcastChannel("meterzone-invoice-payments") : null;
    function displayPayment(url, paid, revision) {
      for (const badge of qa("[data-status-for]")) {
        if (badge.dataset.statusFor !== url || badge.dataset.revision !== revision) continue;
        badge.dataset.paid = String(paid);
        const statusLabel = paid ? "Оплачен" : badge.dataset.sent === "true" ? "Отправлен" : "Не отправлен";
        badge.title = statusLabel;
        badge.setAttribute("aria-label", badge.textContent + " · " + statusLabel);
      }
      for (const button of payments) {
        if (button.dataset.invoicePayment !== url || button.dataset.revision !== revision) continue;
        button.setAttribute("aria-pressed", String(paid));
        button.querySelector("[data-payment-label]").textContent = paid ? "Оплачено" : "Не оплачено";
        button.nextElementSibling.textContent = "";
        button.querySelector(".invoice-payment-unpaid").textContent = "Не оплачено";
        button.parentElement.querySelector("[data-payment-detail]").textContent = "";
      }
    }
    if (channel) channel.onmessage = ({data}) => {
      if (typeof data?.paid === "boolean") displayPayment(data.url, data.paid, data.revision);
    };
    for (const button of payments) {
      button.addEventListener("click", async () => {
        const url = button.dataset.invoicePayment;
        const paid = button.getAttribute("aria-pressed") !== "true";
        const status = button.nextElementSibling;
        button.disabled = true;
        status.textContent = "Сохранение…";
        try {
          const response = await fetch(url, {method:"POST", body:new URLSearchParams({paid:paid ? "1" : "0", revision:button.dataset.revision})});
          if (!response.ok) throw new Error((await response.text()).trim());
          const revision = button.dataset.revision;
          displayPayment(url, paid, revision);
          channel?.postMessage({url, paid, revision});
        } catch (err) {
          status.textContent = err.message || "Не удалось сохранить оплату";
          showFormNotice(status.textContent);
        } finally {
          button.disabled = false;
        }
      });
    }
  }

  // Переход на страницу возможен в пределах одного документа или одного
  // сеанса браузера: судим по адресу, а заодно по метке времени.
  var monthScrollStorage = "meterzone-month-pick";
  var monthScrollWindow = 60000;
  var smooth = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches ? false : true;

  function parseVal(raw) {
    if (raw == null) return null;
    var s = String(raw)
      .replace(/\u00a0/g, "")
      .replace(/\s/g, "")
      .replace(",", ".");
    if (!s) return null;
    var n = Number(s);
    return isFinite(n) ? n : null;
  }

  function round3(v) { return Math.round(v * 1000) / 1000; }

  function fmt(v) {
    var r = round3(v);
    var s = r.toFixed(3).replace(/\.?0+$/, "");
    return s.replace(".", ",");
  }

  function recalcReadings() {
    var inputs = qa(".meter-input input[data-meter]");
    if (!inputs.length) return;
    var own = {};
    inputs.forEach(function (input) {
      var prev = parseVal(input.getAttribute("data-prev"));
      var val = parseVal(input.value);
      var id = input.getAttribute("data-meter");
      var d = null;
      if (val != null && prev != null && val >= prev) {
        d = round3(val - prev);
      }
      own[id] = d;
      var out = q(".meter-diff [data-diff='" + id + "']");
      if (out) out.textContent = d == null ? "—" : fmt(d);
    });
    qa("[data-net-parent]").forEach(function (span) {
      var id = span.getAttribute("data-net-parent");
      var value = own[id];
      if (value == null) {
        span.textContent = "—";
        return;
      }
      inputs.forEach(function (input) {
        if (input.getAttribute("data-parent-meter") === id) {
          var c = own[input.getAttribute("data-meter")];
          if (c != null) value -= c;
        }
      });
      span.textContent = value >= 0 ? fmt(value) : "—";
    });
    recalcTotals();
  }

  // Итоги месяца на странице: пересчитываем по введённым значениям.
  function recalcTotals() {
    var water = 0, energy = 0, hasWater = false, hasEnergy = false;
    qa(".section").forEach(function (section) {
      var unit = q(".unit-label", section);
      var isWater = unit && unit.textContent.indexOf("куб") === 0;
      qa(".meter", section).forEach(function (row) {
        if (row.classList.contains("is-sub")) return;
        var input = q(".meter-input input[data-meter]", row);
        if (!input) return;
        var prev = parseVal(input.getAttribute("data-prev"));
        var val = parseVal(input.value);
        if (prev == null || val == null || val < prev) return;
        var d = round3(val - prev);
        if (isWater) { water = round3(water + d); hasWater = true; }
        else { energy = round3(energy + d); hasEnergy = true; }
      });
    });
    var w = q("[data-water-total]");
    if (w) w.textContent = hasWater ? fmt(water) : "0";
    var e = q("[data-energy-total]");
    if (e) e.textContent = hasEnergy ? fmt(energy) : "0";
  }

  // ---------- автосохранение ----------
  var entryForm = q("form[data-entry]");
  // Статус один и показывается в шапке; ввода показаний это тоже касается.
  var statusBox = q("[data-save-status]");
  var pending = {}; // key -> функция отправки, выполняется по таймеру
  var saveSeq = 0;
  var failedMeters = new Set();
  var inflight = 0; // сколько запросов сохранения сейчас в пути
  function track(promise) {
    inflight++;
    var done = function () { inflight = Math.max(0, inflight - 1); };
    promise.then(done, done);
    return promise;
  }

  // Сообщение в шапке живёт несколько секунд и исчезает: постоянной
  // надписи «Показания сохраняются» больше нет.
  var statusTimer = 0;
  function setStatus(text, kind) {
    if (!statusBox) return;
    statusBox.textContent = text || "";
    statusBox.setAttribute("data-state", kind || "");
    statusBox.hidden = !text;
    clearTimeout(statusTimer);
    if (!text || kind === "error") return;
    statusTimer = setTimeout(function () {
      statusBox.hidden = true;
      statusBox.textContent = "";
    }, 4000);
  }

  function markSaving() {
    saveSeq++;
    setStatus("Сохранение…", "saving");
  }

  function markSaved() {
    saveSeq = Math.max(0, saveSeq - 1);
    if (saveSeq > 0) return;
    var d = new Date();
    var hh = String(d.getHours()).padStart(2, "0");
    var mm = String(d.getMinutes()).padStart(2, "0");
    setStatus("Сохранено " + hh + ":" + mm, "ok");
  }

  function markFailed(msg) {
    saveSeq = Math.max(0, saveSeq - 1);
    setStatus("Не сохранено: " + (msg || "ошибка"), "error");
  }

  function send(url, bodyOf) {
    var body = bodyOf();
    markSaving();
    var operation = track(fetch(url, {
      method: "POST",
      headers: { "Content-Type": "application/x-www-form-urlencoded;charset=UTF-8", "Accept": "application/json" },
      credentials: "same-origin",
      keepalive: true,
      body: body,
    }).then(function (resp) {
      return resp.json().catch(function () { return {}; }).then(function (data) {
        if (!resp.ok) throw new Error(data.error || "ошибка сохранения");
        markSaved();
        return data;
      });
    }).catch(function (err) {
      markFailed(err.message);
      throw err;
    }));
    return operation;
  }

  function flushPending() {
    Object.keys(pending).forEach(function (key) {
      clearTimeout(pending[key].timer);
      pending[key].save();
    });
  }

  // Перед PDF или печатью дожидаемся, пока автосохранение дошлёт данные.
  function waitForSaves() {
    flushPending();
    return new Promise(function (resolve) {
      (function wait() {
        if (inflight === 0 && !Object.keys(pending).length) {
          if (failedMeters.size) showFormNotice("Проверьте несохранённые показания перед продолжением.");
          resolve(failedMeters.size === 0);
          return;
        }
        setTimeout(wait, 100);
      })();
    });
  }

  function formField(name, value) {
    return encodeURIComponent(name) + "=" + encodeURIComponent(value);
  }

  if (entryForm) {
    var objectID = entryForm.getAttribute("data-object");
    var period = entryForm.getAttribute("data-period");
    var baseURL = "/o/" + encodeURIComponent(objectID) + "/save?m=" + encodeURIComponent(period);

    function meterKey(input) {
      return "v:" + input.getAttribute("data-meter");
    }

    function validateMeter(input) {
      var wrap = input.closest(".meter");
      var errEl = wrap ? q(".meter-error", wrap) : null;
      var prev = parseVal(input.getAttribute("data-prev"));
      var val = parseVal(input.value);
      var bad = false;
      if (wrap) wrap.classList.remove("is-invalid");
      if (errEl) errEl.remove();
      if (input.value.trim() !== "" && prev != null && val != null && val < prev) {
        bad = true;
        if (wrap) {
          wrap.classList.add("is-invalid");
          var nameEl = q(".meter-name", wrap);
          if (nameEl) {
            nameEl.insertAdjacentHTML("afterend", '<p class="meter-error">Меньше предыдущего — проверьте число.</p>');
          }
        }
      }
      return bad;
    }

    // Проверяем значение без перерисовки сообщения — для подсветки на лету.
    function invalidMeter(input) {
      var prev = parseVal(input.getAttribute("data-prev"));
      var val = parseVal(input.value);
      return input.value.trim() !== "" && prev != null && val != null && val < prev;
    }

    qa(".meter-input input[data-meter]", entryForm).forEach(function (input) {
      var key = meterKey(input);
      var draftKey = "reading:" + objectID + ":" + period + ":" + key;
      var active = false;
      var savedValue = input.value;
      var revisionField = entryForm.elements.namedItem("rev_" + input.dataset.meter);
      function remember() {
        try { sessionStorage.setItem(draftKey, JSON.stringify({value:input.value, revision:input.dataset.revision})); } catch (_) {}
      }
      function forget() { try { sessionStorage.removeItem(draftKey); } catch (_) {} }
      function save() {
        if (pending[key]) clearTimeout(pending[key].timer);
        delete pending[key];
        if (active) return;
        if (validateMeter(input)) { failedMeters.add(key); return; }
        var value = input.value;
        if (value === savedValue) { failedMeters.delete(key); forget(); return; }
        active = true;
        send(baseURL, function () {
          return [formField("meter",input.dataset.meter),formField("value",value.trim()),formField("revision",input.dataset.revision)].join("&");
        }).then(function (data) {
          failedMeters.delete(key);
          input.dataset.revision = data.revision;
          revisionField.value = data.revision;
          savedValue = value;
          active = false;
          if (input.value !== value) { remember(); save(); } else { forget(); }
        }).catch(function () { failedMeters.add(key); active = false; });
      }
      input.addEventListener("input", function () {
        remember();
        if (pending[key]) clearTimeout(pending[key].timer);
        pending[key] = {save:save,timer:setTimeout(save,700)};
        validateMeter(input);
      });
      input.addEventListener("change",save);
      try {
        var draft=JSON.parse(sessionStorage.getItem(draftKey));
        if (draft && draft.value === savedValue) forget();
        else if (draft && draft.revision === input.dataset.revision) {input.value=draft.value; save();}
        else if (draft) {setStatus("В другой вкладке изменено показание. Проверьте значение перед вводом.","error");}
      } catch (_) {}
    });

    // Уход со страницы: досылаем несохранённое.
    window.addEventListener("pagehide", function () { flushPending(); });
  }

  function recalcAll() {
    recalcReadings();
  }

  document.addEventListener("input", function (e) {
    if (!e.target || !e.target.matches) return;
    if (e.target.matches(".meter-input input[data-meter]")) {
      recalcAll();
    }
  });

  // Разрешаем цифры, запятую, точку и пробелы; никаких букв и e-нотации.
  qa(".meter-input input[data-meter]").forEach(function (input) {
    input.addEventListener("beforeinput", function (e) {
      if (e.data && /[^0-9.,\s]/.test(e.data)) {
        e.preventDefault();
      }
    });
  });

  recalcAll();

  // Форма работает на автосохранении: Enter не должен перезагружать страницу.
  qa("form[data-entry]").forEach(function (form) {
    form.addEventListener("submit", function (e) {
      if (!e.submitter || !e.submitter.hasAttribute("data-allow-submit")) {
        e.preventDefault();
        var next = q(".meter-input input[data-meter]:focus", form);
        if (next) next.blur();
      }
    });
  });

  var resetDialog = q("#reset-dialog");
  if (resetDialog) {
    var resetWord = q("[name=confirmation]", resetDialog);
    var resetSubmit = q("[type=submit]", resetDialog);
    q("[data-open-reset]").addEventListener("click", function () {
      resetWord.value = "";
      resetSubmit.disabled = true;
      resetDialog.showModal();
    });
    q("[data-cancel-reset]", resetDialog).addEventListener("click", function () {
      resetDialog.close();
    });
    resetWord.addEventListener("input", function () {
      resetSubmit.disabled = resetWord.value !== "RESET";
    });
  }

  // Перед отправкой письма дожидаемся автосохранения.
  qa("form[data-send-report]").forEach(function (form) {
    form.addEventListener("submit", function (e) {
      if (inflight === 0 && !Object.keys(pending).length && failedMeters.size === 0) return;
      e.preventDefault();
      waitForSaves().then(function (ok) { if (ok) form.requestSubmit(e.submitter || undefined); });
    });
  });

  // PDF и печать показывают уже сохранённые показания.
  qa("[data-wait-save]").forEach(function (link) {
    link.addEventListener("click", function (e) {
      if (inflight === 0 && !Object.keys(pending).length && failedMeters.size === 0) return;
      e.preventDefault();
      var href = link.getAttribute("href");
      waitForSaves().then(function (ok) { if (ok) window.location.href = href; });
    });
  });

  qa("[data-print]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      window.print();
    });
  });

  qa("[data-autosubmit]").forEach(function (el) {
    el.addEventListener("change", function () {
      if (el.form) el.form.submit();
    });
  });

  qa("[data-month-pick]").forEach(function (sel) {
    sel.addEventListener("change", function () {
      var hidden = q('input[type="hidden"][name="m"]', sel.form);
      if (hidden) hidden.value = sel.value;
      if (sel.form) sel.form.submit();
    });
  });

  // Выбор месяца на главной: помним, что месяц только что выбран,
  // и после перезагрузки мягко прокручиваем к вводу показаний.
  qa("[data-month-pick]").forEach(function (cell) {
    if (!cell.getAttribute("href")) return;
    cell.addEventListener("click", function () {
      try { window.sessionStorage.setItem(monthScrollStorage, String(Date.now())); } catch (e) {}
    });
  });

  // Браузер может восстановить прежнюю позицию прокрутки — она не нужна:
  // сразу после выбора месяца экран должен стоять на вводе показаний.
  try {
    if (window.sessionStorage.getItem(monthScrollStorage) && "scrollRestoration" in window.history) {
      window.history.scrollRestoration = "manual";
    }
  } catch (e) {}

  (function scrollToEntryAfterMonthPick() {
    var stamp = 0;
    try { stamp = Number(window.sessionStorage.getItem(monthScrollStorage) || 0); } catch (e) {}
    try { window.sessionStorage.removeItem(monthScrollStorage); } catch (e) {}
    if (!stamp || Date.now() - stamp > monthScrollWindow) return;
    var target = q("[data-entry-main]");
    if (!target) return;
    // Даём странице разложиться (шрифты и размеры), затем прокручиваем.
    var done = false;
    function go() {
      if (done) return;
      done = true;
      target.scrollIntoView({ behavior: smooth ? "smooth" : "auto", block: "start" });
    }
    if (document.readyState === "complete") {
      window.requestAnimationFrame(function () { window.requestAnimationFrame(go); });
    } else {
      window.addEventListener("load", go, { once: true });
    }
    if (document.fonts && document.fonts.ready) document.fonts.ready.then(go).catch(function () {});
    setTimeout(go, 400);
  })();

  // Плитки объектов: активный объект показываем в начале ленты.
  qa(".objectrail-scroll").forEach(function (rail) {
    var active = q(".object-tile.is-active", rail);
    if (active) rail.scrollLeft = Math.max(0, active.offsetLeft - 6);
  });

  // Полоса месяцев: выбранный месяц ставим к левому краю, остальные — прокруткой.
  qa("[data-month-strip]").forEach(function (strip) {
    var userScrolled = false;
    function centerSelected() {
      if (userScrolled) return;
      var cells = qa(".month-cell", strip);
      var selected = q(".month-cell.is-selected", strip);
      if (!cells.length || !selected) return;
      // Выбранный месяц ставим по центру. Крайние месяцы прижимаются к краю:
      // левее января прокручивать нечего, и он остаётся слева целиком.
      var max = strip.scrollWidth - strip.clientWidth;
      if (max <= 0) return;
      var target = selected.offsetLeft - (strip.clientWidth - selected.offsetWidth) / 2;
      strip.scrollLeft = Math.max(0, Math.min(target, max));
    }
    // До первого кадра браузер ещё не знает ширину ленты — ждём раскладку.
    window.requestAnimationFrame(function () {
      window.requestAnimationFrame(centerSelected);
    });
    // Пользователь сам дёрнул полосу — больше не переставляем.
    ["wheel", "touchstart", "pointerdown", "keydown"].forEach(function (name) {
      strip.addEventListener(name, function () { userScrolled = true; }, { passive: true });
    });
    qa(".month-mobile-arrow", strip.parentNode).forEach(function (arrow) {
      arrow.addEventListener("click", function () { userScrolled = true; });
    });
    window.addEventListener("load", centerSelected);
    if (document.fonts && document.fonts.ready) document.fonts.ready.then(centerSelected).catch(function () {});
    setTimeout(centerSelected, 300);
    strip.addEventListener("wheel", function (e) {
      if (Math.abs(e.deltaY) > Math.abs(e.deltaX)) {
        e.preventDefault();
        strip.scrollLeft += e.deltaY;
      }
    }, { passive: false });
  });
  // Клик по столбцу диаграммы: подсветить строку журнала и прокрутить к ней.
  qa(".chart-col[data-month]").forEach(function (col) {
    function pick() {
      var m = col.getAttribute("data-month");
      var row = document.querySelector('.jrow[data-period="' + m + '"]');
      if (!row) return;
      qa(".jrow.is-picked").forEach(function (r) { r.classList.remove("is-picked"); });
      qa(".chart-col.is-picked").forEach(function (c) { c.classList.remove("is-picked"); });
      row.classList.add("is-picked");
      col.classList.add("is-picked");
      var top = row.getBoundingClientRect().top + window.scrollY - 78;
      window.scrollTo({ top: Math.max(0, top), behavior: "smooth" });
    }
    col.addEventListener("click", pick);
    col.addEventListener("keydown", function (e) {
      if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        pick();
      }
    });
  });

  // Быстрая подстановка готового адреса из карточки объекта.
  qa("[data-fill-email]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var input = q("#report_email") || q("input[name=email]");
      if (!input) return;
      input.value = btn.getAttribute("data-fill-email");
      input.focus();
      qa(".chip-btn.is-active").forEach(function (b) { b.classList.remove("is-active"); });
      btn.classList.add("is-active");
    });
  });

  // Подстановка адреса при выборе «Вода / Электроэнергия».
  qa("[data-scope-email]").forEach(function (sel) {
    sel.addEventListener("change", function () {
      var opt = sel.options[sel.selectedIndex];
      var email = opt ? opt.getAttribute("data-email") : "";
      var input = q('input[name="email"]', sel.form);
      if (input && email) input.value = email;
    });
  });

  // Печать сразу после открытия предпросмотра (?print=1).
  if (new URLSearchParams(window.location.search).get("print") === "1" && q(".doc-sheet")) {
    setTimeout(function () { window.print(); }, 500);
  }

  // Переключатель «за месяц / за период».
  var kindRadios = qa('input[name="kind"]');
  function syncKind() {
    var current = null;
    kindRadios.forEach(function (r) {
      if (r.checked) current = r.value;
    });
    qa(".period-block").forEach(function (block) {
      block.classList.toggle("is-visible", block.getAttribute("data-period") === current);
    });
  }
  kindRadios.forEach(function (r) {
    r.addEventListener("change", syncKind);
  });
  syncKind();

  // Переключение темы.
  var themeBtn = q("[data-theme-toggle]");
  function applyTheme(theme) {
    document.documentElement.setAttribute("data-theme", theme);
    try { localStorage.setItem("indextro-theme", theme); } catch (e) {}
    var meta = q('meta[name="theme-color"]');
    if (meta) meta.setAttribute("content", theme === "dark" ? "#101312" : "#f6f6f2");
    if (themeBtn) {
      themeBtn.setAttribute("aria-label", theme === "dark" ? "Включить светлую тему" : "Включить тёмную тему");
      themeBtn.setAttribute("title", theme === "dark" ? "Светлая тема" : "Тёмная тема");
    }
  }
  if (themeBtn) {
    applyTheme(document.documentElement.getAttribute("data-theme") || "light");
    themeBtn.addEventListener("click", function () {
      var now = document.documentElement.getAttribute("data-theme") === "dark" ? "light" : "dark";
      applyTheme(now);
    });
  }

  // Сообщение исчезает само.
  var flash = q(".flash");
  if (flash) {
    setTimeout(function () {
      flash.style.transition = "opacity .4s ease";
      flash.style.opacity = "0";
      setTimeout(function () {
        flash.remove();
      }, 450);
    }, 4500);
  }

  // ---------- прибор учёта прямо в карточке объекта ----------
  document.documentElement.setAttribute("data-js", "1");
  function syncReplacement(form) {
    var select = form.elements.replaces_id;
    if (!select) return;
    var current = form.elements.id ? form.elements.id.value : "0";
    Array.from(select.options).slice(1).forEach(function (opt) {
      opt.disabled = opt.dataset.resource !== form.elements.resource.value ||
        opt.value === current || (opt.dataset.successor !== "0" && opt.dataset.successor !== current);
      opt.hidden = opt.disabled;
      if (opt.selected && opt.disabled) select.value = "0";
    });
  }
  qa('select[name="replaces_id"]').forEach(function (el) {
    syncReplacement(el.form);
    el.form.addEventListener("change", function (event) {
      if (event.target.name === "resource") syncReplacement(event.currentTarget);
    });
  });
  (function meterInline() {
      var panel = q("[data-meter-inline]");
      if (!panel) return;
      var form = q("form", panel);
      var idField = q("[data-meter-id]", panel);
      var title = q("[data-meter-inline-title]", panel);
      var saveBtn = q("[data-meter-save]", panel);
      var openBtn = q("[data-meter-open]");


      function open(mode, data) {
        form.reset();
        data = data || {};
        var isDup = mode === "new" && data.parent_id && String(data.parent_id) !== "0";
        panel.classList.add("is-open");
        if (title) {
          title.textContent = mode === "edit" ? "Изменить прибор"
            : (isDup ? "Дублирующий счётчик" : "Новый прибор");
        }
        if (saveBtn) saveBtn.textContent = mode === "edit" ? "Сохранить прибор" : "Добавить прибор";
        if (openBtn) openBtn.style.display = mode === "edit" ? "none" : "";
        var archive = q("[data-meter-archive]", form);
        archive.hidden = mode !== "edit" || data.archived;
        if (!archive.hidden) archive.formAction = "/meters/" + data.id + "/archive";
        if (mode === "edit") {
          if (idField) idField.value = data.id || "0";
          setVal("resource", data.resource);
          setVal("label", data.label);
          setVal("brand", data.brand);
          setVal("serial", data.serial);
          setVal("start_value", data.start_value);
          setVal("installed_on", data.installed_on);
          setVal("parent_id", data.parent_id);
          setVal("sort", data.sort);
        } else {
          if (idField) idField.value = "0";
          if (data.resource) setVal("resource", data.resource);
          setVal("label", data.label || "");
          setVal("parent_id", data.parent_id || "0");
        }
        setVal("replaces_id", data.replaces_id || "0");
        syncReplacement(form);
        if (window.__meterDupSync && form) window.__meterDupSync(form);
        var first = q("select, input[type=text]", panel);
        if (first && mode === "edit") first.focus();
        panel.scrollIntoView({ block: mode === "edit" ? "center" : "start", behavior: "smooth" });
      }

      function setVal(name, value) {
        var el = q('[name="' + name + '"]', form);
        if (el) el.value = value == null ? "" : String(value);
      }

      function close() {
        panel.classList.remove("is-open");
        form.reset();
        form = q("form", panel);
        idField = q("[data-meter-id]", panel);
        saveBtn = q("[data-meter-save]", panel);
        title = q("[data-meter-inline-title]", panel);
        if (openBtn) openBtn.style.display = "";
      }

      if (openBtn) {
        openBtn.addEventListener("click", function () { open("new"); });
      }

      qa("[data-meter-cancel]").forEach(function (btn) {
        btn.addEventListener("click", close);
      });

      qa("[data-meter-edit]").forEach(function (btn) {
        btn.addEventListener("click", function () {
          var id = btn.getAttribute("data-meter-edit");
          var row = btn.closest(".meter-row");
          open("edit", {
            id: id,
            resource: row ? (row.getAttribute("data-resource") || "") : "",
            label: row ? (row.getAttribute("data-label") || "") : "",
            brand: row ? (row.getAttribute("data-brand") || "") : "",
            serial: row ? (row.getAttribute("data-serial") || "") : "",
            start_value: row ? (row.getAttribute("data-start") || "") : "",
            installed_on: row ? (row.getAttribute("data-installed") || "") : "",
            archived: row && row.classList.contains("is-archived"),
            replaces_id: row ? row.dataset.replaces : "0",
            parent_id: row ? (row.getAttribute("data-parent") || "0") : "0",
            sort: row ? (row.getAttribute("data-sort") || "0") : "0"
          });
        });
      });

      // «+ дублирующий» у прибора: открываем ту же форму здесь, в карточке
      // объекта, с уже выбранным расчётным счётчиком. Отдельная страница
      // не нужна — основные блоки объекта остаются на месте.
      qa("[data-meter-dup]").forEach(function (btn) {
        btn.addEventListener("click", function () {
          var row = btn.closest(".meter-row");
          open("new", {
            resource: "energy",
            parent_id: btn.getAttribute("data-meter-dup") || "0",
            label: row ? (row.getAttribute("data-label") || "") : ""
          });
        });
      });
  })();

  // --------------------------------------------------------------------
  // --------------------------------------------------------------------

  // Уведомление в шапке исчезает само.
  // Сообщение о будущем месяце показываем как обычное уведомление.
  (function () {
    var note = q(".note");
    var stack = q("[data-page-flash]");
    if (!note || !stack) return;
    var box = document.createElement("div");
    box.className = "page-flash is-note";
    box.setAttribute("role", "status");
    box.textContent = note.textContent.trim();
    stack.appendChild(box);
    note.remove();
  })();

  document.querySelectorAll("[data-page-flash] .page-flash").forEach(function (el) {
    setTimeout(function () {
      el.classList.add("is-hide");
      setTimeout(function () { el.remove(); }, 300);
    }, 4200);
  });
})();

/* 1.5.1: колесо года, автоподстановка расчётного, блок дублирующего в форме. */
(function () {
  "use strict";

  var q = function (sel, root) { return (root || document).querySelector(sel); };
  var qa = function (sel, root) {
    return Array.prototype.slice.call((root || document).querySelectorAll(sel));
  };

  function parseNum(raw) {
    if (raw == null) return null;
    var s = String(raw).replace(/\u00a0/g, "").replace(/\s/g, "").replace(",", ".");
    if (!s) return null;
    var n = Number(s);
    return isFinite(n) ? n : null;
  }
  function fmt(v) {
    var s = (Math.round(v * 1000) / 1000).toFixed(3).replace(/\.?0+$/, "");
    return s.replace(".", ",");
  }

  // --- колесо года -------------------------------------------------------
  var toggle = q("[data-year-toggle]");
  var wheel = q("[data-year-wheel]");
  if (toggle && wheel) {
    function centerYear() {
      var cur = q(".yw-item.is-current", wheel);
      if (!cur) return;
      wheel.style.scrollBehavior = "auto";
      wheel.scrollTop = cur.offsetTop - (wheel.clientHeight - cur.offsetHeight) / 2;
      wheel.style.scrollBehavior = "";
    }
    var band = document.querySelector("[data-year-band]");
    function open(show) {
      wheel.hidden = !show;
      if (band) band.hidden = !show;
      toggle.setAttribute("aria-expanded", show ? "true" : "false");
      if (show) requestAnimationFrame(centerYear);
    }
    toggle.addEventListener("click", function (e) {
      e.stopPropagation();
      open(wheel.hidden);
    });
    document.addEventListener("click", function (e) {
      if (!wheel.hidden && !wheel.contains(e.target) && e.target !== toggle) open(false);
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape") open(false);
    });
  }

  // --- выбор года в журнале ----------------------------------------------
  var jyBtn = q("[data-jyear-toggle]");
  var jyPop = q("[data-jyear-pop]");
  if (jyBtn && jyPop) {
    function jyOpen(show) {
      jyPop.hidden = !show;
      jyBtn.setAttribute("aria-expanded", show ? "true" : "false");
    }
    jyBtn.addEventListener("click", function (e) {
      e.stopPropagation();
      jyOpen(jyPop.hidden);
    });
    document.addEventListener("click", function (e) {
      if (!jyPop.hidden && !jyPop.contains(e.target) && !jyBtn.contains(e.target)) jyOpen(false);
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape") jyOpen(false);
    });
  }
  // --- выбор месяца на телефоне: поле со списком -------------------------
  // Список прокручивается, выбранный месяц стоит посередине, края списка
  // плавно растворяются (это делает CSS-маска).
  var mPick = q("[data-mpick]");
  var mPickBtn = q("[data-mpick-toggle]", mPick);
  var mPickPop = q("[data-mpick-pop]", mPick);
  var mPickList = q("[data-mpick-list]", mPick);
  if (mPickBtn && mPickPop && mPickList) {
    // Окно стоит центром на кнопке. Если сверху не хватает места (страница
    // прокручена), прижимаем его к шапке, чтобы оно не уезжало за экран.
    var mpPlace = function () {
      var r = mPickBtn.getBoundingClientRect();
      var h = mPickPop.offsetHeight;
      var bar = q(".topbar");
      var minTop = (bar ? bar.getBoundingClientRect().bottom : 0) + 2;
      var maxTop = window.innerHeight - h - 8;
      var top = r.top + r.height / 2 - h / 2;
      if (top < minTop) top = minTop;
      if (top > maxTop) top = maxTop;
      mPickPop.style.transform = "none";
      mPickPop.style.top = Math.round(top - r.top) + "px";
    };
    // Акцент (зелёная строка) идёт за центральной строкой: она же та,
    // что стоит на месте кнопки и на которую перейдём по тапу.
    var mpMark = function () {
      var lr = mPickList.getBoundingClientRect();
      var mid = lr.top + lr.height / 2;
      var best = null, dist = 1e9;
      qa(".mpick-item", mPickList).forEach(function (row) {
        var r = row.getBoundingClientRect();
        var d = Math.abs(r.top + r.height / 2 - mid);
        if (d < dist) { dist = d; best = row; }
      });
      qa(".mpick-item.is-center", mPickList).forEach(function (row) {
        row.classList.remove("is-center");
      });
      if (best) best.classList.add("is-center");
    };
    var mpCenter = function () {
      var cur = q(".mpick-item.is-on", mPickList) ||
        mPickList.children[Math.floor(mPickList.children.length / 2)];
      if (!cur) return;
      mPickList.style.scrollBehavior = "auto";
      mPickList.scrollTop = cur.offsetTop - (mPickList.clientHeight - cur.offsetHeight) / 2;
      mPickList.style.scrollBehavior = "";
      mpMark();
    };
    var mpOpen = function (show) {
      mPickPop.hidden = !show;
      mPick.classList.toggle("is-open", show);
      mPickBtn.setAttribute("aria-expanded", show ? "true" : "false");
      if (!show) return;
      mpPlace();
      window.requestAnimationFrame(mpCenter);
    };
    var mpRaf = 0;
    mPickList.addEventListener("scroll", function () {
      if (mpRaf) return;
      mpRaf = window.requestAnimationFrame(function () {
        mpRaf = 0;
        mpMark();
      });
    }, { passive: true });
    mPickBtn.addEventListener("click", function (e) {
      e.stopPropagation();
      mpOpen(mPickPop.hidden);
    });
    document.addEventListener("click", function (e) {
      if (!mPickPop.hidden && !mPick.contains(e.target)) mpOpen(false);
    });
    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape") mpOpen(false);
    });
    window.addEventListener("resize", function () {
      if (mPickPop.hidden) return;
      mpPlace();
      mpCenter();
    });
  }


  // --- автоподстановка расчётного из дублирующего ------------------------
  var subs = qa(".meter-input input[data-meter][data-parent-meter]");
  if (subs.length) {
    subs.forEach(function (child) {
      var parentId = child.getAttribute("data-parent-meter");
      var offset = parseNum(child.getAttribute("data-offset"));
      var parent = q('.meter-input input[data-meter][data-meter="' + parentId + '"]');
      if (!parent || offset == null) return;
      function sync() {
        var v = parseNum(child.value);
        if (v == null) return;
        var manual = parent.getAttribute("data-auto") === "0";
        var empty = String(parent.value).trim() === "";
        if (manual && !empty) return; // расчётный правили руками — не трогаем
        parent.value = fmt(v + offset);
        parent.setAttribute("data-auto", "1");
        parent.classList.add("is-auto");
        parent.dispatchEvent(new Event("input", { bubbles: true }));
      }
      child.addEventListener("input", sync);
      parent.addEventListener("input", function (e) {
        if (e.isTrusted) parent.setAttribute("data-auto", "0");
      });
      if (parent.getAttribute("data-auto") === null && String(parent.value).trim() === "") {
        parent.setAttribute("data-auto", "1");
      }
    });
  }

  // --- форма прибора: дублирующий счётчик --------------------------------
  // Обработчики делегированы документу: встроенная форма прибора в карточке
  // объекта пересоздаётся, и прямые обработчики на её полях терялись.
  var dupSync = (function () {
    function formOf(el) {
      return (el && el.closest && el.closest("form")) || document;
    }

    function updateDelta(form) {
      var delta = q("[data-dup-delta]", form);
      if (!delta) return;
      var ref = q("[data-dup-ref]", form);
      var sub = q("[data-dup-dup]", form);
      var a = parseNum(ref && ref.value);
      var b = parseNum(sub && sub.value);
      if (a == null || b == null) { delta.hidden = true; return; }
      var d = Math.round((b - a) * 1000) / 1000;
      var sign = d > 0 ? "+" : (d < 0 ? "−" : "");
      var note = d > 0 ? "дублирующий больше расчётного"
        : (d < 0 ? "дублирующий меньше расчётного" : "показания совпадают");
      delta.hidden = false;
      delta.innerHTML = "Разница <b>" + sign + fmt(Math.abs(d)) + "</b> — " + note;
    }

    function sync(form) {
      form = form || document;
      var block = q("[data-dup-block]", form);
      if (!block) return;
      var resource = q('select[name="resource"]', form);
      var sel = q("[data-dup-select]", form);
      var reads = q("[data-dup-reads]", form);
      if (resource) {
        var isEnergy = resource.value === "energy";
        block.hidden = !isEnergy;
        if (!isEnergy && sel) sel.value = "0";
      }
      if (reads && sel) reads.hidden = sel.value === "0" || sel.value === "";
      updateDelta(form);
    }

    document.addEventListener("change", function (e) {
      var t = e.target;
      if (!t || !t.matches) return;
      if (t.matches('select[name="resource"], [data-dup-select]')) sync(formOf(t));
    });
    document.addEventListener("input", function (e) {
      var t = e.target;
      if (!t || !t.matches) return;
      if (t.matches("[data-dup-ref], [data-dup-dup]")) updateDelta(formOf(t));
    });

    // Страницы с готовой формой прибора: приводим блок к текущему ресурсу.
    qa("form").forEach(function (f) {
      if (q("[data-dup-block]", f)) sync(f);
    });
    return sync;
  })();
  window.__meterDupSync = dupSync;
})();
