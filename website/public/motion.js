(() => {
  "use strict";

  const one = (selector, root = document) => root.querySelector(selector);
  const all = (selector, root = document) => [
    ...root.querySelectorAll(selector),
  ];
  const byId = (id) => document.getElementById(id);
  const media = window.matchMedia("(max-width: 900px)");
  const theme = one(".theme");
  function renderTheme(night) {
    document.documentElement.classList.toggle("night", night);
    theme.setAttribute("aria-pressed", String(night));
  }
  try {
    renderTheme(localStorage.getItem("readyrec.site.theme") === "dark");
  } catch {
    // Browsers can disable local storage for standalone HTML.
  }
  theme.addEventListener("click", () => {
    const night = !document.documentElement.classList.contains("night");
    renderTheme(night);
    try {
      localStorage.setItem("readyrec.site.theme", night ? "dark" : "light");
    } catch {
      // The current document still uses the requested theme.
    }
  });

  function align(list) {
    if (!list.classList.contains("tabs")) return;
    const active = one("[aria-selected=true]", list);
    if (!active || !active.offsetWidth) return;
    list.style.setProperty("--x", active.offsetLeft + "px");
    list.style.setProperty("--width", active.offsetWidth + "px");
    if (!list.classList.contains("measured")) {
      requestAnimationFrame(() => list.classList.add("measured"));
    }
  }
  function select(tab, focus = false) {
    const list = tab.closest("[role=tablist]");
    for (const button of all("[role=tab]", list)) {
      const active = button === tab;
      button.setAttribute("aria-selected", String(active));
      button.tabIndex = active ? 0 : -1;
      const panel = byId(button.getAttribute("aria-controls"));
      panel.hidden = !active;
      if (active && list === chapters) scrollImageToOrigin();
      if (active && panel.id === "receive") renderList();
    }
    align(list);
    if (focus) tab.focus({ preventScroll: true });
  }
  const chapters = one(".chapters");
  const stages = all("[role=tab]", chapters);
  let sequence;
  const orientSteps = () => {
    one(".steps").setAttribute(
      "aria-orientation",
      media.matches ? "horizontal" : "vertical",
    );
  };
  // Move the scroll position as well as the tab. The next scroll continues
  // from the chapter selected with a pointer or keyboard.
  function scrollToChapter(tab, behavior) {
    const index = stages.indexOf(tab);
    if (index < 0 || !sequence) return;
    window.scrollTo({
      top:
        sequence.start +
        ((sequence.end - sequence.start) * index) / (stages.length - 1),
      behavior,
    });
  }
  function activate(tab, focus = false) {
    select(tab, focus);
    scrollToChapter(tab, "instant");
  }
  orientSteps();
  media.addEventListener("change", orientSteps);
  for (const list of all("[role=tablist]")) {
    const tabs = all("[role=tab]", list);
    for (const tab of tabs) {
      tab.addEventListener("click", () => activate(tab));
    }
    list.addEventListener("keydown", (event) => {
      const index = tabs.indexOf(event.target);
      if (index < 0) return;
      const vertical = list.getAttribute("aria-orientation") === "vertical";
      const next = {
        Home: 0,
        End: tabs.length - 1,
        [vertical ? "ArrowUp" : "ArrowLeft"]:
          (index + tabs.length - 1) % tabs.length,
        [vertical ? "ArrowDown" : "ArrowRight"]: (index + 1) % tabs.length,
      }[event.key];
      if (next === undefined) return;
      event.preventDefault();
      activate(tabs[next], true);
    });
    if (list.classList.contains("tabs") && "ResizeObserver" in window)
      new ResizeObserver(() => align(list)).observe(list);
    align(list);
  }
  const syncTabs = () => all(".tabs").forEach(align);
  window.addEventListener("resize", syncTabs);
  document.fonts?.ready.then(syncTabs);

  // The examples are hand-authored. No MovieLens records or training metrics are shipped.
  const examples = {
    popular: [
      ["M074", "剧情"],
      ["M115", "动作"],
      ["M021", "喜剧"],
    ],
    content: [
      ["M108", "科幻"],
      ["M062", "冒险"],
      ["M036", "科幻"],
    ],
  };
  const covers = {
    content: ["sci-fi", "adventure", "forest"],
    popular: ["forest", "sci-fi", "adventure"],
  };
  for (const cell of all("#compare td"))
    cell.style.setProperty("--score", Number(cell.textContent) * 100 + "%");
  let choice = one("input[name=algo]:checked").value;
  let accepted = false;
  const accept = byId("accept");
  const feedback = byId("feedback");
  const download = byId("export");

  function renderList() {
    const title = one("[data-algo=" + choice + "] th").textContent;
    for (const el of all("[data-selected]")) el.textContent = title;
    for (const row of all("[data-algo]"))
      row.classList.toggle("selected", row.dataset.algo === choice);
    const rows = examples[choice].map(([item, category], index) => [
      index + 1,
      item,
      category,
    ]);
    const body = byId("movie-output");
    body.replaceChildren();
    for (const [index, row] of rows.entries()) {
      const tr = body.insertRow();
      for (const value of row) tr.insertCell().textContent = String(value);
      const cover = document.createElementNS(
        "http://www.w3.org/2000/svg",
        "svg",
      );
      cover.setAttribute("viewBox", "0 0 180 120");
      cover.setAttribute("aria-hidden", "true");
      const image = document.createElementNS(cover.namespaceURI, "use");
      image.setAttribute("href", "#cover-" + covers[choice][index]);
      cover.appendChild(image);
      tr.cells[1].prepend(cover);
    }
    accept.hidden = accepted;
    download.hidden = !accepted;
    if (accepted) {
      const lines = rows.map((row) =>
        ["simulation", choice, "U01", ...row].join(","),
      );
      const csv = ["source,model,user_id,rank,movie_id,genre", ...lines].join(
        "\r\n",
      );
      download.href =
        "data:text/csv;charset=utf-8," +
        encodeURIComponent("\ufeff" + csv + "\r\n");
    } else {
      download.removeAttribute("href");
    }
  }

  renderList();
  for (const btn of all("[data-next]")) {
    btn.addEventListener("click", () => select(byId(btn.dataset.next), true));
  }
  for (const input of all("input[name=algo]")) {
    input.addEventListener("change", () => {
      choice = input.value;
      accepted = false;
      feedback.textContent = "";
      renderList();
    });
  }
  accept.addEventListener("click", () => {
    accepted = true;
    renderList();
    feedback.textContent = "已模拟签收 3 条推荐，可下载示例名单。";
    download.focus({ preventScroll: true });
  });
  byId("repeat").addEventListener("click", () => {
    accepted = false;
    feedback.textContent = "";
    renderList();
    select(byId("join-tab"), true);
  });

  const screen = one(".screen");
  const zoom = byId("zoom");
  function setZoom(enlarged) {
    screen.classList.toggle("zoomed", enlarged);
    scrollImageToOrigin();
    zoom.setAttribute("aria-pressed", String(enlarged));
    one("span", zoom).textContent = enlarged ? "还原大小" : "放大查看";
    if (enlarged) {
      screen.tabIndex = 0;
      screen.focus({ preventScroll: true });
    } else {
      screen.removeAttribute("tabindex");
      zoom.focus({ preventScroll: true });
    }
  }
  function scrollImageToOrigin() {
    screen.scrollLeft = screen.scrollTop = 0;
  }
  zoom.addEventListener("click", () =>
    setZoom(!screen.classList.contains("zoomed")),
  );
  screen.addEventListener("click", () => zoom.click());
  byId("product").addEventListener("keydown", (event) => {
    if (event.key === "Escape" && screen.classList.contains("zoomed"))
      setZoom(false);
  });
  for (const link of all("[data-stage]")) {
    link.addEventListener("click", (event) => {
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey)
        return;
      const tab = byId(link.dataset.stage + "-tab");
      if (!sequence) {
        select(tab);
        return;
      }
      event.preventDefault();
      tab.focus({ preventScroll: true });
      scrollToChapter(tab, "smooth");
    });
  }

  const licenseToggle = byId("license-toggle");
  licenseToggle.addEventListener("click", () => {
    const list = byId("licenses");
    list.hidden = !list.hidden;
    licenseToggle.setAttribute("aria-expanded", String(!list.hidden));
    if (!list.hidden) list.scrollIntoView({ block: "nearest" });
  });

  const copy = byId("copy");
  const status = byId("copy-status");
  const initial = status.textContent;
  let timer;
  copy.addEventListener("click", async () => {
    clearTimeout(timer);
    const cmd = byId("cmd");
    try {
      await navigator.clipboard.writeText(cmd.textContent);
      copy.classList.add("success");
      status.textContent = "已复制。在项目根目录的终端中粘贴并运行。";
      timer = setTimeout(() => {
        copy.classList.remove("success");
        status.textContent = initial;
      }, 2500);
    } catch {
      copy.classList.remove("success");
      const range = document.createRange();
      range.selectNodeContents(cmd);
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
      status.textContent = "浏览器未允许自动复制。请手动复制选中的启动命令。";
    }
  });

  const address = byId("address");
  byId("local-launch").addEventListener("click", () =>
    select(byId("local-tab")),
  );
  function clearAddressError() {
    address.removeAttribute("aria-invalid");
    byId("address-error").textContent = "";
  }
  address.addEventListener("input", clearAddressError);
  window.addEventListener("pagehide", () => {
    address.value = "";
    clearAddressError();
  });
  byId("team-form").addEventListener("submit", (event) => {
    event.preventDefault();
    const raw = address.value.trim();
    let destination;
    try {
      destination = new URL(raw);
      if (
        !/^https:\/\//i.test(raw) ||
        destination.protocol !== "https:" ||
        destination.username ||
        destination.password ||
        /[?#\s\\]/.test(raw)
      )
        throw Error();
    } catch {
      byId("address-error").textContent =
        "请输入 HTTPS 站点地址，移除账号信息、查询参数和片段。";
      address.setAttribute("aria-invalid", "true");
      address.focus();
      return;
    }
    clearAddressError();
    window.open(destination.href, "_blank", "noopener,noreferrer");
  });

  // The page, keyboard shortcuts and inline controls also work without GSAP.
  const { gsap, ScrollTrigger } = window;
  if (!gsap || !ScrollTrigger) return;
  gsap.registerPlugin(ScrollTrigger);

  for (const anchor of all("nav a")) {
    ScrollTrigger.create({
      trigger: anchor.hash,
      start: "top 38%",
      end: "bottom 38%",
      onToggle: ({ isActive }) => {
        if (isActive) anchor.setAttribute("aria-current", "location");
        else anchor.removeAttribute("aria-current");
      },
    });
  }

  const motion = gsap.matchMedia();
  motion.add("(prefers-reduced-motion: no-preference)", () => {
    const intro = gsap.timeline({ defaults: { ease: "power3.out" } });
    intro
      .from(".hero-copy > :not(noscript)", {
        y: 14,
        opacity: 0,
        stagger: 0.065,
        duration: 0.52,
      })
      .from(
        ".still",
        { opacity: 0, scale: 0.92, duration: 0.56, stagger: 0.07 },
        0,
      );

    gsap
      .timeline({
        scrollTrigger: {
          trigger: ".hero",
          start: "top top",
          end: "bottom top",
          scrub: 0.35,
        },
      })
      .to(".signal", { scale: 0.79, yPercent: 20, ease: "none" }, 0)
      .to(".signal", { opacity: 0, ease: "power2.in" }, 0)
      .to(".hero-copy", { yPercent: -10, ease: "none" }, 0)
      .from(".preview", { scale: 0.94, ease: "power1.out" }, 0);

    for (const section of all(".section")) {
      gsap.from(
        section.querySelectorAll(
          "h2, .desk, article, .documents a, .start .tabs",
        ),
        {
          y: 18,
          opacity: 0,
          duration: 0.5,
          ease: "power2.out",
          stagger: 0.055,
          scrollTrigger: { trigger: section, start: "top 92%", once: true },
        },
      );
    }
  });

  motion.add(
    "(min-width: 901px) and (min-height: 640px) and (prefers-reduced-motion: no-preference)",
    () => {
      const product = byId("product");
      product.classList.add("sequenced");
      // CSS sticky keeps anchors, keyboard focus and browser history native.
      // Match the two crossovers to the smallest point of each scrubbed tween.
      const reel = gsap.timeline({
        scrollTrigger: {
          trigger: product,
          start: () => "top " + one(".mast").offsetHeight,
          end: "bottom bottom",
          scrub: true,
          onUpdate: ({ progress }) => {
            const index = Math.round(progress * (stages.length - 1));
            if (stages[index].getAttribute("aria-selected") !== "true")
              select(stages[index]);
          },
        },
        defaults: { ease: "power1.inOut" },
      });
      for (const [index, tab] of stages.entries()) {
        reel.addLabel(tab.id, index);
        if (index === 0) continue;
        reel
          .to(
            screen,
            { scale: 0.976, opacity: 0.82, duration: 0.24 },
            index - 0.74,
          )
          .to(screen, { scale: 1, opacity: 1, duration: 0.5 }, index - 0.5);
      }
      sequence = reel.scrollTrigger;
      return () => {
        product.classList.remove("sequenced");
        sequence = null;
      };
    },
  );

  document.fonts?.ready.then(() => ScrollTrigger.refresh());
})();
