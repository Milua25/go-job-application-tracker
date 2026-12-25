function ({ values, selectors }) {
  // Link fields without a fixed ID are matched by their whole label, so a
  // question that only mentions LinkedIn is left alone.
  const labels = {
    LinkedIn: /^linkedin( profile)?( url| link)?$/i,
    GitHub: /^github( profile)?( url| link)?$/i,
    website: /^(personal )?(website|portfolio)( url| link)?$/i,
  };
  const labelOf = (el) =>
    (el.labels && el.labels[0] ? el.labels[0].textContent : "").replace(/[*✱]/g, "").replace(/\s+/g, " ").trim();
  const usable = (el) =>
    el instanceof HTMLInputElement &&
    ["text", "email", "tel", "url"].includes(el.type) &&
    !el.disabled && !el.readOnly &&
    el.getAttribute("role") !== "combobox" &&
    el.getClientRects().length > 0;
  const inputs = [...document.querySelectorAll("input")].filter(usable);

  const filled = [];
  for (const [name, value] of Object.entries(values)) {
    if (!value) continue;
    let el = selectors[name] ? [...document.querySelectorAll(selectors[name])].find(usable) : undefined;
    if (!el && labels[name]) el = inputs.find((i) => labels[name].test(labelOf(i)));
    if (!el) continue;
    if (el.value.trim() === "") {
      // React only notices a change made through the original setter.
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set.call(el, value);
      el.dispatchEvent(new Event("input", { bubbles: true }));
      el.dispatchEvent(new Event("change", { bubbles: true }));
    }
    if (el.value.trim() !== "") filled.push(name);
  }
  return filled;
}
