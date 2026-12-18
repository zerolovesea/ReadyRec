(() => {
  "use strict";

  const { movies, ratings, viewers, train } = globalThis.ReadyRecFilms;
  const movie = new Map(movies.map((m) => [m.id, m]));
  const names = new Map(viewers.map((v) => [v.id, v.name]));
  const genres = [...new Set(movies.map((m) => m.genre))];
  const like = (row) => Number(row.rating >= 4);
  const sum = (xs) => xs.reduce((total, x) => total + x, 0);
  const mean = (xs) => sum(xs) / xs.length;
  const percent = (x) => Math.round(100 * x) + "%";
  const variance = (xs) => {
    const center = mean(xs);
    return mean(xs.map((x) => (x - center) ** 2));
  };

  function objective(input, method, param, choices, compute) {
    return {
      input,
      method,
      param,
      choices,
      run(index) {
        if (!Number.isInteger(index) || index < 0 || index >= choices.length)
          throw new RangeError("请选择有效参数");
        return compute(index);
      },
    };
  }

  // The same fitted models, held-out evening and watch exclusions as the film exercise.
  function shortlist(model, epochs) {
    const result = train(4, { epochs });
    const picks = result.recommend(viewers[0].id, model);
    const { hit, ndcg } = result.metrics[model];
    const label = {
      popular: "喜欢人数",
      content: "同类喜欢",
      hybrid: "融合分",
      rank: "喜欢概率",
    };
    const scale =
      model === "rank" ? 1 : Math.max(...picks.map((m) => m.value), 1e-9);
    return {
      metrics: [
        ["命中率@3", percent(hit)],
        model === "rank"
          ? ["训练损失", result.loss.at(-1).toFixed(3)]
          : ["NDCG@3", ndcg.toFixed(3)],
      ],
      columns: ["片名", "类型", label[model]],
      rows: picks.map(({ title, genre, value }) => {
        const display =
          model === "rank"
            ? (100 * value).toFixed(1) + "%"
            : model === "hybrid"
              ? value.toFixed(4)
              : value + (model === "popular" ? " 人" : " 部");
        return [title, genre, display, value / scale];
      }),
    };
  }

  // Evening seven is positive-only. Fit on evenings 1–5 and score evening 6.
  // No feature can see another viewer's simultaneous event or its own target.
  function forecast(classify, index) {
    const cutoff = [...new Set(ratings.map((r) => r.time))].sort(
      (a, b) => a - b,
    )[5];
    const data = ratings
      .filter((r) => r.time <= cutoff)
      .map((row) => {
        const past = ratings.filter((r) => r.time < row.time);
        const history = past.filter((r) => r.userId === row.userId);
        const genre = movie.get(row.movieId).genre;
        const matches = history.filter(
          (r) => movie.get(r.movieId).genre === genre,
        );
        const film = past.filter((r) => r.movieId === row.movieId);
        const user = [sum(matches.map(like)), sum(history.map(like))];
        const item = [sum(film.map(like)), film.length];
        const x =
          classify || index === 2
            ? user.concat(item)
            : index === 0
              ? user
              : item;
        return { row, x, target: classify ? like(row) : row.rating };
      });
    const fitting = data.filter((e) => e.row.time < cutoff);
    const test = data.filter((e) => e.row.time === cutoff);
    for (let j = 0; j < data[0].x.length; j++) {
      const values = fitting.map((e) => e.x[j]);
      const center = mean(values),
        scale = Math.sqrt(variance(values)) || 1;
      for (const sample of data) sample.x[j] = (sample.x[j] - center) / scale;
    }
    for (const sample of data) sample.x.unshift(1);
    const weights = data[0].x.map(() => 0);
    function predict(x) {
      const z = x.reduce((v, feature, j) => v + weights[j] * feature, 0);
      return classify ? 1 / (1 + Math.exp(-z)) : z;
    }
    // Full-batch gradients of log loss or half squared error, with an intercept.
    for (let step = 0; step < 160; step++) {
      const gradients = weights.map(() => 0);
      for (const { x, target } of fitting) {
        const error = predict(x) - target;
        for (let j = 0; j < x.length; j++) gradients[j] += x[j] * error;
      }
      weights.forEach((_, j) => {
        weights[j] -= (0.2 * gradients[j]) / fitting.length;
      });
    }
    const scored = test.map(({ row, target, x }) => ({
      name: names.get(row.userId),
      target,
      score: predict(x),
    }));
    if (classify) {
      const threshold = [0.4, 0.6, 0.8][index];
      const positive = (r) => r.score >= threshold;
      const correct = scored.filter((r) => Number(positive(r)) === r.target);
      const ordered = [...scored].sort((a, b) => b.score - a.score);
      return {
        metrics: [
          ["准确率", percent(correct.length / scored.length)],
          ["预测喜欢", scored.filter(positive).length + " 人"],
        ],
        columns: ["观众", "预测", "喜欢概率"],
        // Keep the two borderline viewers visible as the user moves the cutoff.
        rows: [0, 9, 10, ordered.length - 1].map((i) => {
          const r = ordered[i];
          return [
            r.name,
            positive(r) ? "喜欢" : "未达标",
            percent(r.score),
            r.score,
          ];
        }),
      };
    }
    const errors = scored.map((r) => r.score - r.target);
    return {
      metrics: [
        ["MAE", mean(errors.map(Math.abs)).toFixed(3)],
        ["RMSE", Math.sqrt(mean(errors.map((e) => e * e))).toFixed(3)],
      ],
      columns: ["观众", "实际评分", "预测评分"],
      rows: scored
        .slice(0, 4)
        .map(({ name, target, score }) => [
          name,
          target + " 星",
          score.toFixed(2),
          Math.max(0, Math.min(1, score / 5)),
        ]),
    };
  }

  // Unsupervised profiles summarize the complete seven evenings.
  const profiles = viewers.map(({ id, name }) => {
    const seen = ratings.filter((r) => r.userId === id);
    const byGenre = genres.map((g) =>
      seen.filter((r) => movie.get(r.movieId).genre === g),
    );
    return {
      name,
      taste: byGenre.map((rows) => sum(rows.map((r) => r.rating - 3))),
      features: [
        mean(seen.map((r) => r.rating / 5)),
        mean(seen.map(like)),
        mean(seen.map((r) => Number(r.rating === 5))),
        byGenre.filter((items) => items.length).length / genres.length,
      ],
    };
  });

  function cluster(index) {
    const k = 2 + index;
    const points = profiles.map((p) => p.taste);
    const distance = (x, y) => Math.hypot(...x.map((v, j) => v - y[j]));
    // Farthest-first seeding followed by Lloyd assignment/centroid updates.
    let centers = [points[0]];
    const distances = (p) => centers.map((c) => distance(p, c));
    while (centers.length < k) {
      const gaps = points.map((p) => Math.min(...distances(p)));
      centers.push(points[gaps.indexOf(Math.max(...gaps))]);
    }
    let labels = [];
    for (let step = 0; step < 50; step++) {
      const next = points.map((p) => {
        const ds = distances(p);
        return ds.indexOf(Math.min(...ds));
      });
      if (next.every((label, i) => label === labels[i])) break;
      labels = next;
      centers = centers.map((center, i) => {
        const members = points.filter((_, j) => labels[j] === i);
        return members.length
          ? center.map((_, j) => mean(members.map((x) => x[j])))
          : center;
      });
    }
    const gaps = points.map((p, i) => distance(p, centers[labels[i]]));
    const scale = Math.max(...gaps) || 1;
    return {
      metrics: [
        ["观众分组", new Set(labels).size + " 组"],
        ["平均距离", mean(gaps).toFixed(2)],
      ],
      columns: ["观众", "所属簇", "中心距离"],
      rows: profiles
        .slice(0, 4)
        .map(({ name }, i) => [
          name,
          "第 " + (labels[i] + 1) + " 组",
          gaps[i].toFixed(2),
          gaps[i] / scale,
        ]),
    };
  }

  function isolation(index) {
    let seed = 1907;
    const random = () => (seed = (seed * 16807) % 2147483647) / 2147483647;
    const count = profiles.length;
    const height = Math.ceil(Math.log2(count));
    const depths = profiles.map(() => 0);
    // Expected extra path length in a non-singleton leaf.
    const cost = [0, 0];
    for (let n = 2; n <= count; n++) cost.push(cost[n - 1] + 2 / n);
    function split(ids, depth) {
      const axes = profiles[0].features
        .map((_, j) => {
          const xs = ids.map((i) => profiles[i].features[j]);
          return { j, low: Math.min(...xs), high: Math.max(...xs) };
        })
        .filter(({ low, high }) => high > low);
      if (!axes.length || depth === height) {
        for (const i of ids) depths[i] += depth + cost[ids.length];
        return;
      }
      const { j, low, high } = axes[Math.floor(random() * axes.length)];
      const cut = low + random() * (high - low);
      split(
        ids.filter((i) => profiles[i].features[j] <= cut),
        depth + 1,
      );
      split(
        ids.filter((i) => profiles[i].features[j] > cut),
        depth + 1,
      );
    }
    const trees = 96;
    for (let t = 0; t < trees; t++)
      split(
        profiles.map((_, i) => i),
        0,
      );
    const ordered = profiles
      .map(({ name }, i) => ({
        name,
        score: 2 ** (-depths[i] / trees / cost[count]),
      }))
      .sort((a, b) => b.score - a.score);
    const flagged = Math.ceil(count * [0.05, 0.1, 0.15][index]);
    return {
      metrics: [
        ["待复核", flagged + " 人"],
        ["分数阈值", ordered[flagged - 1].score.toFixed(3)],
      ],
      columns: ["观众", "状态", "异常分"],
      rows: ordered
        .slice(0, 4)
        .map(({ name, score }, i) => [
          name,
          i < flagged ? "待复核" : "正常",
          score.toFixed(3),
          score,
        ]),
    };
  }

  function select(index) {
    const labels = ["均分占比", "喜欢率", "五星率", "题材覆盖"];
    const values = labels.map((_, j) =>
      variance(profiles.map((p) => p.features[j])),
    );
    const keep = (v) => v >= [0.001, 0.004, 0.007][index];
    const kept = values.filter(keep).length;
    const scale = Math.max(...values) || 1;
    return {
      metrics: [
        ["保留字段", kept + " 项"],
        ["剔除字段", values.length - kept + " 项"],
      ],
      columns: ["特征", "决策", "方差"],
      rows: labels.map((label, i) => [
        label,
        keep(values[i]) ? "保留" : "剔除",
        values[i].toFixed(4),
        values[i] / scale,
      ]),
    };
  }

  globalThis.ReadyRecObjectives = {
    strategy: objective(
      "小禾的观影记录",
      "策略召回",
      "召回方式",
      ["热门", "内容", "融合"],
      (i) => shortlist(["popular", "content", "hybrid"][i], 20),
    ),
    recommendation: objective(
      "小禾的观影记录",
      "双路召回 + LR",
      "训练轮数",
      ["10 轮", "20 轮", "40 轮"],
      (i) => shortlist("rank", [10, 20, 40][i]),
    ),
    classification: objective(
      "评分 ≥ 4 星",
      "逻辑回归",
      "分类阈值",
      ["40%", "60%", "80%"],
      (i) => forecast(true, i),
    ),
    regression: objective(
      "观众评分",
      "线性回归",
      "特征组",
      ["观众", "影片", "组合"],
      (i) => forecast(false, i),
    ),
    clustering: objective(
      "题材偏好",
      "K-Means",
      "聚类数量",
      ["2 组", "3 组", "4 组"],
      cluster,
    ),
    anomaly: objective(
      "观众画像",
      "孤立森林",
      "异常比例",
      ["5%", "10%", "15%"],
      isolation,
    ),
    selection: objective(
      "观众画像",
      "方差筛选",
      "方差门槛",
      ["0.001", "0.004", "0.007"],
      select,
    ),
  };
})();
