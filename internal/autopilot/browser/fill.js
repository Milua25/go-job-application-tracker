function ({ values, selectors, yesNo, country, eeoOptOut }) {
  // Fields without a fixed ID are matched by their whole label, so a question
  // that only mentions LinkedIn or location is left alone.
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
    workAuthCanada: {
      label: "work authorization (Canada)",
      pattern: /\b(authorized|eligible|legally permitted)\b.*\bcanada\b/i,
    },
    workAuthUS: {
      label: "work authorization (US)",
      pattern: /\b(authorized|eligible|legally permitted)\b.*\b(united states|u\.s\.a?\.?|us)\b/i,
    },
    workAuthResidence: {
      label: "work authorization (residence)",
      pattern: /\b(authorized|eligible|legally permitted)\b.*\b(country (you |where you )?(currently )?reside|country of residence)\b/i,
    },
    requiresSponsorship: {
      label: "sponsorship",
      pattern: /\b(require|need)\b.*\bspons?orship\b/i,
    },
    willingToRelocate: {
      label: "relocation",
      pattern: /\b(willing|open|able)\b.*\brelocat(e|ion)\b|\bopen to relocating\b/i,
    },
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
      const t = cleanText(
        labelledBy
          .split(/\s+/)
          .map((id) => document.getElementById(id))
          .filter(Boolean)
          .map((n) => n.textContent)
          .join(" ")
      );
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
    el instanceof HTMLInputElement &&
    ["text", "email", "tel", "url"].includes(el.type) &&
    !el.disabled && !el.readOnly &&
    el.getAttribute("role") !== "combobox" &&
    el.getClientRects().length > 0;
  // Greenhouse, Lever and Ashby render location autocomplete fields with
  // role="combobox", so allow combobox inputs specifically for location.
  const usableLocation = (el) =>
    el instanceof HTMLInputElement &&
    ["text", "search", ""].includes(el.type) &&
    !el.disabled && !el.readOnly &&
    el.getClientRects().length > 0;

  const setNativeValue = (proto, el, val) => {
    Object.getOwnPropertyDescriptor(proto, "value").set.call(el, val);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
  };

  const allInputs = [...document.querySelectorAll("input")];
  const inputs = allInputs.filter(usable);
  const locationInputs = allInputs.filter(usableLocation);
  const filled = [];
  const hasSplitName = Boolean(
    (selectors["first name"] && [...document.querySelectorAll(selectors["first name"])].find(usable)) ||
    (selectors["last name"] && [...document.querySelectorAll(selectors["last name"])].find(usable)) ||
    inputs.find((i) => labels["first name"].test(labelOf(i)) || labels["last name"].test(labelOf(i)))
  );

  for (const [name, value] of Object.entries(values || {})) {
    if (!value) continue;
    if (name === "full name" && hasSplitName && !selectors["full name"]) continue;
    const isLoc = name === "location";
    const check = isLoc ? usableLocation : usable;
    const pool = isLoc ? locationInputs : inputs;
    let el = selectors[name] ? [...document.querySelectorAll(selectors[name])].find(check) : undefined;
    if (!el && name === "full name" && hasSplitName) continue;
    if (!el && labels[name]) el = pool.find((i) => labels[name].test(labelOf(i)));
    if (!el) continue;
    if (el.value.trim() === "") {
      if (isLoc) el.focus();
      // React only notices a change made through the original setter.
      setNativeValue(HTMLInputElement.prototype, el, value);
    }
    if (el.value.trim() !== "") filled.push(name);
  }

  // Country <select> when explicitly configured in profile.yaml.
  const selects = [...document.querySelectorAll("select")].filter(visible);
  if (country) {
    const sel = selects.find((s) => /^country$/i.test(questionTextOf(s)));
    if (sel) {
      if (sel.value.trim() === "") {
        const want = country.toLowerCase();
        const opt = [...sel.options].find(
          (o) => o.value.trim() !== "" && (cleanText(o.textContent).toLowerCase() === want || o.value.trim().toLowerCase() === want)
        );
        if (opt) setNativeValue(HTMLSelectElement.prototype, sel, opt.value);
      }
      if (sel.value.trim() !== "") filled.push("country");
    }
  }

  // Factual yes/no questions configured in profile.yaml.
  const yesNoMap = yesNo || {};
  for (const [key, meta] of Object.entries(yesNoQuestions)) {
    const answer = (yesNoMap[key] || "").toLowerCase();
    if (answer !== "yes" && answer !== "no") continue;
    const answerRe = answer === "yes" ? /^yes\b/i : /^no\b/i;

    // 1. <select> dropdown
    const sel = selects.find((s) => meta.pattern.test(questionTextOf(s)));
    if (sel) {
      if (sel.value.trim() === "") {
        const opt = [...sel.options].find((o) => o.value.trim() !== "" && answerRe.test(cleanText(o.textContent)));
        if (opt) setNativeValue(HTMLSelectElement.prototype, sel, opt.value);
      }
      if (sel.value.trim() !== "") filled.push(meta.label);
      continue;
    }

    // 2. Radio group or Ashby-style two-button Yes/No toggle inside a question container.
    const containers = [...document.querySelectorAll("fieldset, [role='radiogroup'], .application-question, .field, [data-field-path]")];
    let matched = false;
    for (const box of containers) {
      const heading = box.querySelector("legend, label, .label, [data-automation-id='formLabel']");
      const qText = cleanText(heading ? heading.textContent : box.getAttribute("aria-label"));
      if (!qText || !meta.pattern.test(qText)) continue;

      const radios = [...box.querySelectorAll("input[type='radio']")].filter(visible);
      if (radios.length >= 2) {
        if (radios.some((r) => r.checked)) {
          filled.push(meta.label);
          matched = true;
          break;
        }
        const target = radios.find((r) => answerRe.test(labelOf(r)) || answerRe.test(r.value));
        if (target) {
          target.checked = true;
          target.dispatchEvent(new Event("change", { bubbles: true }));
          target.dispatchEvent(new Event("input", { bubbles: true }));
          filled.push(meta.label);
          matched = true;
          break;
        }
      }

      const btns = [...box.querySelectorAll("button[type='button']")].filter(visible);
      const yesBtn = btns.find((b) => /^yes$/i.test(cleanText(b.textContent)));
      const noBtn = btns.find((b) => /^no$/i.test(cleanText(b.textContent)));
      if (yesBtn && noBtn) {
        const pressed = yesBtn.getAttribute("aria-pressed") === "true" || noBtn.getAttribute("aria-pressed") === "true";
        if (!pressed) {
          (answer === "yes" ? yesBtn : noBtn).click();
        }
        filled.push(meta.label);
        matched = true;
        break;
      }
    }
    if (matched) continue;
  }

  // Referral source <select> when explicitly configured in profile.yaml.
  const referralVal = ((values || {})["referral source"] || "").trim();
  if (referralVal) {
    const sel = selects.find((s) => labels["referral source"].test(questionTextOf(s)));
    if (sel) {
      if (sel.value.trim() === "") {
        const want = referralVal.toLowerCase();
        const opt = [...sel.options].find(
          (o) => o.value.trim() !== "" && cleanText(o.textContent).toLowerCase().includes(want)
        );
        if (opt) setNativeValue(HTMLSelectElement.prototype, sel, opt.value);
      }
      if (sel.value.trim() !== "") filled.push("referral source");
    }
  }

  // Optional EEO / demographics opt-out ("Prefer not to say" / "Decline to self-identify").
  if (eeoOptOut) {
    const containers = [...document.querySelectorAll("fieldset, [role='radiogroup'], .application-question, .field, [data-field-path]")];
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
          if (radios.some((r) => r.checked)) {
            filled.push(meta.label);
            break;
          }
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
