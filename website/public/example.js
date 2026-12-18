(() => {
  "use strict";
  const { viewers, movies, ratings, train } = window.ReadyRecFilms;
  const resources = window.ReadyRecResources;
  const area = document.getElementById("case");
  const one = (selector) => area.querySelector(selector);
  const all = (selector) => [...area.querySelectorAll(selector)];
  const panels = all(".case-panel");
  const steps = all(".case-steps button");
  const names = {
    popular: "热门召回",
    content: "内容召回",
    hybrid: "双路融合",
    rank: "双路融合 + LR",
  };
  const sources = {
    file: [
      ["csv", "ratings.csv"],
      ["csv", "users.csv"],
      ["excel", "movies.xlsx"],
    ],
    mixed: [
      ["mysql", "MySQL · ratings"],
      ["postgres", "PostgreSQL · users"],
      ["excel", "movies.xlsx"],
    ],
    hive: [
      ["hive", "Hive · ratings"],
      ["hive", "Hive · users"],
      ["hive", "Hive · movies"],
    ],
  };
  const form = {
    source: "file",
    days: "7",
    stars: "4",
    branch: "hybrid",
    rank: "yes",
    rounds: "20",
    channel: "file",
    result: "list",
  };
  let step = 0,
    version = 0,
    experiment,
    approved,
    delivery,
    person = 0;
  const percent = (value) => Math.round(value * 100) + "%";
  const rows = () => ratings.slice(-Number(form.days) * viewers.length);
  const model = () =>
    form.branch === "hybrid" && form.rank === "yes" ? "rank" : form.branch;
  const el = (tag, text) => {
    const item = document.createElement(tag);
    item.textContent = text;
    return item;
  };
  function cover(movie) {
    const ns = "http://www.w3.org/2000/svg";
    const poster = document.createElementNS(ns, "svg");
    poster.setAttribute("viewBox", "0 0 180 120");
    poster.setAttribute("aria-hidden", "true");
    const art = document.createElementNS(ns, "use");
    art.setAttribute("href", "#cover-" + movie.cover);
    poster.append(art);
    return poster;
  }
  function choices(key) {
    const buttons = all("[data-" + key + "]");
    for (const button of buttons)
      button.setAttribute(
        "aria-pressed",
        String(form[key] === button.dataset[key]),
      );
    return buttons;
  }
  function sourceTables() {
    const counts = [rows().length, viewers.length, movies.length];
    all(".case-tables > div").forEach((row, i) => {
      const [icon, name] = sources[form.source][i];
      row.querySelector("use").setAttribute("href", "#rrs-mark-" + icon);
      row.querySelector("code").textContent = name;
      row.querySelector("b").textContent = counts[i] + " 行";
    });
  }
  function featureStats() {
    const input = rows();
    const trainRows = input.filter((r) => r.time < input.at(-1).time);
    const positives = trainRows.filter(
      (r) => r.rating >= Number(form.stars),
    ).length;
    one("#case-history").textContent =
      "已关联 " +
      input.length +
      " 条评分 · 训练 " +
      trainRows.length +
      " 条 · 留出最后一天测试";
    one("#case-films").replaceChildren(
      ...[1, 2, 3, 4, 5].map((stars) => {
        const count = trainRows.filter((r) => r.rating === stars).length;
        const part = el("div", "");
        part.classList.toggle("case-match", stars >= Number(form.stars));
        const bar = el("i", "");
        bar.style.height = Math.max(2, (count / trainRows.length) * 205) + "px";
        part.append(el("b", count), bar, el("small", stars + " 星"));
        return part;
      }),
    );
    one("#case-labels").textContent =
      positives + " 条喜欢记录 · 特征为类型偏好、影片热度";
  }
  function flow() {
    const mode = model();
    const dual = form.branch === "hybrid";
    const ranked = mode === "rank";
    one("#case-sort").hidden = !dual;
    one("#case-epochs").hidden = !ranked;
    const labels = {
      popular: "按喜欢人数排序。",
      content: "优先推荐观众喜欢的类型。",
      hybrid: "两路候选合并去重，按综合名次选出前 3 部。",
      rank: "按预测喜欢概率，从 10 部候选中选出前 3 部。",
    };
    one("#case-strategy").textContent = labels[mode];
    const positions = dual
      ? [
          [13, 24],
          [13, 76],
          [ranked ? 39 : 50, 50],
          ranked ? [65, 50] : null,
          [89, 50],
        ]
      : [
          mode === "popular" ? [26, 50] : null,
          mode === "content" ? [26, 50] : null,
          null,
          null,
          [74, 50],
        ];
    one("#case-path").setAttribute(
      "aria-label",
      names[mode] + "，每人推荐三部",
    );
    all("#case-path span").forEach((node, i) => {
      const point = positions[i];
      node.hidden = !point;
      if (!point) return;
      node.style.left = point[0] + "%";
      node.style.top = point[1] + "%";
    });
    const svg = one("#case-path svg");
    svg.replaceChildren();
    const edges = dual
      ? [
          [0, 2],
          [1, 2],
          ...(ranked
            ? [
                [2, 3],
                [3, 4],
              ]
            : [[2, 4]]),
        ]
      : [[mode === "popular" ? 0 : 1, 4]];
    for (const [from, to] of edges) {
      const [x, y] = positions[from],
        [u, v] = positions[to],
        mid = (x + u) / 2;
      const line = document.createElementNS(svg.namespaceURI, "path");
      line.setAttribute(
        "d",
        "M" +
          x +
          " " +
          y +
          " C" +
          mid +
          " " +
          y +
          " " +
          mid +
          " " +
          v +
          " " +
          u +
          " " +
          v,
      );
      line.setAttribute("pathLength", "100");
      svg.append(line, line.cloneNode());
    }
  }

  function preflight() {
    const source = one('[data-source][aria-pressed="true"]').textContent.trim();
    one("#case-plan").textContent = source + " · " + names[model()];
    const conflict =
      resources.read().kind === "cluster" && form.source !== "hive";
    one("#case-reconcile").hidden = !conflict;
    one("#case-train").disabled = conflict;
    return !conflict;
  }
  function plot(loss) {
    const low = Math.min(...loss),
      high = Math.max(...loss);
    const line = loss
      .map(
        (value, i) =>
          (i === 0 ? "M" : "L") +
          ((i * 500) / (loss.length - 1)).toFixed(2) +
          " " +
          (6 + ((high - value) * 57) / Math.max(0.0001, high - low)).toFixed(2),
      )
      .join(" ");
    one("#case-curve").setAttribute("d", line);
    one("#case-fill").setAttribute("d", line + " L500 70 H0 Z");
    const report =
      loss.length +
      " 轮 · " +
      loss[0].toFixed(4) +
      " → " +
      loss.at(-1).toFixed(4);
    one(".case-loss b").textContent = report;
    one(".case-loss svg").setAttribute("aria-label", "训练损失 " + report);
  }
  function training() {
    if (!preflight()) return;
    const hardware = resources.read();
    const run = train(form.stars, {
      epochs: form.rounds,
      shards: hardware.shards,
      ratings: rows(),
    });
    experiment = { id: ++version, run, model: model(), hardware };
    approved = false;
    delivery = null;
    const cpu = hardware.host === "remote" ? "远程 CPU" : "本机 CPU";
    const resource =
      hardware.kind === "cluster"
        ? hardware.label +
          " · " +
          hardware.executors * hardware.memoryGiB +
          " GiB"
        : cpu;
    one("#case-version").textContent = "v" + version + " · " + names[model()];
    one("#case-execution").textContent =
      resource +
      " · " +
      hardware.shards +
      " 分片 · " +
      run.trainCount +
      " 条训练 / " +
      run.testCount +
      " 条测试";
    one(".case-loss").hidden = model() !== "rank";
    if (model() === "rank") plot(run.loss);
    const show = Object.keys(names).slice(
      0,
      form.branch === "hybrid" ? (model() === "rank" ? 4 : 3) : 2,
    );
    one("#case-scores").replaceChildren(
      ...show.map((key) => {
        const box = el("button", "");
        box.type = "button";
        box.setAttribute("aria-pressed", String(key === model()));
        box.addEventListener("click", () => {
          if (experiment.model === key) return;
          experiment.model = key;
          approved = false;
          delivery = null;
          progress();
          all("#case-scores button").forEach((row) =>
            row.setAttribute("aria-pressed", String(row === box)),
          );
          one("#case-version").textContent =
            "v" + experiment.id + " · " + names[key];
        });
        const metric = run.metrics[key];
        box.append(
          el("span", names[key]),
          el("span", percent(metric.hit)),
          el("span", metric.ndcg.toFixed(3)),
        );
        return box;
      }),
    );
    go(4);
  }
  function release() {
    const { id, model: chosen, hardware } = experiment;
    const cluster = hardware.kind === "cluster";
    one("#case-package").textContent = names[chosen] + " · v" + id;
    one("#case-package-data").textContent =
      (hardware.host === "remote" ? "远程 CPU" : hardware.label) +
      " · " +
      form.stars +
      " 星及以上";
    one("#case-channel").hidden = cluster;
    one("#case-target").textContent = cluster
      ? "本页生成批量结果，不写入外部表。"
      : form.channel === "query"
        ? "按观众查询预计算片单，仅当前网页有效。"
        : "导出全部推荐明细，每部电影一行。";
    one("#case-publish span").textContent = cluster
      ? "批量推理"
      : form.channel === "query"
        ? "发布并查询"
        : "发布并生成片单";
  }
  function publish() {
    if (!approved) return;
    const { id, run, model: chosen, hardware } = experiment;
    const catalog = viewers.map((user) => run.recommend(user.id, chosen));
    const cluster = hardware.kind === "cluster";
    delivery = {
      catalog,
      queries: 0,
      query: !cluster && form.channel === "query",
    };
    const lines = catalog.flatMap((list, i) =>
      list.map((movie, j) => [
        viewers[i].id,
        form.stars,
        chosen,
        j + 1,
        movie.id,
        movie.title,
        movie.genre,
        movie.reason,
      ]),
    );
    const csv = [
      "user_id,min_stars,model,rank,movie_id,title,genre,reason",
      ...lines.map((row) =>
        row.map((x) => '"' + String(x).replaceAll('"', '""') + '"').join(","),
      ),
    ];
    const file = one("#case-export");
    file.download = "readyrec-movies-v" + id + ".csv";
    file.href =
      "data:text/csv;charset=utf-8," +
      encodeURIComponent("\ufeff" + csv.join("\r\n") + "\r\n");
    const empty = catalog.filter((list) => !list.length).length;
    one("#case-outcome").textContent =
      "v" +
      id +
      " · " +
      (cluster ? "批推完成" : delivery.query ? "页内查询已启用" : "已发布");
    const kpis = [
      ["覆盖观众", viewers.length - empty + " 人"],
      ["推荐明细", lines.length + " 行"],
      ["覆盖率", percent(1 - empty / viewers.length)],
    ];
    one("#case-kpis").replaceChildren(
      ...kpis.map(([key, value]) => {
        const item = el("div", key);
        item.append(el("b", value));
        return item;
      }),
    );
    const metric = run.metrics[chosen];
    const allFilms = catalog.flat();
    const numbers = [
      percent(metric.hit),
      metric.ndcg.toFixed(3),
      empty + " 人",
      new Set(allFilms.map((m) => m.id)).size + " / " + movies.length,
    ];
    all("#case-report .case-field b").forEach((node, i) => {
      node.textContent = numbers[i];
    });
    one("#case-genres").replaceChildren(
      ...Array.from(new Set(movies.map((m) => m.genre)), (genre) => {
        const count = allFilms.filter((m) => m.genre === genre).length;
        const item = el("span", genre + " " + count);
        item.style.setProperty("--freq", percent(count / allFilms.length));
        return item;
      }),
    );
    person = 0;
    form.result = "list";
    choices("result");
    go(6);
  }
  function showViewer() {
    const user = viewers[person];
    one("#case-audience strong").textContent = user.name + " · " + user.id;
    one("#case-audience small").textContent = delivery.query
      ? "页内查询 " + ++delivery.queries + " 次"
      : person + 1 + " / " + viewers.length;
    one("#case-list").replaceChildren(
      ...delivery.catalog[person].map((movie, i) => {
        const item = el("li", "");
        const details = el("div", movie.title);
        details.append(el("small", movie.genre + " · " + movie.reason));
        item.append(
          el("span", String(i + 1).padStart(2, "0")),
          cover(movie),
          details,
        );
        return item;
      }),
    );
  }
  function results() {
    const list = form.result === "list";
    one("#case-catalog").hidden = !list;
    one("#case-report").hidden = list;
    if (list) showViewer();
  }
  function progress() {
    steps.forEach((button, i) => {
      button.disabled =
        i === 4
          ? !experiment
          : i === 5
            ? !approved
            : i === 6
              ? !delivery
              : false;
      button.classList.toggle("case-done", i < step);
      if (i === step) button.setAttribute("aria-current", "step");
      else button.removeAttribute("aria-current");
    });
  }
  function invalidate() {
    experiment = null;
    approved = false;
    delivery = null;
    one("#case-export").removeAttribute("href");
    progress();
  }
  function go(index) {
    step = index;
    panels.forEach((panel, i) => {
      panel.hidden = i !== index;
    });
    [sourceTables, featureStats, flow, preflight, null, release, results][
      index
    ]?.();
    progress();
    panels[index].querySelector("h3").focus({ preventScroll: true });
    window.ScrollTrigger?.refresh();
    const box = one(".desk").getBoundingClientRect();
    const header = document.querySelector(".mast").offsetHeight;
    if (box.top < header || box.bottom > innerHeight)
      one(".desk").scrollIntoView({
        block: box.height > innerHeight - header ? "start" : "center",
      });
  }
  for (const key of Object.keys(form)) {
    for (const button of choices(key))
      button.addEventListener("click", () => {
        const value = button.dataset[key];
        if (form[key] === value) return;
        form[key] = value;
        choices(key);
        if (key === "result") {
          results();
          return;
        }
        if (key === "channel") {
          delivery = null;
          progress();
          release();
          return;
        }
        invalidate();
        if (key === "source") {
          resources.setKind(value === "hive" ? "cluster" : "single");
        }
        if (key === "source" || key === "days") sourceTables();
        if (key === "stars") featureStats();
        if (["branch", "rank", "rounds"].includes(key)) flow();
      });
  }
  one("#compute").addEventListener("resourcechange", () => {
    invalidate();
    preflight();
  });
  one("#case-reconcile button").addEventListener("click", () => {
    form.source = "hive";
    choices("source");
    sourceTables();
    invalidate();
    preflight();
  });
  one("#case-train").addEventListener("click", training);
  one("#case-approve").addEventListener("click", () => {
    approved = true;
    go(5);
  });
  one("#case-publish").addEventListener("click", publish);
  all("#case-audience button").forEach((button, i) =>
    button.addEventListener("click", () => {
      person = (person + (i === 0 ? -1 : 1) + viewers.length) % viewers.length;
      showViewer();
    }),
  );
  steps.forEach((button, i) => button.addEventListener("click", () => go(i)));
  all("[data-go]").forEach((button) =>
    button.addEventListener("click", () => go(Number(button.dataset.go))),
  );
  sourceTables();
  // Previous links to the standalone resource section now focus the same project.
  function resourceLink() {
    if (location.hash === "#compute") {
      go(3);
      area.scrollIntoView({ block: "start" });
    }
  }
  window.addEventListener("hashchange", resourceLink);
  resourceLink();
})();
