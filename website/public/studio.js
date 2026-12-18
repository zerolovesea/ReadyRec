(() => {
  "use strict";

  const app = document.querySelector(".rw-window");
  if (!app) return;
  const panels = [...app.querySelectorAll("[role=tabpanel]")];
  const cursor = app.querySelector(".rw-pointer");
  const task = app.querySelector(".rw-task");
  const motion = matchMedia("(prefers-reduced-motion: reduce)");
  const ns = "http://www.w3.org/2000/svg";
  function add(parent, tag, text) {
    const el = document.createElement(tag);
    el.textContent = text;
    parent.append(el);
    return el;
  }
  function svg(parent, tag, attrs) {
    const el = document.createElementNS(ns, tag);
    for (const [key, value] of Object.entries(attrs))
      el.setAttribute(key, value);
    parent.append(el);
    return el;
  }

  // All eight screens tell the same story, from reading history to the article feed.
  const { items, events, people, train } = window.ReadyRecScenarios.reading;
  const run = train(4, { epochs: 20 });
  const examples = people.flatMap((user) => run.recommend(user.id, "rank"));
  const percent = (x) => Math.round(x * 100) + "%";
  const versions = [
    ["热门召回", run.metrics.popular],
    ["内容召回", run.metrics.content],
    ["多路融合", run.metrics.hybrid],
    ["多路 LR", run.metrics.rank],
  ];
  const history = events.filter(
    (r) => r.userId === people[0].id && r.time !== events.at(-1).time,
  );
  const traces = app.querySelectorAll(".rw-trace");
  const low = Math.min(...run.loss),
    high = Math.max(...run.loss);
  for (const trace of traces) {
    const graph = svg(trace.querySelector("div"), "svg", {
      viewBox: "0 0 300 132",
      preserveAspectRatio: "none",
      "aria-hidden": true,
    });
    const points = run.loss.map((y, i) => [
      (i * 300) / (run.loss.length - 1),
      6 + ((high - y) * 120) / Math.max(0.0001, high - low),
    ]);
    svg(graph, "path", { d: "M" + points.join(" L"), pathLength: 1000 });
    trace.querySelector("strong").textContent = run.loss.at(-1).toFixed(4);
  }
  const barGraphs = app.querySelectorAll(".rw-bars");
  function bar(graph, label, value, fraction) {
    const row = add(graph, "div", label);
    add(row, "span", value);
    add(graph, "i", "").style.width = 100 * fraction + "%";
  }
  for (const [name, metric] of versions) {
    bar(barGraphs[0], name, percent(metric.hit), metric.hit);
    bar(barGraphs[1], name, metric.ndcg.toFixed(3), metric.ndcg);
  }
  for (const category of new Set(items.map((m) => m.category))) {
    const count = examples.filter((m) => m.category === category).length;
    bar(barGraphs[2], category, count + " 篇", count / examples.length);
  }
  function table(section, head, rows) {
    const grid = app.querySelector("#" + section + "-screen .rw-grid");
    for (const row of [head, ...rows]) {
      const line = add(grid, "div", "");
      for (const value of row) add(line, "span", value);
    }
  }
  const articleFor = (row) => items.find((m) => m.id === row.itemId);
  table(
    "data",
    ["读者编号", "文章编号", "标题", "进度", "栏目", "昵称"],
    history
      .slice(0, 3)
      .map((row) => [
        row.userId,
        row.itemId,
        articleFor(row).title,
        row.progress + "%",
        articleFor(row).category,
        people[0].name,
      ]),
  );
  table(
    "features",
    ["读者编号", "栏目", "进度", "深读标签", "栏目偏好", "文章热度"],
    history.slice(-3).map((row) => {
      const earlier = events.filter((r) => r.time < row.time && r.level >= 4);
      const category = articleFor(row).category;
      return [
        row.userId,
        category,
        row.progress + "%",
        Number(row.level >= 4),
        earlier.filter(
          (r) => r.userId === row.userId && articleFor(r).category === category,
        ).length,
        earlier.filter((r) => r.itemId === row.itemId).length,
      ];
    }),
  );
  table(
    "runs",
    ["模型", "命中率", "NDCG@3", "测试人数", "状态"],
    versions.map(([name, m]) => [
      name,
      percent(m.hit),
      m.ndcg.toFixed(3),
      run.testCount,
      "已完成",
    ]),
  );
  table(
    "deploy",
    ["排名", "文章编号", "文章标题", "栏目", "预测概率"],
    examples
      .slice(0, 3)
      .map((m, i) => [
        i + 1,
        m.id,
        m.title,
        m.category,
        m.reason.split(" ").at(-1),
      ]),
  );
  const summary = app.querySelectorAll(".rw-summary strong");
  const counts = [
    people.length,
    examples.length,
    0,
    Math.round(run.metrics.rank.hit * 100),
  ];
  const scenes = {
    sources: "数据源",
    data: "数据关联",
    features: "特征工程",
    models: "模型训练",
    runs: "实验对比",
    pipeline: "流程编排",
    deploy: "部署与推理",
    monitor: "监控报表",
  };
  // Normalize to layout coordinates even while the scroll timeline scales the frame.
  function anchor(el, parent = app, x = 0.5, y = 0.5) {
    const bounds = parent.getBoundingClientRect(),
      item = el.getBoundingClientRect();
    return {
      x:
        ((item.left - bounds.left + x * item.width) * parent.offsetWidth) /
        bounds.width,
      y:
        ((item.top - bounds.top + y * item.height) * parent.offsetHeight) /
        bounds.height,
    };
  }
  function wiring(page, scene) {
    const board = page.querySelector(".rw-board");
    if (!board) return [];
    const lines = board.querySelector(".rw-wiring");
    lines.replaceChildren();
    const horizontal = scene === "data" || scene === "features";
    const nodes = [...board.querySelectorAll(".rw-card,.rw-detail")];
    const pairs =
      scene === "data"
        ? [...board.querySelectorAll(".rw-entity:nth-of-type(3)>span")]
            .slice(0, 2)
            .map((dest, i) => [
              board.querySelectorAll(".rw-entity")[i].querySelector("span"),
              dest,
            ])
        : {
            features: [
              [0, 1],
              [1, 4],
              [0, 3],
              [3, 4],
              [0, 2],
              [2, 4],
            ],
            models: [
              [0, 1],
              [1, 2],
              [2, 3],
            ],
            pipeline: [
              [0, 1],
              [0, 2],
              [1, 3],
              [2, 3],
              [3, 4],
              [4, 5],
            ],
          }[scene].map(([a, b]) => [nodes[a], nodes[b]]);
    return pairs.map(([from, to], i) => {
      const a = anchor(from, board, horizontal ? 1 : 0.5, horizontal ? 0.5 : 1);
      const b = anchor(to, board, horizontal ? 0 : 0.5, horizontal ? 0.5 : 0);
      const midX = (a.x + b.x) / 2,
        midY = (a.y + b.y) / 2;
      const d =
        "M" +
        a.x +
        " " +
        a.y +
        " C" +
        (horizontal ? [midX, a.y, midX, b.y] : [a.x, midY, b.x, midY]).join(
          " ",
        ) +
        " " +
        b.x +
        " " +
        b.y;
      const hot = scene === "features" ? i >= 4 : i === pairs.length - 1;
      const group = svg(lines, "g", {});
      const path = svg(group, "path", {
        d,
        pathLength: 1000,
        class: hot ? "rw-live" : "",
      });
      for (const point of [a, b])
        svg(group, "circle", {
          cx: point.x,
          cy: point.y,
          r: Math.max(2, board.offsetWidth * 0.006),
          class: hot ? "rw-live" : "",
        });
      return { from, to, path };
    });
  }
  let activePage,
    context,
    visible = false;
  function render() {
    context?.revert();
    context = null;
    const page = panels.find((p) => !p.hidden);
    if (!page) return;
    activePage = page;
    const scene = page.id.split("-")[0];
    const find = (selector) => page.querySelector(selector);
    const all = (selector) => [...page.querySelectorAll(selector)];
    app.querySelector(".rw-title").textContent = scenes[scene];
    for (const link of app.querySelectorAll("[data-pages]"))
      link.classList.toggle(
        "rw-current",
        link.dataset.pages.split(" ").includes(scene),
      );
    const edges = wiring(page, scene);
    const taskText = task.querySelector("span");
    taskText.textContent = "后台任务";
    task.classList.remove("rw-busy");
    for (const trace of traces)
      trace.querySelector("strong").textContent = run.loss.at(-1).toFixed(4);
    counts.forEach((v, i) => {
      summary[i].textContent = v + (i === 3 ? "%" : "");
    });
    const releaseButton = find(".rw-receipt .rw-dark");
    if (releaseButton) releaseButton.textContent = "交付完成";
    if (!window.gsap || motion.matches || !visible || document.hidden) return;

    context = window.gsap.context(() => {
      // Enter the page once. Only the actions inside it repeat.
      window.gsap.from(page, { opacity: 0.48, y: 4, duration: 0.25 });
      const tl = window.gsap.timeline({
        defaults: { ease: "power2.out" },
        repeat: -1,
        repeatDelay: 1.8,
      });
      const flash = cursor.querySelector("i");
      function point(el, time, x = 0.48, y = 0.52) {
        const pos = anchor(el, app, x, y);
        tl.to(
          cursor,
          {
            x: pos.x - 3,
            y: pos.y - 3,
            opacity: 1,
            duration: 0.31,
            ease: "power2.inOut",
          },
          time - 0.31,
        )
          .fromTo(
            flash,
            { scale: 0.22, opacity: 0.7 },
            { scale: 1.75, opacity: 0, duration: 0.37, immediateRender: false },
            time,
          )
          .to(
            cursor,
            {
              scale: 0.78,
              yoyo: true,
              repeat: 1,
              duration: 0.12,
              transformOrigin: "10% 10%",
            },
            time,
          );
      }
      function appear(target, time, stagger = 0.05) {
        tl.from(target, { opacity: 0, y: 6, duration: 0.35, stagger }, time);
      }
      function draw(path, time, duration = 0.45) {
        // Use a full range so CSS pixel rounding never turns a line reveal into an on/off switch.
        tl.fromTo(
          path,
          { strokeDasharray: 1000, strokeDashoffset: 1000 },
          {
            strokeDashoffset: 0,
            duration,
            ease: "power1.inOut",
          },
          time,
        );
      }
      function select(el, time) {
        tl.from(el, { backgroundColor: "var(--paper)", duration: 0.3 }, time);
      }
      tl.set(
        cursor,
        {
          x: app.offsetWidth * 0.65,
          y: app.offsetHeight * 0.43,
          scale: 1,
          opacity: 0,
        },
        0,
      );
      switch (scene) {
        case "sources": {
          const rows = all(".rw-source");
          const picked = all(".rw-picked>div");
          [1, 0, 2].forEach((index, i) => {
            const row = rows[index],
              at = 0.44 + i * 0.55;
            point(row.querySelector("i"), at);
            select(row, at);
            appear(row.querySelector("i"), at);
            appear(picked[i], at + 0.04);
          });
          appear(find(".rw-fields"), 0.44);
          if (find(".rw-picked").offsetWidth)
            point(find(".rw-picked .rw-dark"), 2.17);
          break;
        }
        case "data":
          edges.forEach(({ from, to, path }, i) => {
            const at = 0.45 + 0.98 * i;
            point(from, at, 1);
            point(to, at + 0.46, 0);
            select(from, at);
            select(to, at + 0.4);
            draw(path, at + 0.1);
          });
          appear(all(".rw-grid>div"), 1.94);
          break;
        case "features": {
          const card = find(".rw-card.rw-hot");
          edges.forEach(({ path }, i) => draw(path, i * 0.17, 0.55));
          point(card, 0.89);
          select(card, 0.89);
          appear(all(".rw-form>span"), 1);
          appear(all(".rw-grid>div"), 1.35);
          point(find(".rw-dark"), 1.96);
          break;
        }
        case "models": {
          tl.eventCallback("onRepeat", () => {
            task.classList.remove("rw-busy");
            taskText.textContent = "后台任务";
          });
          point(find(".rw-detail .rw-hot"), 0.61);
          select(find(".rw-detail .rw-hot"), 0.61);
          appear(all(".rw-detail>div"), 0.11);
          appear(all(".rw-score circle"), 0.21, 0.065);
          all(".rw-score path").forEach((path, i) =>
            draw(path, 0.3 + i * 0.09, 0.47),
          );
          edges.forEach(({ path }, i) => draw(path, i * 0.43));
          point(find(".rw-dark"), 1.53);
          tl.call(
            () => {
              task.classList.add("rw-busy");
              taskText.textContent = "多路 LR · 训练中";
            },
            [],
            1.53,
          )
            .fromTo(
              task,
              { "--rw-progress": "0%" },
              { "--rw-progress": "100%", duration: 1.4 },
              1.53,
            )
            .call(() => {
              taskText.textContent = "多路 LR · 已完成";
            });

          break;
        }
        case "pipeline":
          edges.forEach(({ to, path }, i) => {
            const at = 0.42 + i * 0.38;
            draw(path, at - 0.16, 0.36);
            if (i !== 3) {
              point(to, at);
              appear(to, at);
            }
          });
          break;
        case "deploy": {
          const resetRelease = () => {
            releaseButton.textContent = "发布结果";
          };
          resetRelease();
          tl.eventCallback("onRepeat", resetRelease);
          point(find(".rw-form .rw-hot"), 0.5);
          select(find(".rw-form .rw-hot"), 0.5);
          appear(all(".rw-review>div"), 0.57, 0.14);
          point(releaseButton, 1.65);
          tl.call(
            () => {
              releaseButton.textContent = "交付文件";
            },
            [],
            1.8,
          );
          point(releaseButton, 2.38);
          tl.call(
            () => {
              releaseButton.textContent = "交付完成";
            },
            [],
            2.52,
          );
          appear(find(".rw-receipt div"), 2.5);
          appear(all(".rw-grid>div"), 1.8);
          break;
        }
        case "runs":
        case "monitor": {
          const choose =
            scene === "runs" ? find(".rw-trace b") : find(".rw-tool");
          point(choose, 0.42);
          const loss = find(".rw-trace strong");
          draw(find(".rw-trace path"), 0.48, 1.82);
          tl.from(
            all(".rw-bars i"),
            { scaleX: 0, stagger: 0.071, duration: 0.74 },
            0.54,
          );
          const resetReport = () => {
            loss.textContent = run.loss[0].toFixed(4);
            if (scene === "monitor")
              summary.forEach((el, i) => {
                el.textContent = i === 3 ? "0%" : "0";
              });
          };
          resetReport();
          tl.eventCallback("onRepeat", resetReport);
          const progress = { step: 0 };
          tl.to(
            progress,
            {
              step: run.loss.length - 1,
              duration: 1.82,
              ease: "power1.inOut",
              onUpdate: () => {
                loss.textContent =
                  run.loss[Math.round(progress.step)].toFixed(4);
              },
            },
            0.48,
          );
          if (scene === "runs") appear(all(".rw-grid>div"), 0.74, 0.15);
          else
            counts.forEach((value, i) => {
              const state = { value: 0 };
              tl.to(
                state,
                {
                  value,
                  duration: 0.95,
                  onUpdate: () => {
                    summary[i].textContent =
                      Math.round(state.value) + (i === 3 ? "%" : "");
                  },
                },
                0.45,
              );
            });
          break;
        }
      }
      tl.to(cursor, { opacity: 0, duration: 0.28 }, ">-.1");
    }, app);
  }
  function sync() {
    if (panels.find((p) => !p.hidden) !== activePage) render();
  }
  const tabs = new MutationObserver(sync);
  for (const page of panels)
    tabs.observe(page, { attributes: true, attributeFilter: ["hidden"] });
  motion.addEventListener("change", render);
  document.addEventListener("visibilitychange", render);
  // The resize observer also provides a first paint without loading a screenshot.
  if ("ResizeObserver" in window) new ResizeObserver(render).observe(app);
  else window.addEventListener("resize", render);
  if ("IntersectionObserver" in window) {
    new IntersectionObserver(
      ([entry]) => {
        const next = entry.intersectionRatio >= 0.42;
        if (visible === next) return;
        visible = next;
        render();
      },
      { threshold: 0.42 },
    ).observe(app);
  } else visible = true;
  render();
})();
