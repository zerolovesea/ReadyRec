(() => {
  const panel = document.getElementById("compute");
  const config = panel?.querySelector(".res-config");
  if (!config) return;
  const figure = config.querySelector(".res-figure");
  const fields = config.querySelectorAll("[data-res-fields]");
  const reduced = window.matchMedia("(prefers-reduced-motion: reduce)");
  const value = (key) =>
    config.querySelector('[name="res-' + key + '"]:checked').value;

  function read() {
    const kind = value("kind");
    if (kind === "single") {
      const shards = Number(value("shards"));
      return {
        kind,
        host: value("host"),
        shards,
        label: "单机 · " + shards + " 分片",
      };
    }
    const executors = Number(value("executors"));
    const cores = Number(value("cores"));
    return {
      kind,
      executors,
      cores,
      memoryGiB: Number(value("memory")),
      shards: executors * cores,
      label: "Spark · " + executors + " × " + cores + " 核",
    };
  }

  function render() {
    const next = read();
    const lanes = next.cores ?? next.shards;
    for (const field of fields)
      field.hidden = field.dataset.resFields !== next.kind;
    figure.classList.toggle("res-pair", next.executors === 2);
    figure.style.setProperty("--res-halves", lanes >= 2 ? 1 : 0);
    figure.style.setProperty("--res-quarters", lanes === 4 ? 1 : 0);
    figure.style.setProperty("--res-level", next.memoryGiB === 2 ? 1 : 0);
    figure.querySelector("span").textContent =
      next.kind === "cluster"
        ? "共 " +
          next.shards +
          " 核 · " +
          next.executors * next.memoryGiB +
          " GiB"
        : next.host === "remote"
          ? "远程主机 CPU"
          : "本机 CPU";
    figure.querySelector("strong").textContent = next.shards + " 分片";
    return next;
  }

  config.addEventListener("change", () => {
    const detail = render();
    if (!reduced.matches) {
      figure.querySelectorAll(".res-charge").forEach((path, index) => {
        path.getAnimations().forEach((animation) => animation.cancel());
        path.animate(
          { strokeDashoffset: [6, -102] },
          { duration: 760, delay: 85 * index, easing: "ease-in-out" },
        );
      });
    }
    panel.dispatchEvent(
      new CustomEvent("resourcechange", { detail, bubbles: true }),
    );
  });

  // Data-source changes can set the mode without echoing a user edit.
  function setKind(kind) {
    if (kind !== "single" && kind !== "cluster") return;
    config.querySelector('[name="res-kind"][value="' + kind + '"]').checked =
      true;
    render();
  }

  render();
  window.ReadyRecResources = { read, setKind };
})();
