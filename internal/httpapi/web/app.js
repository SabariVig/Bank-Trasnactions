const $ = (selector) => document.querySelector(selector);

const elements = {
  health: $("#health"),
  transactionForm: $("#transaction-form"),
  saveButton: $("#save-button"),
  transactionList: $("#transaction-list"),
  transactionCount: $("#transaction-count"),
  emptyState: $("#empty-state"),
  importButton: $("#import-button"),
  csvFile: $("#csv-file"),
  embedButton: $("#embed-button"),
  searchForm: $("#search-form"),
  searchMode: $("#search-mode"),
  dateFilterForm: $("#date-filter-form"),
  applyDateSearch: $("#apply-date-search"),
  searchSection: $("#search-section"),
  resultsKicker: $("#results-kicker"),
  resultsTitle: $("#results-title"),
  searchResults: $("#search-results"),
  bulkComment: $("#bulk-comment"),
  hideCommented: $("#hide-commented"),
  saveComments: $("#save-comments"),
  closeSearch: $("#close-search"),
  toast: $("#toast"),
};

let toastTimer;

async function request(url, options = {}) {
  const response = await fetch(url, options);
  let payload;
  try {
    payload = await response.json();
  } catch {
    payload = null;
  }
  if (!response.ok) {
    throw new Error(payload?.error || `Request failed with status ${response.status}`);
  }
  return payload;
}

function escapeHTML(value) {
  return String(value ?? "").replace(/[&<>'"]/g, (character) => ({
    "&": "&amp;", "<": "&lt;", ">": "&gt;", "'": "&#39;", '"': "&quot;",
  })[character]);
}

function amountText(transaction) {
  const amount = Number(transaction.amount).toLocaleString("en-IN", {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  });
  return `${transaction.transaction_type === "debit" ? "−" : "+"} ₹${amount}`;
}

function showToast(message, isError = false) {
  clearTimeout(toastTimer);
  elements.toast.textContent = message;
  elements.toast.classList.toggle("error", isError);
  elements.toast.hidden = false;
  toastTimer = setTimeout(() => { elements.toast.hidden = true; }, 4200);
}

async function checkHealth() {
  try {
    await request("/healthz");
    elements.health.className = "health online";
    elements.health.lastElementChild.textContent = "Database connected";
  } catch {
    elements.health.className = "health offline";
    elements.health.lastElementChild.textContent = "Database unavailable";
  }
}

function renderTransactions(transactions) {
  elements.transactionCount.textContent = transactions.length;
  elements.emptyState.hidden = transactions.length > 0;
  elements.transactionList.hidden = transactions.length === 0;
  elements.transactionList.innerHTML = transactions.map((transaction) => `
    <article class="transaction-item">
      <span class="type-icon ${escapeHTML(transaction.transaction_type)}" aria-hidden="true">↗</span>
      <div class="transaction-main">
        <strong title="${escapeHTML(transaction.description)}">${escapeHTML(transaction.description)}</strong>
        <div class="transaction-meta">${escapeHTML(transaction.date)} · ${escapeHTML(transaction.transaction_type)}${transaction.comments ? ` · ${escapeHTML(transaction.comments)}` : ""}</div>
      </div>
      <div class="transaction-amount ${escapeHTML(transaction.transaction_type)}">${amountText(transaction)}</div>
    </article>
  `).join("");
}

async function loadTransactions() {
  try {
    renderTransactions(await request("/transactions?limit=100"));
  } catch (error) {
    showToast(error.message, true);
  }
}

elements.transactionForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  elements.saveButton.disabled = true;
  elements.saveButton.textContent = "Saving…";
  const form = new FormData(event.currentTarget);
  try {
    await request("/transactions", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        date: form.get("date"),
        description: form.get("description"),
        amount: form.get("amount"),
        transaction_type: form.get("transaction_type"),
        comments: form.get("comments"),
      }),
    });
    event.currentTarget.reset();
    $("#date").valueAsDate = new Date();
    showToast("Transaction saved");
    await loadTransactions();
  } catch (error) {
    showToast(error.message, true);
  } finally {
    elements.saveButton.disabled = false;
    elements.saveButton.textContent = "Save transaction";
  }
});

