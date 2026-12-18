(() => {
  "use strict";
  const { viewers, movies, ratings, train } = window.ReadyRecFilms;
  const area = document.getElementById("case");
  const one = (selector) => area.querySelector(selector);
  const all = (selector) => [...area.querySelectorAll(selector)];
  const panels = all(".case-panel");
  const steps = all(".case-steps button");
  const models = all("[data-model]");
  const choices = viewers.slice(0, 3);
  const catalog = new Map(movies.map((movie) => [movie.id, movie]));
  const press = (button, on) => button.setAttribute("aria-pressed", String(on));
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
  function historyFor(user) {
    return ratings
      .filter((row) => row.userId === user.id)
      .sort((a, b) => a.time - b.time)
      .map((row) => ({ ...row, ...catalog.get(row.movieId) }));
  }

  let viewer = choices[0],
    threshold = 4,
    algorithm = "content",
    run;
  function changeViewer(user) {
    viewer = user;
    for (const button of all("[data-viewer]"))
      press(button, button.dataset.viewer === user.id);
    one("#case-join").firstChild.textContent = "关联" + user.name + "的评分 ";
  }
  for (const user of choices) {
    const favorite = historyFor(user).find((r) => r.rating === 5);
    for (const target of [one(".case-viewers"), one("#case-audience")]) {
      const button = el("button", user.name);
      button.type = "button";
      button.dataset.viewer = user.id;
      if (target === one(".case-viewers")) {
        button.prepend(cover(favorite));
        button.append(el("small", "喜欢《" + favorite.title + "》"));
      }
      button.addEventListener("click", () => {
        changeViewer(user);
        if (target === one("#case-audience")) showResults();
      });
      target.append(button);
    }
  }
  one("#case-users").textContent = viewers.length + " 位观众";
  one("#case-ratings").textContent = ratings.length + " 条评分";
  one("#case-movies").textContent = movies.length + " 部电影";
  changeViewer(viewer);

  function showFeatures() {
    const history = historyFor(viewer);
    // Everyone's latest rating in this dataset is five stars and held out.
    const trainRows = history.slice(0, -1);
    const positives = trainRows.filter((x) => x.rating >= threshold).length;
    one("#case-history").textContent =
      viewer.name +
      "的 " +
      history.length +
      " 条评分已关联。留出最后一条检验模型，用前 " +
      trainRows.length +
      " 条学习偏好。";
    all("[data-stars]").forEach((b) =>
      press(b, Number(b.dataset.stars) === threshold),
    );
    one("#case-films").replaceChildren(
      ...trainRows.map((row) => {
        const part = el("div", "");
        part.classList.toggle("case-match", row.rating >= threshold);
        const bar = el("i", "");
        bar.style.setProperty("--stars", row.rating);
        part.append(el("b", row.rating + " 星"), bar, el("small", row.genre));
        part.title = row.title;
        return part;
      }),
    );
    one("#case-labels").textContent =
      viewer.name +
      "喜欢其中 " +
      positives +
      " 部。这条规则会用于全部 " +
      viewers.length +
      " 位观众。";
  }
  all("[data-stars]").forEach((button) =>
    button.addEventListener("click", () => {
      threshold = Number(button.dataset.stars);
      run = undefined;
      showFeatures();
    }),
  );

  function selectModel(model) {
    algorithm = model;
    for (const button of models) press(button, button.dataset.model === model);
    one("#case-infer span").textContent = "为" + viewer.name + "生成片单";
  }
  models.forEach((b) =>
    b.addEventListener("click", () => selectModel(b.dataset.model)),
  );
  function showMetrics() {
    run = train(threshold);
    one("#case-test").textContent =
      "用 " +
      run.trainCount +
      " 条评分训练，" +
      run.positiveCount +
      " 条算喜欢。看看模型能否为 " +
      run.testCount +
      " 位观众找回各自留出的电影。";
    for (const button of models) {
      const metric = run.metrics[button.dataset.model];
      button.querySelector("b").textContent =
        "命中率 " + (metric.hit * 100).toFixed(0) + "%";
      button.querySelector("i").style.setProperty("--value", metric.hit);
      button.querySelector("small").textContent =
        "NDCG@3   " + metric.ndcg.toFixed(3);
    }
    selectModel(algorithm);
  }
  function showResults() {
    const films = run.recommend(viewer.id, algorithm);
    one("#case-results h3").textContent =
      viewer.name +
      "的片单 · " +
      (algorithm === "content" ? "内容召回" : "热门召回");
    one("#case-list").replaceChildren(
      ...films.map((movie, i) => {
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
    const file = one("#case-export");
    const rows = films.map((movie, i) => [
      viewer.id,
      threshold,
      algorithm,
      i + 1,
      movie.id,
      movie.title,
      movie.genre,
      movie.reason,
    ]);
    const csv = [
      "user_id,min_stars,model,rank,movie_id,title,genre,reason",
      ...rows.map((row) =>
        row.map((x) => '"' + String(x).replaceAll('"', '""') + '"').join(","),
      ),
    ];
    file.download =
      "readyrec-" + viewer.id + "-" + algorithm + "-" + threshold + ".csv";
    file.href =
      "data:text/csv;charset=utf-8," +
      encodeURIComponent("\ufeff" + csv.join("\r\n") + "\r\n");
  }

  function go(index) {
    if (index === 1) showFeatures();
    if (index === 2) showMetrics();
    if (index === 3) showResults();
    panels.forEach((panel, i) => {
      panel.hidden = i !== index;
    });
    steps.forEach((step, i) => {
      step.disabled = i > index;
      if (i === index) step.setAttribute("aria-current", "step");
      else step.removeAttribute("aria-current");
    });
    const panel = panels[index];
    panel.querySelector("h3").focus({ preventScroll: true });
    window.ScrollTrigger?.refresh();
    const bounds = panel.getBoundingClientRect();
    if (
      bounds.bottom > innerHeight ||
      bounds.top < document.querySelector(".mast").offsetHeight
    ) {
      panel.scrollIntoView({ block: "center" });
    }
  }
  steps.forEach((button, i) => button.addEventListener("click", () => go(i)));
  all("[data-back]").forEach((button) =>
    button.addEventListener("click", () => go(Number(button.dataset.back))),
  );
  one("#case-join").addEventListener("click", () => go(1));
  one("#case-train").addEventListener("click", () => go(2));
  one("#case-infer").addEventListener("click", () => go(3));
})();
