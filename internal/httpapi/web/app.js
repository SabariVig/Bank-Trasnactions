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
  autoCategorizeButton: $("#auto-categorize-button"),
  categoryReviewModal: $("#category-review-modal"),
  categoryReviewList: $("#category-review-list"),
  categoryReviewSummary: $("#category-review-summary"),
  selectAllSuggestions: $("#select-all-suggestions"),
  acceptCategorySuggestions: $("#accept-category-suggestions"),
  closeCategoryReview: $("#close-category-review"),
  cancelCategoryReview: $("#cancel-category-review"),
  searchForm: $("#search-form"),
  searchMode: $("#search-mode"),
  dateFilterForm: $("#date-filter-form"),
  applyDateSearch: $("#apply-date-search"),
  searchSection: $("#search-section"),
  resultsKicker: $("#results-kicker"),
  resultsTitle: $("#results-title"),
  searchResults: $("#search-results"),
  bulkCategory: $("#bulk-category"),
  showUncategorized: $("#show-uncategorized"),
  saveSingleCategory: $("#save-single-category"),
  saveSimilarCategory: $("#save-similar-category"),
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
      <span class="type-icon ${escapeHTML(transaction.transaction_type)}" aria-hidden="true"><svg viewBox="0 0 24 24"><path d="M7 17 17 7M8 7h9v9"/></svg></span>
      <div class="transaction-main">
        <strong title="${escapeHTML(transaction.description)}">${escapeHTML(transaction.description)}</strong>
        <div class="transaction-meta"><span class="numeric">${escapeHTML(transaction.date)}</span> · ${escapeHTML(transaction.transaction_type)}${transaction.category ? ` · ${escapeHTML(transaction.category)}` : ""}</div>
      </div>
      <div class="transaction-amount ${escapeHTML(transaction.transaction_type)}">${amountText(transaction)}</div>
    </article>
  `).join("");
}

async function loadTransactions() {
  try {
    const [transactions, totals] = await Promise.all([request("/transactions?limit=100"), request("/transactions/category-totals")]);
    renderTransactions(transactions);
    renderTotals(totals);
  } catch (error) {
    showToast(error.message, true);
  }
}

function renderTotals(totals) {
  const sum = totals.reduce((total, item) => total + Number(item.total), 0);
  const money = (value) => `₹${Number(value).toLocaleString("en-IN", { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
  $("#spending-total").textContent = money(sum);
  $("#category-totals").innerHTML = totals.length ? totals.map((item, index) => `
    <div class="category-row"><span class="category-dot tone-${index % 5}"></span><div class="category-name"><strong>${escapeHTML(item.category || "Uncategorized")}</strong><small><span class="numeric">${item.count}</span> transaction${item.count === 1 ? "" : "s"}</small></div><strong>${money(item.total)}</strong></div>
  `).join("") : '<p class="muted">Your spending categories will appear here.</p>';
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
        category: form.get("category"),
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

elements.autoCategorizeButton.addEventListener("click", async () => {
  elements.autoCategorizeButton.disabled = true;
  const original = elements.autoCategorizeButton.textContent;
  elements.autoCategorizeButton.textContent = "Finding suggestions…";
  try {
    const [suggestions, categories] = await Promise.all([
      request("/transactions/category-suggestions?limit=100&minimum_agreement=1&similarity_threshold=-1"),
      request("/transactions/categories"),
    ]);
    renderCategorySuggestions(suggestions, categories);
    elements.categoryReviewModal.showModal();
  } catch (error) {
    showToast(error.message, true);
  } finally {
    elements.autoCategorizeButton.disabled = false;
    elements.autoCategorizeButton.textContent = original;
  }
});

function renderCategorySuggestions(transactions, categories) {
  const suggested = transactions.filter((transaction) => transaction.suggested_category);
  elements.categoryReviewSummary.textContent = transactions.length
    ? `${transactions.length} uncategorized transaction${transactions.length === 1 ? "" : "s"}; ${suggested.length} historical suggestion${suggested.length === 1 ? "" : "s"}.`
    : "No uncategorized transactions to review.";
  elements.categoryReviewList.innerHTML = transactions.length ? `
    <table class="review-table">
      <thead><tr><th>Accept</th><th>Date</th><th>Description</th><th>Amount</th><th>Category</th><th>Confidence</th></tr></thead>
      <tbody>${transactions.map((transaction) => `
        <tr data-transaction-id="${transaction.id}">
          <td><input class="suggestion-check" type="checkbox" ${transaction.suggested_category ? "" : "disabled"} aria-label="Apply category for ${escapeHTML(transaction.description)}"></td>
          <td>${escapeHTML(transaction.date)}</td>
          <td class="review-description">${escapeHTML(transaction.description)}</td>
          <td>${amountText(transaction)}</td>
          <td>
            <label class="sr-only" for="suggestion-category-${transaction.id}">Category for ${escapeHTML(transaction.description)}</label>
            <select id="suggestion-category-${transaction.id}" class="suggestion-category">
              <option value="">Select category</option>
              ${categories.map((category) => `<option value="${escapeHTML(category)}" ${category === transaction.suggested_category ? "selected" : ""}>${escapeHTML(category)}</option>`).join("")}
            </select>
          </td>
          <td class="suggestion-confidence">${transaction.suggested_category ? `${(transaction.confidence * 100).toFixed(1)}% · ${transaction.agreement} matches` : "—"}</td>
        </tr>`).join("")}</tbody>
    </table>` : `<div class="empty-state"><h3>Everything is categorized</h3><p>New uncategorized transactions will appear here.</p></div>`;
  elements.selectAllSuggestions.checked = false;
  refreshSuggestionState();
}

function refreshSuggestionState() {
  const available = [...elements.categoryReviewList.querySelectorAll(".suggestion-check:not(:disabled)")];
  const selected = available.filter((checkbox) => checkbox.checked);
  elements.acceptCategorySuggestions.disabled = selected.length === 0;
  elements.acceptCategorySuggestions.textContent = selected.length ? `Apply selected (${selected.length})` : "Apply selected";
  elements.selectAllSuggestions.disabled = available.length === 0;
  elements.selectAllSuggestions.checked = available.length > 0 && selected.length === available.length;
  elements.selectAllSuggestions.indeterminate = selected.length > 0 && selected.length < available.length;
}

elements.categoryReviewList.addEventListener("change", (event) => {
  if (event.target.matches(".suggestion-category")) {
    const checkbox = event.target.closest("tr").querySelector(".suggestion-check");
    checkbox.disabled = !event.target.value;
    if (checkbox.disabled) checkbox.checked = false;
  }
  if (event.target.matches(".suggestion-check, .suggestion-category")) refreshSuggestionState();
});

elements.selectAllSuggestions.addEventListener("change", () => {
  elements.categoryReviewList.querySelectorAll(".suggestion-check:not(:disabled)").forEach((checkbox) => {
    checkbox.checked = elements.selectAllSuggestions.checked;
  });
  refreshSuggestionState();
});

elements.acceptCategorySuggestions.addEventListener("click", async () => {
  const selected = [...elements.categoryReviewList.querySelectorAll(".suggestion-check:checked")];
  if (!selected.length) return;
  elements.acceptCategorySuggestions.disabled = true;
  elements.acceptCategorySuggestions.textContent = "Applying…";
  try {
    const assignments = selected.map((checkbox) => {
      const row = checkbox.closest("tr");
      return { transaction_id: Number(row.dataset.transactionId), category: row.querySelector(".suggestion-category").value };
    });
    const result = await request("/transactions/category-suggestions", {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ assignments }),
    });
    elements.categoryReviewModal.close();
    showToast(`${result.categorized_transactions} selected transaction${result.categorized_transactions === 1 ? "" : "s"} categorized`);
    await loadTransactions();
  } catch (error) {
    showToast(error.message, true);
    refreshSuggestionState();
  }
});

function closeCategoryReview() {
  elements.categoryReviewModal.close();
}

elements.closeCategoryReview.addEventListener("click", closeCategoryReview);
elements.cancelCategoryReview.addEventListener("click", closeCategoryReview);
elements.categoryReviewModal.addEventListener("click", (event) => {
  if (event.target === elements.categoryReviewModal) closeCategoryReview();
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
  elements.searchResults.innerHTML = results.length ? `
    <table class="result-table">
      <thead>
        <tr>
          <th><input class="select-all" type="checkbox" aria-label="Select all visible results"></th>
          <th>Date</th>
          <th>Description</th>
          <th>Type</th>
          <th>Amount</th>
          <th>Category</th>
          <th>${mode === "semantic" ? "Similarity" : fuzzy ? "Text score" : "Match"}</th>
        </tr>
      </thead>
      <tbody>
        ${results.map((result) => `
          <tr data-transaction-id="${result.id}" data-has-category="${Boolean(result.category)}">
            <td><input class="result-check" type="checkbox" aria-label="Select ${escapeHTML(result.description)}"></td>
            <td>${escapeHTML(result.date)}</td>
            <td class="description-cell">${escapeHTML(result.description)}</td>
            <td>${escapeHTML(result.transaction_type)}</td>
            <td class="amount-cell">${amountText(result)}</td>
            <td class="current-category">${escapeHTML(result.category || "—")}</td>
            <td>${ranked ? `<span class="result-score">${(result.similarity * 100).toFixed(1)}%</span>` : "—"}</td>
          </tr>
        `).join("")}
      </tbody>
    </table>
  ` : `<div class="empty-state"><h3>No transactions found</h3><p>${mode === "semantic" ? "Generate embeddings or try another phrase." : fuzzy ? "Try a longer or less specific text query." : "Try a wider date range."}</p></div>`;
  applyCategoryFilter();
  $("#activity-view").hidden = true;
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

function refreshCategoryState() {
  const selected = elements.searchResults.querySelectorAll(".result-check:checked");
  const missingCategory = !elements.bulkCategory.value.trim();
  elements.saveSingleCategory.disabled = selected.length === 0 || missingCategory;
  elements.saveSimilarCategory.disabled = selected.length === 0 || missingCategory;
}

function applyCategoryFilter() {
  const uncategorizedOnly = elements.showUncategorized.checked;
  elements.searchResults.querySelectorAll("tbody tr").forEach((row) => {
    row.hidden = uncategorizedOnly && row.dataset.hasCategory === "true";
    if (row.hidden) row.querySelector(".result-check").checked = false;
  });
  const selectAll = elements.searchResults.querySelector(".select-all");
  if (selectAll) selectAll.checked = false;
  refreshCategoryState();
}

elements.searchResults.addEventListener("change", (event) => {
  if (event.target.matches(".select-all")) {
    elements.searchResults.querySelectorAll("tbody tr:not([hidden]) .result-check").forEach((checkbox) => {
      checkbox.checked = event.target.checked;
    });
  }
  if (event.target.matches(".result-check, .select-all")) refreshCategoryState();
});

elements.bulkCategory.addEventListener("input", refreshCategoryState);
elements.showUncategorized.addEventListener("change", applyCategoryFilter);

async function saveCategory(scope) {
  const selected = elements.searchResults.querySelectorAll(".result-check:checked");
  const category = elements.bulkCategory.value.trim();
  if (!category || selected.length === 0) return;

  const button = scope === "single" ? elements.saveSingleCategory : elements.saveSimilarCategory;
  elements.saveSingleCategory.disabled = true;
  elements.saveSimilarCategory.disabled = true;
  const originalText = button.textContent;
  button.textContent = "Categorizing…";
  try {
    const selectedIDs = [...selected].map((checkbox) => Number(checkbox.closest("tr").dataset.transactionId));
    const result = await request("/transactions/categories", {
      method: "PATCH",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ transaction_ids: selectedIDs, category, scope }),
    });
    const affected = new Set(result.transaction_ids.map(String));
    elements.searchResults.querySelectorAll("tbody tr").forEach((row) => {
      if (affected.has(row.dataset.transactionId)) {
        row.querySelector(".current-category").textContent = category;
        row.dataset.hasCategory = "true";
      }
    });
    selected.forEach((checkbox) => { checkbox.checked = false; });
    elements.bulkCategory.value = "";
    applyCategoryFilter();
    const target = scope === "single"
      ? `selected transaction${result.updated_transactions === 1 ? "" : "s"}`
      : `similar transaction${result.updated_transactions === 1 ? "" : "s"}`;
    showToast(`${result.updated_transactions} ${target} categorized`);
    await loadTransactions();
  } catch (error) {
    showToast(error.message, true);
  } finally {
    button.textContent = originalText;
    refreshCategoryState();
  }
}

elements.saveSingleCategory.addEventListener("click", () => saveCategory("single"));
elements.saveSimilarCategory.addEventListener("click", () => saveCategory("similar"));

elements.closeSearch.addEventListener("click", () => {
  elements.searchSection.hidden = true;
  $("#activity-view").hidden = false;
  elements.searchResults.replaceChildren();
  elements.bulkCategory.value = "";
  elements.showUncategorized.checked = false;
  elements.saveSingleCategory.disabled = true;
  elements.saveSimilarCategory.disabled = true;
  $("#search-query").value = "";
});

$("#date").valueAsDate = new Date();
const today = new Date();
$("#date-to").valueAsDate = today;
$("#date-from").valueAsDate = new Date(today.getFullYear(), today.getMonth(), 1);
checkHealth();
loadTransactions();
