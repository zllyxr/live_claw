"use strict";
(() => {
  const handler = document.getElementById("lang_hndlr");
  const box = document.querySelector(".lang_box");
  const menu = document.querySelector(".lang_inn");
  if (!handler || !box || !menu) return;
  const mobile = () => matchMedia("(max-width: 768px)").matches;
  const reset = () => { menu.style.display = mobile() ? "none" : ""; };
  reset();
  handler.addEventListener("click", event => {
    if (!mobile()) return;
    event.preventDefault();
    event.stopPropagation();
    menu.style.display = menu.style.display === "inline-block" ? "none" : "inline-block";
  });
  document.addEventListener("click", event => {
    if (mobile() && !box.contains(event.target)) menu.style.display = "none";
  });
  menu.addEventListener("click", event => event.stopPropagation());
  window.addEventListener("resize", reset, { passive: true });
})();
