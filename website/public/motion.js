(() => {
  "use strict";

  const one = (selector, root = document) => root.querySelector(selector);
  const all = (selector, root = document) => [
    ...root.querySelectorAll(selector),
  ];
  const byId = (id) => document.getElementById(id);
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

  function select(tab, focus = false) {
    const list = tab.closest("[role=tablist]");
    for (const button of all("[role=tab]", list)) {
      const active = button === tab;
      button.setAttribute("aria-selected", String(active));
      button.tabIndex = active ? 0 : -1;
      const panel = byId(button.getAttribute("aria-controls"));
      panel.hidden = !active;
    }
    if (focus) tab.focus({ preventScroll: true });
  }
  const chapters = one(".chapters");
  const stages = all("[role=tab]", chapters);
  let sequence;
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
  }

  const screen = one(".screen");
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
          "h2, .desk, article, .documents a, .start .command",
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
      // Match the chapter changes to the smallest point of each scrubbed tween.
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
