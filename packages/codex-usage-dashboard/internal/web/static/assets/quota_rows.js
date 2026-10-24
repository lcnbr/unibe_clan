"use strict";

(function exposeQuotaRows(root, factory) {
  const logic = factory();
  if (typeof module === "object" && module.exports) module.exports = logic;
  else root.QuotaRows = logic;
})(typeof globalThis === "object" ? globalThis : this, function quotaRowsFactory() {
  function number(value) {
    if (value === null || value === undefined || typeof value === "boolean" || String(value).trim() === "") return null;
    const result = Number(value);
    return Number.isFinite(result) ? result : null;
  }

  function remainingFromUsage(usage) {
    if (!usage) return null;
    const remaining = number(usage.remainingPercent);
    const used = number(usage.usedPercent);
    const value = remaining === null ? used === null ? null : 100 - used : remaining;
    return value === null ? null : Math.max(0, Math.min(100, value));
  }

  function state(remaining) {
    const value = number(remaining);
    return value === null ? "unknown" : value < 20 ? "danger" : value < 50 ? "warning" : "healthy";
  }

  function clippedWidth(rowLeft, rowWidth, remaining, contentLeft, contentWidth) {
    return Math.max(0, Math.min(contentWidth, rowLeft + rowWidth * remaining / 100 - contentLeft));
  }

  function luminance(hex) {
    const rgb = hex.match(/[a-f\d]{2}/gi).map((value) => parseInt(value, 16) / 255)
      .map((value) => value <= .04045 ? value / 12.92 : ((value + .055) / 1.055) ** 2.4);
    return rgb[0] * .2126 + rgb[1] * .7152 + rgb[2] * .0722;
  }

  function contrast(a, b) {
    const x = luminance(a), y = luminance(b);
    return (Math.max(x, y) + .05) / (Math.min(x, y) + .05);
  }

  function contrastingInk(fill) {
    const dark = "#11150f", light = "#fffdf5";
    return contrast(fill, dark) >= contrast(fill, light) ? dark : light;
  }

  // Visual copies keep geometry classes, but no identity, focus, behavior,
  // disclosure, or live-clock attributes. Controls become ordinary spans.
  function visualCopy(source, textPairs = []) {
    const doc = source.ownerDocument;
    if (source.nodeType === 3) {
      const copy = doc.createTextNode(source.data);
      return copy;
    }
    const passiveTag = /^(A|BUTTON|SUMMARY|DETAILS|INPUT|SELECT|TEXTAREA|IFRAME|OBJECT|EMBED|AUDIO|VIDEO)$/;
    const copy = doc.createElement(passiveTag.test(source.tagName) ? "span" : source.tagName.toLowerCase());
    for (const name of ["class", "style"]) {
      if (source.hasAttribute(name)) copy.setAttribute(name, source.getAttribute(name));
    }
    if (source.getAttribute("aria-expanded") === "true") copy.classList.add("quota-copy-expanded");
    for (const child of source.childNodes) {
      if (child.nodeType === 1 || child.nodeType === 3) copy.append(visualCopy(child, textPairs));
    }
    // Keep leaf elements, rather than Text nodes: setText() replaces a clock's
    // Text node whenever its value changes, while its containing element stays.
    if (Array.from(source.childNodes).every((child) => child.nodeType === 3)) textPairs.push([source, copy]);
    return copy;
  }

  function decorateRow(row, remaining) {
    const doc = row.ownerDocument;
    row.classList.add("quota-account-row");
    row.dataset.quotaState = state(remaining);
    if (remaining !== null) row.style.setProperty("--quota-left", `${remaining}%`);
    const cells = [];
    const textPairs = [];
    for (const cell of row.children) {
      const content = doc.createElement("span");
      content.className = "quota-cell-content";
      // Real label nodes share exactly the same layout in both ink layers.
      // Native column headers remain the accessible source of these labels.
      if (cell.tagName === "TD" && !cell.classList.contains("remaining-cell")) {
        const label = doc.createElement("span");
        label.className = "quota-cell-label";
        label.textContent = cell.dataset.shortLabel;
        label.setAttribute("aria-hidden", "true");
        content.append(label);
      }
      content.append(...cell.childNodes);
      cell.append(content);
      if (remaining === null) continue;
      const ink = visualCopy(content, textPairs);
      ink.classList.add("quota-cell-ink");
      ink.setAttribute("aria-hidden", "true");
      ink.setAttribute("inert", "");
      content.append(ink);
      cells.push({ content, ink });
    }
    return { row, remaining, cells, textPairs };
  }

  function syncText(records) {
    for (const record of records) {
      for (const [source, copy] of record.textPairs) {
        if (copy.textContent !== source.textContent) copy.textContent = source.textContent;
      }
    }
  }

  function create(root) {
    const win = root.ownerDocument.defaultView;
    let records = [];
    function refresh() {
      for (const { row, remaining, cells } of records) {
        if (remaining === null) continue;
        const rect = row.getBoundingClientRect();
        const fill = win.getComputedStyle(row).getPropertyValue("--quota-fill").trim();
        row.style.setProperty("--quota-ink", contrastingInk(fill));
        for (const { content, ink } of cells) {
          const box = content.getBoundingClientRect();
          ink.style.setProperty("--quota-clip", `${clippedWidth(rect.left, rect.width, remaining, box.left, box.width)}px`);
        }
      }
    }
    // ResizeObserver runs before paint, including changes from wrapping and
    // font loading. Decorative copies never contribute to intrinsic sizes.
    const observer = new win.ResizeObserver(refresh);
    win.addEventListener("resize", refresh);
    root.ownerDocument.addEventListener("visibilitychange", () => { if (!root.ownerDocument.hidden) refresh(); });
    root.ownerDocument.fonts?.addEventListener("loadingdone", refresh);
    root.ownerDocument.fonts?.ready.then(refresh);
    return {
      mount(nextRecords) {
        observer.disconnect();
        records = nextRecords;
        for (const { row, cells } of records) {
          observer.observe(row);
          for (const { content } of cells) observer.observe(content);
        }
        refresh();
      },
      refresh,
      syncText() { syncText(records); },
    };
  }

  return { remainingFromUsage, state, clippedWidth, contrast, contrastingInk, visualCopy, decorateRow, syncText, create };
});
