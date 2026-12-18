(() => {
  "use strict";
  const root = document.getElementById("tasks");
  const pick = (id) => root.querySelector("#goal-" + id);
  const scenes = [...root.querySelectorAll("[data-scene]")];
  let methods;
  const menu = [...root.querySelectorAll("[data-goal]")];
  const options = pick("values");
  const selection = new Map();
  const reduced = matchMedia("(prefers-reduced-motion: reduce)");
  function tag(name, text) {
    const node = document.createElement(name);
    if (text != null) node.textContent = text;
    return node;
  }
  function reveal(target, delay = 0) {
    if (reduced.matches) return;
    target.getAnimations().forEach((a) => a.cancel());
    target.animate(
      [
        { opacity: 0.2, transform: "translateY(5px)" },
        { opacity: 1, transform: "none" },
      ],
      {
        duration: 315,
        delay,
        fill: "backwards",
        easing: "cubic-bezier(.18,.78,.26,1)",
      },
    );
  }
  function compute(key, index) {
    const { columns, rows, metrics } = methods[key].run(index);
    selection.set(key, index);
    [...options.children].forEach((button, i) => {
      button.setAttribute("aria-pressed", String(i === index));
    });
    pick("metrics").replaceChildren(
      ...metrics.map(([label, value]) => {
        const metric = tag("div");
        metric.append(tag("span", label), tag("b", value));
        return metric;
      }),
    );
    const header = tag("tr");
    header.append(...columns.map((name) => tag("th", name)));
    pick("columns").replaceChildren(header);
    pick("values-table").replaceChildren(
      ...rows.map(([who, what, score, size]) => {
        const row = tag("tr");
        const value = tag("td");
        const bar = tag("i");
        bar.style.setProperty("--amount", Math.max(0, Math.min(1, size)));
        value.append(bar, tag("b", score));
        row.append(tag("td", who), tag("td", what), value);
        return row;
      }),
    );
    reveal(pick("metrics"));
    [...pick("values-table").children].forEach((row, i) => reveal(row, i * 40));
  }
  function show(tab) {
    const key = tab.dataset.goal;
    const model = methods[key];
    menu.forEach((button) =>
      button.setAttribute("aria-pressed", String(tab === button)),
    );
    pick("input").textContent = model.input;
    pick("method").textContent = model.method;
    pick("output").textContent = tab.querySelector("small").textContent;
    pick("parameter").textContent = model.param;
    options.replaceChildren(
      ...model.choices.map((text, i) => {
        const button = tag("button", text);
        button.type = "button";
        button.addEventListener("click", () => compute(key, i));
        return button;
      }),
    );
    compute(key, selection.get(key) ?? (key === "strategy" ? 2 : 1));
    reveal(root.querySelector(".goal-flow"));
  }
  for (const button of menu)
    button.addEventListener("click", () => show(button));
  function changeScene(button) {
    const name = button.dataset.scene;
    methods = window.ReadyRecObjectives[name];
    const { outputs } = window.ReadyRecScenarios[name].labels;
    scenes.forEach((b) => b.setAttribute("aria-pressed", String(b === button)));
    menu.forEach((b, i) => {
      b.querySelector("small").textContent = outputs[i];
    });
    show(menu.find((b) => b.getAttribute("aria-pressed") === "true"));
  }
  scenes.forEach((button) =>
    button.addEventListener("click", () => changeScene(button)),
  );
  changeScene(scenes[0]);
  if ("IntersectionObserver" in window) {
    new IntersectionObserver(([entry]) => {
      root.classList.toggle("goal-visible", entry.isIntersecting);
    }).observe(root);
  }
})();
