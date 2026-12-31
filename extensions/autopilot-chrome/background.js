// Autopilot Local Bridge (MV3 service worker).
// Long-polls http://127.0.0.1:<port>/poll while `autopilot review` is running
// and executes autofill / question extraction on the active tab and its iframes
// without enabling Chrome DevTools (CDP) automation.

const DEFAULT_PORT = 48271;
const RETRY_DELAY_MS = 3000;
const MAX_QUESTIONS = 12;

let polling = false;
let configCache = null;

async function loadConfig() {
  if (configCache) return configCache;
  try {
    const res = await fetch(chrome.runtime.getURL("token.json"), { cache: "no-store" });
    if (!res.ok) return null;
    const data = await res.json();
    if (!data || !data.token) return null;
    configCache = { token: data.token, port: Number(data.port) || DEFAULT_PORT };
    return configCache;
  } catch {
    return null;
  }
}

async function getActiveTab() {
  const tabs = await chrome.tabs.query({ active: true, lastFocusedWindow: true });
  const tab = tabs && tabs[0];
  if (!tab || !tab.id || !tab.url || !tab.url.startsWith("https://")) {
    throw new Error("No active https:// tab found in Chrome.");
  }
  return tab;
}

async function sendResult(cfg, body) {
  await fetch(`http://127.0.0.1:${cfg.port}/result`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Autopilot-Token": cfg.token,
    },
    body: JSON.stringify(body),
  });
}

async function handleCommand(cmd) {
  const tab = await getActiveTab();
  switch (cmd.action) {
    case "fill": {
      const results = await chrome.scripting.executeScript({
        target: { tabId: tab.id, allFrames: true },
        func: runFill,
        args: [cmd.payload || {}],
      });
      const filledSet = new Set();
      for (const frame of results || []) {
        if (Array.isArray(frame.result)) {
          for (const name of frame.result) filledSet.add(name);
        }
      }
      return { supported: true, filled: [...filledSet] };
    }
    case "extract_questions": {
      const results = await chrome.scripting.executeScript({
        target: { tabId: tab.id, allFrames: true },
        func: runExtractQuestions,
      });
      const out = [];
      for (const frame of results || []) {
        if (!Array.isArray(frame.result)) continue;
        for (const q of frame.result) {
          if (out.length >= MAX_QUESTIONS) break;
          out.push({ ...q, id: `${frame.frameId}:${q.id}` });
        }
      }
      return out;
    }
    case "fill_answers": {
      const answers = (cmd.payload && cmd.payload.answers) || {};
      const byFrame = new Map();
      for (const [prefixedId, text] of Object.entries(answers)) {
        const idx = prefixedId.indexOf(":");
        if (idx === -1) continue;
        const frameId = Number(prefixedId.slice(0, idx));
        const localId = prefixedId.slice(idx + 1);
        if (!Number.isInteger(frameId) || !localId) continue;
        if (!byFrame.has(frameId)) byFrame.set(frameId, {});
        byFrame.get(frameId)[localId] = text;
      }
      const filled = [];
      for (const [frameId, frameAnswers] of byFrame.entries()) {
        const results = await chrome.scripting.executeScript({
          target: { tabId: tab.id, frameIds: [frameId] },
          func: runFillAnswers,
          args: [{ answers: frameAnswers }],
        });
        for (const r of results || []) {
          if (Array.isArray(r.result)) {
            for (const localId of r.result) filled.push(`${frameId}:${localId}`);
          }
        }
      }
      return filled;
    }
    default:
      throw new Error(`Unknown command: ${cmd.action}`);
  }
}

async function startPolling() {
  if (polling) return;
  polling = true;
  try {
    while (true) {
      const cfg = await loadConfig();
      if (!cfg) {
        await new Promise((r) => setTimeout(r, RETRY_DELAY_MS));
        continue;
      }
      try {
        const res = await fetch(`http://127.0.0.1:${cfg.port}/poll`, {
          method: "GET",
          headers: { "X-Autopilot-Token": cfg.token },
        });
        if (res.status === 401) {
          configCache = null;
          await new Promise((r) => setTimeout(r, RETRY_DELAY_MS));
          continue;
        }
        if (res.status === 204 || !res.ok) {
          if (!res.ok) await new Promise((r) => setTimeout(r, RETRY_DELAY_MS));
          continue;
        }
        const cmd = await res.json();
        try {
          const data = await handleCommand(cmd);
          await sendResult(cfg, { id: cmd.id, ok: true, data });
        } catch (err) {
          await sendResult(cfg, { id: cmd.id, ok: false, error: err && err.message ? err.message : String(err) });
        }
      } catch {
        // `autopilot review` is not running right now.
        await new Promise((r) => setTimeout(r, RETRY_DELAY_MS));
      }
    }
  } finally {
    polling = false;
  }
}

