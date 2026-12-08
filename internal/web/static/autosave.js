// Saves a partner as soon as one is picked, instead of after pressing Save.
// Optional: without JavaScript the Save button next to each list does the
// same, so the page works either way.
for (const form of document.querySelectorAll("form.partner")) {
  const select = form.querySelector("select");
  const button = form.querySelector("button");
  if (!select || !button) continue;
  button.hidden = true;
  select.addEventListener("change", () => {
    form.requestSubmit();
    // Not disabled, which would leave its value out of the form: just stop a
    // second change while the page reloads.
    select.setAttribute("aria-busy", "true");
    select.style.pointerEvents = "none";
  });
}
