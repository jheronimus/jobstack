(() => {
  "use strict";

  const DECK_ENDPOINT = "api/deck";
  const VERDICT_ENDPOINT = "api/verdict";
  const BUG_ENDPOINT = "api/bug";
  const UNDO_ENDPOINT = "api/undo";
  const SWIPE_THRESHOLD = 80;
  const VELOCITY_THRESHOLD = 0.6;

  const deckEl = document.getElementById("deck");
  const counterEl = document.getElementById("counter");
  const emptyEl = document.getElementById("empty");
  const emptyNoteEl = document.getElementById("empty-note");
  const refreshBtn = document.getElementById("refresh-btn");
  const errorBannerEl = document.getElementById("error-banner");
  const notePanelEl = document.getElementById("note-panel");
  const noteFormEl = document.getElementById("note-form");
  const noteTextEl = document.getElementById("note-text");
  const noteCancelBtn = document.getElementById("note-cancel");
  const noteSubmitBtn = document.getElementById("note-submit");
  const btnNope = document.getElementById("btn-nope");
  const btnLike = document.getElementById("btn-like");
  const btnBug = document.getElementById("btn-bug");
  const btnUndo = document.getElementById("btn-undo");

  let cards = [];        // deck data
  let remainingToday = 0;
  let busy = false;      // in-flight request / animation
  let undoStack = [];    // last actions: { action, card }

  function esc(s) {
    return String(s == null ? "" : s)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }

  function relativeTime(iso) {
    const then = new Date(iso);
    const diffSec = Math.max(0, Math.floor((Date.now() - then.getTime()) / 1000));
    if (diffSec < 60) return "только что";
    const min = Math.floor(diffSec / 60);
    if (min < 60) return `${min} мин назад`;
    const hrs = Math.floor(min / 60);
    if (hrs < 24) return `${hrs} ч назад`;
    const days = Math.floor(hrs / 24);
    return `${days} дн назад`;
  }

  function bodyHtml(body) {
    if (!body) return "";
    const items = String(body)
      .split("\n")
      .map((s) => s.trim())
      .filter(Boolean);
    if (items.length === 0) return "";
    const list = items.map((s) => `<li>${esc(s.replace(/^[-•]\s*/, ""))}</li>`).join("");
    return `<ul>${list}</ul>`;
  }

  function metaLine(card) {
    return [card.work_mode, card.salary, card.location].filter(Boolean).join(" · ");
  }

  function topOfDeck() {
    return deckEl.lastElementChild;
  }

  function relayout() {
    const nodes = Array.from(deckEl.children);
    nodes.forEach((el, i) => {
      if (i === nodes.length - 1) {
        el.style.zIndex = 10;
        el.style.transform = "";
        el.dataset.depth = "0";
      } else if (nodes.length - 1 - i <= 2) {
        el.style.zIndex = 10 - (nodes.length - 1 - i);
        el.dataset.depth = String(nodes.length - 1 - i);
        el.style.transform = "";
      } else {
        el.style.zIndex = 1;
        el.dataset.depth = "4";
      }
    });
  }

  function stampVisible(el, dx) {
    const yes = el.querySelector(".stamp.yes");
    const no = el.querySelector(".stamp.no");
    const strength = Math.min(1, Math.abs(dx) / SWIPE_THRESHOLD);
    if (yes && no) {
      yes.style.opacity = dx > 0 ? strength : 0;
      no.style.opacity = dx < 0 ? strength : 0;
    }
  }

  function drag(el) {
    let startX = 0;
    let startY = 0;
    let dragging = false;
    let dx = 0;
    let dy = 0;
    let lastMoveAt = 0;
    let lastDx = 0;

    const onDown = (e) => {
      if (busy) return;
      if (e.target.closest("a, button, .card-link")) return;
      dragging = true;
      startX = e.clientX;
      startY = e.clientY;
      dx = 0;
      dy = 0;
      lastMoveAt = e.timeStamp;
      lastDx = 0;
      el.classList.add("dragging");
      el.classList.remove("animate");
      el.setPointerCapture(e.pointerId);
    };

    const onMove = (e) => {
      if (!dragging) return;
      dx = e.clientX - startX;
      dy = e.clientY - startY;
      const rot = Math.max(-18, Math.min(18, dx * 0.05));
      el.style.transform = `translate(${dx}px, ${dy}px) rotate(${rot}deg)`;
      const dt = Math.max(1, e.timeStamp - lastMoveAt);
      lastDx = (dx - lastDx) / dt;
      lastMoveAt = e.timeStamp;
      stampVisible(el, dx);
    };

    const onUp = (e) => {
      if (!dragging) return;
      dragging = false;
      el.classList.remove("dragging");
      if (Math.abs(dx) > SWIPE_THRESHOLD || Math.abs(lastDx) > VELOCITY_THRESHOLD) {
        commit(dx > 0 ? "yes" : "no");
      } else {
        el.classList.add("animate");
        el.style.transform = "";
        el.style.opacity = "";
        stampVisible(el, 0);
      }
    };

    const onCancel = () => {
      if (!dragging) return;
      dragging = false;
      el.classList.remove("dragging");
      el.classList.add("animate");
      el.style.transform = "";
      el.style.opacity = "";
      stampVisible(el, 0);
    };

    el.addEventListener("pointerdown", onDown);
    el.addEventListener("pointermove", onMove);
    el.addEventListener("pointerup", onUp);
    el.addEventListener("pointercancel", onCancel);
  }

  function createCard(card) {
    const el = document.createElement("div");
    el.className = "card animate";
    el.dataset.adsId = card.ads_id;
    el.dataset.retrievedAt = card.retrieved_at;

    const meta = metaLine(card);
    const linkHtml = card.url
      ? `<a class="card-link" href="${esc(card.url)}" target="_blank" rel="noopener noreferrer">↗</a>`
      : "";

    el.innerHTML = `
      <span class="stamp yes">ПОДХОДИТ</span>
      <span class="stamp no">НЕТ</span>
      <div class="card-header">
        <h2>${esc(card.title)}${card.employer ? `, ${esc(card.employer)}` : ""}</h2>
        ${meta ? `<div class="card-meta">${esc(meta)}</div>` : ""}
        ${linkHtml}
      </div>
      <div class="card-body">${bodyHtml(card.body)}</div>
      <div class="card-footer">
        <span class="card-time"></span>
      </div>`;
    return el;
  }

  function placeCard(card) {
    const el = createCard(card);
    deckEl.appendChild(el);
    el.querySelector(".card-time").textContent = relativeTime(el.dataset.retrievedAt);
  }

  function renderDeck() {
    deckEl.textContent = "";
    cards.forEach((card) => { placeCard(card); });
    relayout();
    if (cards.length > 0) drag(topOfDeck());
    renderCounter();
    renderEmpty();
    refreshTimes();
  }

  function renderCounter() {
    if (counterEl) {
      counterEl.textContent = `В колоде: ${cards.length}`;
    }
  }

  function renderEmpty() {
    const show = cards.length === 0;
    emptyEl.hidden = !show;
    emptyNoteEl.textContent =
      remainingToday > 0
        ? `Сегодня ещё есть ${remainingToday} вакансий — нажмите «Обновить», чтобы забрать следующую партию.`
        : "Все вакансии за сегодня просмотрены. Новые объявления появятся в течение дня.";
  }

  function refreshTimes() {
    document.querySelectorAll(".card-time").forEach((el) => {
      const cardEl = el.closest(".card");
      if (cardEl && cardEl.dataset.retrievedAt) {
        const label = relativeTime(cardEl.dataset.retrievedAt);
        el.textContent = label;
      }
    });
  }

  function flyOff(direction) {
    const el = topOfDeck();
    if (!el) return;
    const dx = direction === "yes" ? 1 : -1;
    el.classList.add("animate");
    el.style.transform = `translate(${dx * (deckEl.offsetWidth + 220)}px, -40px) rotate(${dx * 22}deg)`;
    el.style.opacity = 0;
    return new Promise((resolve) => {
      let done = false;
      const finish = () => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        el.remove();
        resolve();
      };
      const timer = setTimeout(finish, 600);
      el.addEventListener("transitionend", finish, { once: true });
    });
  }

  function springBack() {
    const el = topOfDeck();
    if (!el) return;
    el.classList.add("animate");
    el.style.transform = "";
    el.style.opacity = "";
    stampVisible(el, 0);
  }

  async function postVerdict(adsId, verdict) {
    const res = await fetch(VERDICT_ENDPOINT, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ ads_id: adsId, verdict }),
    });
    if (!res.ok) {
      const data = await res.json().catch(() => ({}));
      throw new Error(data.error || "Ошибка сохранения");
    }
  }

  function promote() {
    renderCounter();
    renderEmpty();
    if (cards.length > 0) {
      drag(topOfDeck());
      relayout();
    }
  }

  async function commit(direction) {
    if (busy || cards.length === 0) return;
    busy = true;
    const card = cards[cards.length - 1];
    try {
      await postVerdict(card.ads_id, direction === "yes");
      await flyOff(direction);
      cards.pop();
      undoStack.push({ action: "verdict", card });
      updateUndo();
      promote();
    } catch (err) {
      springBack();
      showError(err.message);
    } finally {
      busy = false;
    }
  }

  async function reportBug() {
    if (busy || cards.length === 0) return;
    const note = noteTextEl.value.trim();
    if (!note) {
      noteTextEl.focus();
      return;
    }
    busy = true;
    noteSubmitBtn.disabled = true;
    const card = cards[cards.length - 1];
    try {
      const res = await fetch(BUG_ENDPOINT, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ads_id: card.ads_id, note }),
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || "Ошибка отправки");
      }
      hideNotePanel();
      await flyOff("no");
      cards.pop();
      undoStack.push({ action: "bug", card });
      updateUndo();
      promote();
    } catch (err) {
      showError(err.message);
      noteSubmitBtn.disabled = false;
    } finally {
      busy = false;
    }
  }

  async function loadDeck() {
    busy = true;
    refreshBtn.disabled = true;
    try {
      const res = await fetch(DECK_ENDPOINT, { cache: "no-store" });
      if (!res.ok) throw new Error("Не удалось загрузить карточки");
      const data = await res.json();
      cards = (data.cards || []).slice().reverse();
      remainingToday = data.remaining_today || 0;
      undoStack = [];
      updateUndo();
      renderDeck();
    } catch (err) {
      showError(err.message);
      cards = [];
      remainingToday = 0;
      renderDeck();
    } finally {
      busy = false;
      refreshBtn.disabled = false;
    }
  }

  function updateUndo() {
    btnUndo.disabled = undoStack.length === 0;
  }

  async function undo() {
    if (busy || undoStack.length === 0) return;
    const entry = undoStack[undoStack.length - 1];
    busy = true;
    btnUndo.disabled = true;
    try {
      const res = await fetch(UNDO_ENDPOINT, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ads_id: entry.card.ads_id, action: entry.action }),
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || "Ошибка отмены");
      }
      undoStack.pop();
      cards.push(entry.card);
      renderDeck();
    } catch (err) {
      showError(err.message);
    } finally {
      busy = false;
      updateUndo();
    }
  }

  function showError(msg) {
    errorBannerEl.textContent = msg;
    errorBannerEl.hidden = false;
    clearTimeout(showError._t);
    showError._t = setTimeout(() => { errorBannerEl.hidden = true; }, 4000);
  }

  function showNotePanel() {
    noteTextEl.value = "";
    noteSubmitBtn.disabled = false;
    notePanelEl.hidden = false;
    noteTextEl.focus();
  }
  function hideNotePanel() {
    notePanelEl.hidden = true;
  }

  btnNope.addEventListener("click", () => commit("no"));
  btnLike.addEventListener("click", () => commit("yes"));
  btnBug.addEventListener("click", showNotePanel);
  btnUndo.addEventListener("click", undo);
  noteCancelBtn.addEventListener("click", hideNotePanel);
  noteFormEl.addEventListener("submit", (e) => { e.preventDefault(); reportBug(); });
  refreshBtn.addEventListener("click", loadDeck);

  document.addEventListener("keydown", (e) => {
    if (notePanelEl.hidden === false) return;
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "z") {
      e.preventDefault();
      undo();
      return;
    }
    if (e.key === "ArrowLeft") commit("no");
    if (e.key === "ArrowRight") commit("yes");
  });

  setInterval(refreshTimes, 30000);
  loadDeck();
})();