elements.embedButton.addEventListener("click", async () => {
  elements.embedButton.disabled = true;
  const original = elements.embedButton.innerHTML;
  elements.embedButton.textContent = "Generating…";
  try {
    const result = await request("/embeddings/backfill", { method: "POST" });
    showToast(`${result.embedded_transactions} transaction${result.embedded_transactions === 1 ? "" : "s"} embedded`);
  } catch (error) {
    showToast(error.message, true);
  } finally {
    elements.embedButton.disabled = false;
    elements.embedButton.innerHTML = original;
  }
});

elements.importButton.addEventListener("click", () => elements.csvFile.click());

elements.csvFile.addEventListener("change", async () => {
  const file = elements.csvFile.files?.[0];
  if (!file) return;

  elements.importButton.disabled = true;
  const original = elements.importButton.innerHTML;
  elements.importButton.textContent = "Importing…";
  const body = new FormData();
  body.append("file", file);
  try {
    const result = await request("/transactions/import", { method: "POST", body });
    showToast(`${result.imported_transactions} transaction${result.imported_transactions === 1 ? "" : "s"} imported`);
    await loadTransactions();
  } catch (error) {
    showToast(error.message, true);
  } finally {
    elements.csvFile.value = "";
    elements.importButton.disabled = false;
    elements.importButton.innerHTML = original;
  }
});

function renderReviewResults(results, mode) {
  const ranked = mode !== "date";
  const fuzzy = mode === "fuzzy";
  elements.resultsKicker.textContent = mode === "semantic" ? "Closest meanings" : fuzzy ? "Closest text matches" : "Date range review";
  elements.resultsTitle.textContent = mode === "semantic" ? "Semantic results" : fuzzy ? "Fuzzy search results" : "Transactions by date";
  elements.searchSection.hidden = false;
  elements.saveComments.disabled = true;
  elements.searchResults.innerHTML = results.length ? `
    <table class="result-table">
      <thead>
        <tr>
          <th><input class="select-all" type="checkbox" aria-label="Select all visible results"></th>
          <th>Date</th>
          <th>Description</th>
          <th>Type</th>
          <th>Amount</th>
          <th>${mode === "semantic" ? "Similarity" : fuzzy ? "Text score" : "Match"}</th>
          <th>Comments</th>
        </tr>
      </thead>
      <tbody>
        ${results.map((result) => `
          <tr data-transaction-id="${result.id}" data-has-comment="${Boolean(result.comments)}">
            <td><input class="result-check" type="checkbox" aria-label="Select ${escapeHTML(result.description)}"></td>
            <td>${escapeHTML(result.date)}</td>
            <td class="description-cell">${escapeHTML(result.description)}</td>
            <td>${escapeHTML(result.transaction_type)}</td>
            <td class="amount-cell">${amountText(result)}</td>
            <td>${ranked ? `<span class="result-score">${(result.similarity * 100).toFixed(1)}%</span>` : "—"}</td>
            <td><span class="current-comment" title="${escapeHTML(result.comments || "")}">${escapeHTML(result.comments || "—")}</span></td>
          </tr>
        `).join("")}
      </tbody>
    </table>
  ` : `<div class="empty-state"><h3>No transactions found</h3><p>${mode === "semantic" ? "Generate embeddings or try another phrase." : fuzzy ? "Try a longer or less specific text query." : "Try a wider date range."}</p></div>`;
  applyCommentFilter();
  elements.searchSection.scrollIntoView({ behavior: "smooth", block: "start" });
}

