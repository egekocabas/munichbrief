(() => {
  const consent = document.getElementById("turnstile-consent");
  const form = consent.form;
  const fields = form.querySelector("fieldset");
  const submit = form.querySelector('[type="submit"]');
  const container = document.getElementById("turnstile-widget");
  const error = document.getElementById("turnstile-error");
  let widget;
  let script;
  let generation = 0;

  function reset() {
    generation++;
    consent.checked = false;
    fields.disabled = submit.disabled = true;
    error.hidden = true;
    if (widget !== undefined) window.turnstile.remove(widget);
    widget = undefined;
    container.replaceChildren();
  }

  function render() {
    if (!consent.checked || widget !== undefined) return;
    const current = generation;
    function failed() {
      if (current !== generation) return;
      submit.disabled = true;
      error.hidden = false;
      return true;
    }
    try {
      widget = window.turnstile.render(container, {
        sitekey: container.dataset.sitekey,
        action: "contact",
        size: "flexible",
        callback(token) {
          if (current !== generation || !consent.checked || !token) return;
          error.hidden = true;
          submit.disabled = false;
        },
        "expired-callback": failed,
        "error-callback": failed,
        "timeout-callback": failed,
        "unsupported-callback": failed,
      });
    } catch {
      failed();
    }
  }

  consent.addEventListener("change", () => {
    if (!consent.checked) return reset();
    fields.disabled = false;
    if (window.turnstile) return render();
    if (script) return;
    script = document.createElement("script");
    script.src = "https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit";
    script.async = true;
    script.onload = render;
    script.onerror = () => {
      script.remove();
      script = undefined;
      if (consent.checked) error.hidden = false;
    };
    document.head.append(script);
  });

  // A restored page must never reuse a previous opt-in or single-use token.
  reset();
  consent.disabled = false;
  window.addEventListener("pagehide", reset);
  window.addEventListener("pageshow", event => { if (event.persisted) reset(); });
})();
