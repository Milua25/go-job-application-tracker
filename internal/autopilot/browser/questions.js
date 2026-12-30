function () {
  const maxQuestions = 12;
  const maxLabelLen = 500;

  // Clear any tags from an earlier scan so IDs stay fresh.
  for (const el of document.querySelectorAll("[data-autopilot-qid]")) {
    el.removeAttribute("data-autopilot-qid");
  }

  const cleanText = (s) => (s || "").replace(/[*✱]/g, "").replace(/\s+/g, " ").trim();

  const skipAutocomplete = new Set([
    "given-name", "family-name", "name", "email", "tel", "organization", "url",
    "street-address", "postal-code", "sex", "new-password", "current-password",
    "one-time-code",
  ]);
  const isSkippedAutocomplete = (ac) => {
    const tokens = (ac || "").toLowerCase().split(/\s+/).filter(Boolean);
    for (const t of tokens) {
      if (skipAutocomplete.has(t)) return true;
      if (t.startsWith("address-") || t.startsWith("country") || t.startsWith("cc-") || t.startsWith("bday")) {
        return true;
      }
    }
    return false;
  };

  const standardContactLabels = [
    /^first name$/i,
    /^last name$/i,
    /^(full )?name$/i,
    /^email( address)?$/i,
    /^phone( number)?$/i,
    /^(current )?(location|city)( \(city\))?$|^where are you (currently )?located\??$/i,
    /^(current )?(company|employer|organization)( name)?$/i,
    /^(current )?(job )?title$/i,
    /^years of (relevant )?experience$/i,
    /^notice period$/i,
    /^linkedin( profile)?( url| link)?$/i,
    /^github( profile)?( url| link)?$/i,
    /^(personal )?(website|portfolio)( url| link)?$/i,
    /^country$/i,
    /^postal|zip( code)?$/i,
    /^address$/i,
  ];

  const sensitiveAttrRe = /search|filter|captcha|otp|password|salary|comp|eeo|gender|race|veteran|disability/i;
  const sensitiveLabelRe = /\b(salary|compensation|pay range|desired pay|hourly rate|expected (comp|compensation|pay|salary)|equity|bonus|gender|pronoun|sexual orientation|race|ethnicity|hispanic|latino|veteran|military|disability|handicap|lgbtq|transgender|date of birth|birthday|age|ssn|sin|social security|social insurance|tax id|passport|driver'?s? license|visa|spons?orship|authorized to work|legally (authorized|permitted|eligible)|background check|criminal|felony|conviction|drug test|signature|initials|password|captcha|verification code|otp)\b/i;
  const genericPlaceholderRe = /^(type( your answer)? here|enter( your)?( text| answer)?|write( your answer)? here|your answer|please explain)\.?$/i;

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
    const container = el.closest("fieldset, [role='group'], .application-question, .field, [data-field-path], [class*='field'], [class*='question']");
    if (container) {
      const heading = container.querySelector("legend, label, .label, .application-label, [data-automation-id='formLabel']");
      if (heading) {
        const t = cleanText(heading.textContent);
        if (t) return t;
      }
    }
    const ph = cleanText(el.getAttribute("placeholder"));
    if (ph.length >= 15 && !genericPlaceholderRe.test(ph)) {
      return ph;
    }
    return "";
  };

  const isVisible = (el) => !el.disabled && !el.readOnly && el.getClientRects().length > 0;
  const candidates = [...document.querySelectorAll("textarea, input")];
  const questions = [];

  for (const el of candidates) {
    if (questions.length >= maxQuestions) break;
    if (!isVisible(el)) continue;

    const isTextarea = el instanceof HTMLTextAreaElement;
    if (!isTextarea) {
      if (!(el instanceof HTMLInputElement)) continue;
      if (!["text", ""].includes(el.type)) continue;
      if (el.getAttribute("role") === "combobox") continue;
      if (el.maxLength > 0 && el.maxLength < 10) continue;
    }

    if ((el.value || "").trim() !== "") continue;
    if (isSkippedAutocomplete(el.getAttribute("autocomplete"))) continue;

    const attrKey = `${el.id || ""} ${el.name || ""}`;
    if (sensitiveAttrRe.test(attrKey)) continue;

    let label = labelOf(el);
    if (!label) continue;
    if (standardContactLabels.some((re) => re.test(label))) continue;
    if (sensitiveLabelRe.test(label)) continue;

    if (label.length > maxLabelLen) {
      label = label.slice(0, maxLabelLen).trim();
    }

    const qid = `q${questions.length + 1}`;
    el.setAttribute("data-autopilot-qid", qid);
    questions.push({
      id: qid,
      label,
      placeholder: cleanText(el.getAttribute("placeholder")),
      multiline: isTextarea,
      max_length: el.maxLength > 0 ? el.maxLength : 0,
      required: Boolean(el.required || el.getAttribute("aria-required") === "true"),
    });
  }

  return questions;
}
