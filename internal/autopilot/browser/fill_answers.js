function ({ answers }) {
  const filled = [];
  const map = answers || {};

  const setNativeValue = (proto, el, val) => {
    Object.getOwnPropertyDescriptor(proto, "value").set.call(el, val);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
  };

  for (const el of document.querySelectorAll("[data-autopilot-qid]")) {
    const qid = el.getAttribute("data-autopilot-qid");
    if (!qid) continue;
    const raw = map[qid];
    if (typeof raw !== "string" || raw.trim() === "") continue;
    if (el.disabled || el.readOnly || el.getClientRects().length === 0) continue;
    if ((el.value || "").trim() !== "") continue;

    let val = raw.trim();
    if (el.maxLength > 0 && val.length > el.maxLength) {
      val = val.slice(0, el.maxLength);
    }

    if (el instanceof HTMLTextAreaElement) {
      setNativeValue(HTMLTextAreaElement.prototype, el, val);
    } else if (el instanceof HTMLInputElement) {
      setNativeValue(HTMLInputElement.prototype, el, val);
    } else {
      continue;
    }

    if ((el.value || "").trim() !== "") {
      filled.push(qid);
    }
  }

  return filled;
}
