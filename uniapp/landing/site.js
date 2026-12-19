const dialog = document.querySelector("dialog");
const preview = dialog.querySelector(".preview");
const devices = document.querySelectorAll(".showcase .device");
const choices = dialog.querySelectorAll(".switch button");

function showScreen(index) {
  preview.replaceChildren(devices[index].cloneNode(true));
  choices.forEach((choice, position) => {
    choice.setAttribute("aria-pressed", String(position === index));
  });
}

document.querySelectorAll('[aria-haspopup="dialog"]').forEach(button => {
  button.addEventListener("click", () => {
    showScreen(Number(button.dataset.preview || 0));
    dialog.showModal();
  });
});

choices.forEach((choice, index) => {
  choice.addEventListener("click", () => showScreen(index));
});

dialog.addEventListener("click", (event) => {
  if (event.target !== dialog) return;
  const bounds = dialog.getBoundingClientRect();
  if (event.clientX < bounds.left || event.clientX > bounds.right ||
      event.clientY < bounds.top || event.clientY > bounds.bottom) {
    dialog.close();
  }
});

const examples = document.querySelectorAll(".match-switch button");
const scoreboard = document.querySelector(".score-line output");
examples.forEach(button => {
  button.addEventListener("click", () => {
    examples.forEach(item => item.setAttribute("aria-pressed", String(item === button)));
    scoreboard.querySelector("b").textContent = button.dataset.score;
    scoreboard.querySelector("small").textContent = button.dataset.status;
  });
});

const links = Array.from(document.querySelectorAll("nav a"));
const sections = links.map(link => document.querySelector(link.hash));

function highlightSection() {
  const atEnd = window.scrollY + window.innerHeight >= document.documentElement.scrollHeight - 2;
  const target = links.findIndex(link => link.hash === location.hash);
  const bar = document.querySelector("header").getBoundingClientRect().bottom;
  let active = 0;
  if (atEnd) {
    // Two anchor destinations can share the same scroll position on tall screens.
    const pinned = target >= 0 && sections[target].getBoundingClientRect().top >= bar - 2;
    active = pinned ? target : window.scrollY > 0 ? sections.length - 1 : 0;
  } else {
    sections.forEach((section, index) => {
      if (section.getBoundingClientRect().top <= Math.max(bar + 2, window.innerHeight * 0.3)) active = index;
    });
  }
  links.forEach((link, index) => {
    if (index === active) link.setAttribute("aria-current", "location");
    else link.removeAttribute("aria-current");
  });
}

window.addEventListener("scroll", highlightSection, { passive: true });
window.addEventListener("resize", highlightSection);
window.addEventListener("hashchange", highlightSection);
document.querySelectorAll("details").forEach(item => item.addEventListener("toggle", highlightSection));
highlightSection();