elements.searchForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  const query = String(form.get("q") || "").trim();
  const mode = String(form.get("mode") || "semantic");
  if (!query) return;

  const button = event.currentTarget.querySelector("button");
  button.disabled = true;
  button.textContent = "Searching…";
  try {
    const endpoint = mode === "fuzzy" ? "/search/fuzzy" : "/search";
    const parameters = new URLSearchParams({ q: query, limit: mode === "fuzzy" ? "20" : "12" });
    if (elements.applyDateSearch.checked) {
      parameters.set("from", $("#date-from").value);
      parameters.set("to", $("#date-to").value);
    }
    const results = await request(`${endpoint}?${parameters}`);
    renderReviewResults(results, mode);
  } catch (error) {
    showToast(error.message, true);
  } finally {
    button.disabled = false;
    button.textContent = "Search";
  }
});

elements.searchMode.addEventListener("change", () => {
  $("#search-query").placeholder = elements.searchMode.value === "fuzzy"
    ? "Try a merchant name, partial text, or misspelling"
    : "Try “food and grocery purchases”";
});

elements.dateFilterForm.addEventListener("submit", async (event) => {
  event.preventDefault();
  const form = new FormData(event.currentTarget);
  const from = form.get("from");
  const to = form.get("to");
  const button = event.currentTarget.querySelector("button");
  button.disabled = true;
  button.textContent = "Loading…";
  try {
    const results = await request(`/transactions/date-range?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`);
    renderReviewResults(results, "date");
  } catch (error) {
    showToast(error.message, true);
  } finally {
    button.disabled = false;
    button.textContent = "Load transactions";
  }
});

function refreshSaveCommentsState() {
  elements.saveComments.disabled = !elements.searchResults.querySelector(".result-check:checked");
}

function applyCommentFilter() {
  const hideCommented = elements.hideCommented.checked;
  elements.searchResults.querySelectorAll("tbody tr").forEach((row) => {
    row.hidden = hideCommented && row.dataset.hasComment === "true";
    if (row.hidden) row.querySelector(".result-check").checked = false;
  });
  const selectAll = elements.searchResults.querySelector(".select-all");
  if (selectAll) selectAll.checked = false;
  refreshSaveCommentsState();
}

elements.searchResults.addEventListener("change", (event) => {
  if (event.target.matches(".select-all")) {
    elements.searchResults.querySelectorAll("tbody tr:not([hidden]) .result-check").forEach((checkbox) => {
      checkbox.checked = event.target.checked;
    });
  }
  if (event.target.matches(".result-check, .select-all")) refreshSaveCommentsState();
});

elements.hideCommented.addEventListener("change", applyCommentFilter);

elements.saveComments.addEventListener("click", async () => {
  const rows = [...elements.searchResults.querySelectorAll("tbody tr")]
    .filter((row) => row.querySelector(".result-check").checked);
  if (!rows.length) return;

  elements.saveComments.disabled = true;
  elements.saveComments.textContent = "Saving…";
  const sharedComment = elements.bulkComment.value.trim();
  try {
    const result = await request("/transactions/comments", {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        transaction_ids: rows.map((row) => Number(row.dataset.transactionId)),
        comments: sharedComment,
      }),
    });
    rows.forEach((row) => {
      row.querySelector(".result-check").checked = false;
      const comment = row.querySelector(".current-comment");
      comment.textContent = sharedComment || "—";
      comment.title = sharedComment;
      row.dataset.hasComment = String(Boolean(sharedComment));
    });
    elements.bulkComment.value = "";
    applyCommentFilter();
    showToast(`${result.updated_transactions} comment${result.updated_transactions === 1 ? "" : "s"} saved`);
    await loadTransactions();
  } catch (error) {
    showToast(error.message, true);
  } finally {
    elements.saveComments.textContent = "Save selected comments";
    refreshSaveCommentsState();
  }
});

elements.closeSearch.addEventListener("click", () => {
  elements.searchSection.hidden = true;
  elements.searchResults.replaceChildren();
  elements.bulkComment.value = "";
  elements.hideCommented.checked = false;
  elements.saveComments.disabled = true;
  $("#search-query").value = "";
});

$("#date").valueAsDate = new Date();
const today = new Date();
$("#date-to").valueAsDate = today;
$("#date-from").valueAsDate = new Date(today.getFullYear(), today.getMonth(), 1);
checkHealth();
loadTransactions();