chrome.runtime.onInstalled.addListener(() => {
  chrome.alarms.create("autopilot-keepalive", { periodInMinutes: 1 });
  startPolling();
});
chrome.runtime.onStartup.addListener(startPolling);
chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === "autopilot-keepalive") startPolling();
});
chrome.tabs.onActivated.addListener(startPolling);
chrome.tabs.onUpdated.addListener(startPolling);
startPolling();

// Injected functions (kept self-contained for chrome.scripting.executeScript).

function runFill({ values, selectors, yesNo, country, eeoOptOut }) {
  const labels = {
    "first name": /^first name$/i,
    "last name": /^last name$/i,
    "full name": /^(full |your )?name$/i,
    email: /^(your )?email( address)?$/i,
    phone: /^(your )?phone( number)?$/i,
    location: /^(current )?(location|city)( \(city\))?$|^where are you (currently )?located\??$/i,
    "current company": /^(current )?(company|employer|organization)( name)?$/i,
    "current title": /^(current )?(job )?title$/i,
    "years of experience": /^years of (relevant )?experience$/i,
    "notice period": /^notice period$/i,
    "referral source": /^how did you hear about (us|this (role|position|job|opportunity))\??$|^(referral|application) source$/i,
    "salary expectation": /\b(salary|compensation|pay)\b.*\b(expectation|expected|desired|requirement|range)\b|^(desired|expected)\s+(salary|compensation|pay)\??$/i,
    LinkedIn: /^linkedin( profile)?( url| link)?$/i,
    GitHub: /^github( profile)?( url| link)?$/i,
    website: /^(personal )?(website|portfolio)( url| link)?$/i,
  };
  const yesNoQuestions = {
    workAuthCanada: { label: "work authorization (Canada)", pattern: /\b(authorized|eligible|legally permitted)\b.*\bcanada\b/i },
    workAuthUS: { label: "work authorization (US)", pattern: /\b(authorized|eligible|legally permitted)\b.*\b(united states|u\.s\.a?\.?|us)\b/i },
    workAuthResidence: { label: "work authorization (residence)", pattern: /\b(authorized|eligible|legally permitted)\b.*\b(country (you |where you )?(currently )?reside|country of residence)\b/i },
    requiresSponsorship: { label: "sponsorship", pattern: /\b(require|need)\b.*\bspons?orship\b/i },
    willingToRelocate: { label: "relocation", pattern: /\b(willing|open|able)\b.*\brelocat(e|ion)\b|\bopen to relocating\b/i },
  };
  const eeoQuestions = [
    { label: "EEO (gender)", pattern: /\b(gender|sex)\b/i },
    { label: "EEO (race)", pattern: /\b(race|ethnic|ethnicity|hispanic|latino)\b/i },
    { label: "EEO (veteran)", pattern: /\bveteran\b/i },
    { label: "EEO (disability)", pattern: /\bdisabilit(y|ies)\b/i },
    { label: "EEO (orientation)", pattern: /\bsexual orientation\b/i },
  ];
  const eeoOptOutRe = /\b(prefer not to|decline to|do not wish|don'?t wish|choose not to|not to self[- ]identify|not to disclose)\b/i;

  const cleanText = (s) => (s || "").replace(/[*✱]/g, "").replace(/\s+/g, " ").trim();
  const labelOf = (el) => {
    if (el.labels && el.labels[0]) {
      const t = cleanText(el.labels[0].textContent);
      if (t) return t;
    }
    const labelledBy = el.getAttribute("aria-labelledby");
    if (labelledBy) {
      const t = cleanText(labelledBy.split(/\s+/).map((id) => document.getElementById(id)).filter(Boolean).map((n) => n.textContent).join(" "));
      if (t) return t;
    }
    const aria = cleanText(el.getAttribute("aria-label"));
    if (aria) return aria;
    const wrapping = el.closest("label");
    if (wrapping) {
      const t = cleanText(wrapping.textContent);
      if (t) return t;
    }
    let node = el.parentElement;
    for (let depth = 0; depth < 2 && node; depth++, node = node.parentElement) {
      const tag = node.tagName;
      if (tag !== "DIV" && tag !== "SECTION" && tag !== "LI") continue;
      if (node.querySelectorAll('input:not([type="hidden"])').length !== 1) continue;
      const lbl = node.querySelector('label, [data-testid*="label"]');
      if (lbl) {
        const t = cleanText(lbl.textContent);
        if (t) return t;
      }
    }
    return "";
  };
  const questionTextOf = (el) => {
    const direct = labelOf(el);
    if (direct) return direct;
    const fieldset = el.closest("fieldset");
    if (fieldset) {
      const legend = fieldset.querySelector("legend");
      if (legend) return cleanText(legend.textContent);
    }
    const group = el.closest("[role='group'], [role='radiogroup'], .field, .application-question, [data-field-path]");
    if (group) {
      const heading = group.querySelector("legend, label, .label, [data-automation-id='formLabel']");
      if (heading) return cleanText(heading.textContent);
    }
    return "";
  };
  const visible = (el) => !el.disabled && el.getClientRects().length > 0;
  const usable = (el) =>
    el instanceof HTMLInputElement && ["text", "email", "tel", "url"].includes(el.type) &&
    !el.disabled && !el.readOnly && el.getAttribute("role") !== "combobox" && el.getClientRects().length > 0;
  const usableLocation = (el) =>
    el instanceof HTMLInputElement && ["text", "search", ""].includes(el.type) &&
    !el.disabled && !el.readOnly && el.getClientRects().length > 0;
  const setNativeValue = (proto, el, val) => {
    Object.getOwnPropertyDescriptor(proto, "value").set.call(el, val);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
  };

  const selMap = selectors || {};
  const allInputs = [...document.querySelectorAll("input")];
  const inputs = allInputs.filter(usable);
  const locationInputs = allInputs.filter(usableLocation);
  const filled = [];
  const hasSplitName = Boolean(
    (selMap["first name"] && [...document.querySelectorAll(selMap["first name"])].find(usable)) ||
    (selMap["last name"] && [...document.querySelectorAll(selMap["last name"])].find(usable)) ||
    inputs.find((i) => labels["first name"].test(labelOf(i)) || labels["last name"].test(labelOf(i)))
  );

  for (const [name, value] of Object.entries(values || {})) {
    if (!value) continue;
    if (name === "full name" && hasSplitName && !selMap["full name"]) continue;
    const isLoc = name === "location";
    const check = isLoc ? usableLocation : usable;
    const pool = isLoc ? locationInputs : inputs;
    let el = selMap[name] ? [...document.querySelectorAll(selMap[name])].find(check) : undefined;
    if (!el && name === "full name" && hasSplitName) continue;
    if (!el && labels[name]) el = pool.find((i) => labels[name].test(labelOf(i)));
    if (!el) continue;
    if (el.value.trim() === "") {
      if (isLoc) el.focus();
      setNativeValue(HTMLInputElement.prototype, el, value);
    }
    if (el.value.trim() !== "") filled.push(name);
  }

  const selects = [...document.querySelectorAll("select")].filter(visible);
  if (country) {
    const sel = selects.find((s) => /^country$/i.test(questionTextOf(s)));
    if (sel) {
      if (sel.value.trim() === "") {
        const want = country.toLowerCase();
        const opt = [...sel.options].find((o) => o.value.trim() !== "" && (cleanText(o.textContent).toLowerCase() === want || o.value.trim().toLowerCase() === want));
        if (opt) setNativeValue(HTMLSelectElement.prototype, sel, opt.value);
      }
      if (sel.value.trim() !== "") filled.push("country");
    }
  }

  const containers = [...document.querySelectorAll("fieldset, [role='radiogroup'], .application-question, .field, [data-field-path]")];
  const yesNoMap = yesNo || {};
  for (const [key, meta] of Object.entries(yesNoQuestions)) {
    const answer = (yesNoMap[key] || "").toLowerCase();
    if (answer !== "yes" && answer !== "no") continue;
    const answerRe = answer === "yes" ? /^yes\b/i : /^no\b/i;

    const sel = selects.find((s) => meta.pattern.test(questionTextOf(s)));
    if (sel) {
      if (sel.value.trim() === "") {
        const opt = [...sel.options].find((o) => o.value.trim() !== "" && answerRe.test(cleanText(o.textContent)));
        if (opt) setNativeValue(HTMLSelectElement.prototype, sel, opt.value);
      }
      if (sel.value.trim() !== "") filled.push(meta.label);
      continue;
    }
    for (const box of containers) {
      const heading = box.querySelector("legend, label, .label, [data-automation-id='formLabel']");
      const qText = cleanText(heading ? heading.textContent : box.getAttribute("aria-label"));
      if (!qText || !meta.pattern.test(qText)) continue;
      const radios = [...box.querySelectorAll("input[type='radio']")].filter(visible);
      if (radios.length >= 2) {
        if (radios.some((r) => r.checked)) { filled.push(meta.label); break; }
        const target = radios.find((r) => answerRe.test(labelOf(r)) || answerRe.test(r.value));
        if (target) {
          target.checked = true;
          target.dispatchEvent(new Event("change", { bubbles: true }));
          target.dispatchEvent(new Event("input", { bubbles: true }));
          filled.push(meta.label);
          break;
        }
      }
      const btns = [...box.querySelectorAll("button[type='button']")].filter(visible);
      const yesBtn = btns.find((b) => /^yes$/i.test(cleanText(b.textContent)));
      const noBtn = btns.find((b) => /^no$/i.test(cleanText(b.textContent)));
      if (yesBtn && noBtn) {
        const pressed = yesBtn.getAttribute("aria-pressed") === "true" || noBtn.getAttribute("aria-pressed") === "true";
        if (!pressed) (answer === "yes" ? yesBtn : noBtn).click();
        filled.push(meta.label);
        break;
      }
    }
  }

  const referralVal = ((values || {})["referral source"] || "").trim();
  if (referralVal) {
    const sel = selects.find((s) => labels["referral source"].test(questionTextOf(s)));
    if (sel) {
      if (sel.value.trim() === "") {
        const want = referralVal.toLowerCase();
        const opt = [...sel.options].find((o) => o.value.trim() !== "" && cleanText(o.textContent).toLowerCase().includes(want));
        if (opt) setNativeValue(HTMLSelectElement.prototype, sel, opt.value);
      }
      if (sel.value.trim() !== "") filled.push("referral source");
    }
  }

  if (eeoOptOut) {
    for (const meta of eeoQuestions) {
      const sel = selects.find((s) => meta.pattern.test(questionTextOf(s)));
      if (sel) {
        if (sel.value.trim() === "") {
          const opt = [...sel.options].find((o) => o.value.trim() !== "" && eeoOptOutRe.test(cleanText(o.textContent)));
          if (opt) setNativeValue(HTMLSelectElement.prototype, sel, opt.value);
        }
        if (sel.value.trim() !== "") filled.push(meta.label);
        continue;
      }
      for (const box of containers) {
        const heading = box.querySelector("legend, label, .label, [data-automation-id='formLabel']");
        const qText = cleanText(heading ? heading.textContent : box.getAttribute("aria-label"));
        if (!qText || !meta.pattern.test(qText)) continue;
        const radios = [...box.querySelectorAll("input[type='radio']")].filter(visible);
        if (radios.length >= 2) {
          if (radios.some((r) => r.checked)) { filled.push(meta.label); break; }
          const target = radios.find((r) => eeoOptOutRe.test(labelOf(r)) || eeoOptOutRe.test(r.value));
          if (target) {
            target.checked = true;
            target.dispatchEvent(new Event("change", { bubbles: true }));
            target.dispatchEvent(new Event("input", { bubbles: true }));
            filled.push(meta.label);
            break;
          }
        }
        const btns = [...box.querySelectorAll("button[type='button']")].filter(visible);
        const optBtn = btns.find((b) => eeoOptOutRe.test(cleanText(b.textContent)));
        if (optBtn) {
          if (optBtn.getAttribute("aria-pressed") !== "true") optBtn.click();
          filled.push(meta.label);
          break;
        }
      }
    }
  }

  return filled;
}

function runExtractQuestions() {
  const maxQuestions = 12;
  const maxLabelLen = 500;
  for (const el of document.querySelectorAll("[data-autopilot-qid]")) el.removeAttribute("data-autopilot-qid");
  const cleanText = (s) => (s || "").replace(/[*✱]/g, "").replace(/\s+/g, " ").trim();
  const skipAC = new Set(["given-name", "family-name", "name", "email", "tel", "organization", "url", "street-address", "postal-code", "sex", "new-password", "current-password", "one-time-code"]);
  const isSkippedAC = (ac) => (ac || "").toLowerCase().split(/\s+/).filter(Boolean).some((t) => skipAC.has(t) || t.startsWith("address-") || t.startsWith("country") || t.startsWith("cc-") || t.startsWith("bday"));
  const stdLabels = [
    /^first name$/i, /^last name$/i, /^(full )?name$/i, /^email( address)?$/i, /^phone( number)?$/i,
    /^(current )?(location|city)( \(city\))?$|^where are you (currently )?located\??$/i,
    /^(current )?(company|employer|organization)( name)?$/i, /^(current )?(job )?title$/i,
    /^years of (relevant )?experience$/i, /^notice period$/i,
    /^linkedin( profile)?( url| link)?$/i, /^github( profile)?( url| link)?$/i,
    /^(personal )?(website|portfolio)( url| link)?$/i, /^country$/i, /^postal|zip( code)?$/i, /^address$/i,
  ];
  const sensAttrRe = /search|filter|captcha|otp|password|salary|comp|eeo|gender|race|veteran|disability/i;
  const sensLabelRe = /\b(salary|compensation|pay range|desired pay|hourly rate|expected (comp|compensation|pay|salary)|equity|bonus|gender|pronoun|sexual orientation|race|ethnicity|hispanic|latino|veteran|military|disability|handicap|lgbtq|transgender|date of birth|birthday|age|ssn|sin|social security|social insurance|tax id|passport|driver'?s? license|visa|spons?orship|authorized to work|legally (authorized|permitted|eligible)|background check|criminal|felony|conviction|drug test|signature|initials|password|captcha|verification code|otp)\b/i;
  const genericPhRe = /^(type( your answer)? here|enter( your)?( text| answer)?|write( your answer)? here|your answer|please explain)\.?$/i;

  const labelOf = (el) => {
    if (el.labels && el.labels[0]) { const t = cleanText(el.labels[0].textContent); if (t) return t; }
    const lb = el.getAttribute("aria-labelledby");
    if (lb) { const t = cleanText(lb.split(/\s+/).map((id) => document.getElementById(id)).filter(Boolean).map((n) => n.textContent).join(" ")); if (t) return t; }
    const aria = cleanText(el.getAttribute("aria-label")); if (aria) return aria;
    const wrap = el.closest("label"); if (wrap) { const t = cleanText(wrap.textContent); if (t) return t; }
    const box = el.closest("fieldset, [role='group'], .application-question, .field, [data-field-path], [class*='field'], [class*='question']");
    if (box) { const h = box.querySelector("legend, label, .label, .application-label, [data-automation-id='formLabel']"); if (h) { const t = cleanText(h.textContent); if (t) return t; } }
    const ph = cleanText(el.getAttribute("placeholder"));
    if (ph.length >= 15 && !genericPhRe.test(ph)) return ph;
    return "";
  };

  const out = [];
  for (const el of document.querySelectorAll("textarea, input")) {
    if (out.length >= maxQuestions) break;
    if (el.disabled || el.readOnly || el.getClientRects().length === 0) continue;
    const isTA = el instanceof HTMLTextAreaElement;
    if (!isTA) {
      if (!(el instanceof HTMLInputElement)) continue;
      if (!["text", ""].includes(el.type) || el.getAttribute("role") === "combobox") continue;
      if (el.maxLength > 0 && el.maxLength < 10) continue;
    }
    if ((el.value || "").trim() !== "" || isSkippedAC(el.getAttribute("autocomplete"))) continue;
    if (sensAttrRe.test(`${el.id || ""} ${el.name || ""}`)) continue;
    let label = labelOf(el);
    if (!label || stdLabels.some((re) => re.test(label)) || sensLabelRe.test(label)) continue;
    if (label.length > maxLabelLen) label = label.slice(0, maxLabelLen).trim();
    const qid = `q${out.length + 1}`;
    el.setAttribute("data-autopilot-qid", qid);
    out.push({
      id: qid,
      label,
      placeholder: cleanText(el.getAttribute("placeholder")),
      multiline: isTA,
      max_length: el.maxLength > 0 ? el.maxLength : 0,
      required: Boolean(el.required || el.getAttribute("aria-required") === "true"),
    });
  }
  return out;
}

function runFillAnswers({ answers }) {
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
    if (el.maxLength > 0 && val.length > el.maxLength) val = val.slice(0, el.maxLength);
    if (el instanceof HTMLTextAreaElement) setNativeValue(HTMLTextAreaElement.prototype, el, val);
    else if (el instanceof HTMLInputElement) setNativeValue(HTMLInputElement.prototype, el, val);
    else continue;
    if ((el.value || "").trim() !== "") filled.push(qid);
  }
  return filled;
}
