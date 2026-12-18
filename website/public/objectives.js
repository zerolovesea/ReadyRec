(() => {
  "use strict";

  function prepare({ items, events, people, train, labels: copy }) {
    const catalog = new Map(items.map((m) => [m.id, m]));
    const names = new Map(people.map((v) => [v.id, v.name]));
    const categories = [...new Set(items.map((m) => m.category))];
    const like = (row) => Number(row.level >= 4);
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

    function shortlist(model, epochs) {
      const result = train(4, { epochs });
      const picks = result.recommend(people[0].id, model);
      const { hit, ndcg } = result.metrics[model];
      const label = {
        popular: copy.positive + "人数",
        content: "同类" + copy.positive,
        itemcf: "协同得分",
        hybrid: "融合分",
        rank: copy.probability[0],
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
        columns: [copy.title, copy.category, label[model]],
        rows: picks.map(({ title, category, value }) => {
          const display =
            model === "rank"
              ? (100 * value).toFixed(1) + "%"
              : model === "itemcf"
                ? value
                  ? value.toFixed(3)
                  : "热门补位"
                : model === "hybrid"
                  ? value.toFixed(4)
                  : value + (model === "popular" ? " 人" : " " + copy.unit);
          return [title, category, display, value / scale];
        }),
      };
    }

    // Day seven is positive-only. Fit on days 1–5 and score day 6.
    // No feature can see another user's simultaneous event or its own target.
    function forecast(classify, index) {
      const cutoff = [...new Set(events.map((r) => r.time))].sort(
        (a, b) => a - b,
      )[5];
      const data = events
        .filter((r) => r.time <= cutoff)
        .map((row) => {
          const past = events.filter((r) => r.time < row.time);
          const history = past.filter((r) => r.userId === row.userId);
          const category = catalog.get(row.itemId).category;
          const matches = history.filter(
            (r) => catalog.get(r.itemId).category === category,
          );
          const itemHistory = past.filter((r) => r.itemId === row.itemId);
          const user = [sum(matches.map(like)), sum(history.map(like))];
          const product = [sum(itemHistory.map(like)), itemHistory.length];
          const x =
            classify || index === 2
              ? user.concat(product)
              : index === 0
                ? user
                : product;
          return { row, x, target: classify ? like(row) : row.target };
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
        const threshold = copy.cutoffs[index];
        const positive = (r) => r.score >= threshold;
        const correct = scored.filter((r) => Number(positive(r)) === r.target);
        const ordered = [...scored].sort((a, b) => b.score - a.score);
        return {
          metrics: [
            ["准确率", percent(correct.length / scored.length)],
            ["预测" + copy.positive, scored.filter(positive).length + " 人"],
          ],
          columns: [copy.person, "预测", copy.probability[0]],
          // Keep the two borderline people visible as the user moves the cutoff.
          rows: [0, 9, 10, ordered.length - 1].map((i) => {
            const r = ordered[i];
            return [
              r.name,
              positive(r) ? copy.positive : "未达标",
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
        columns: [copy.person, "实际" + copy.target, "预测" + copy.target],
        rows: scored
          .slice(0, 4)
          .map(({ name, target, score }) => [
            name,
            target + copy.unitY,
            score.toFixed(2),
            Math.max(0, Math.min(1, score / copy.maxY)),
          ]),
      };
    }

    // Unsupervised profiles summarize the complete seven days.
    const profiles = people.map(({ id, name }) => {
      const seen = events.filter((r) => r.userId === id);
      const byCategory = categories.map((g) =>
        seen.filter((r) => catalog.get(r.itemId).category === g),
      );
      return {
        name,
        taste: byCategory.map((rows) => sum(rows.map((r) => r.level - 3))),
        features: [
          mean(seen.map((r) => r.level / 5)),
          mean(seen.map(like)),
          mean(seen.map((r) => Number(r.level === 5))),
          byCategory.filter((items) => items.length).length / categories.length,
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
          [copy.person + "分组", new Set(labels).size + " 组"],
          ["平均距离", mean(gaps).toFixed(2)],
        ],
        columns: [copy.person, "所属簇", "中心距离"],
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
        columns: [copy.person, "状态", "异常分"],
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
      const labels = copy.features;
      const values = labels.map((_, j) =>
        variance(profiles.map((p) => p.features[j])),
      );
      const keep = (v) => v >= copy.variances[index];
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

    return {
      strategy: objective(
        people[0].name + "的" + copy.input,
        "策略召回",
        "召回方式",
        ["热门", "内容", "ItemCF", "融合"],
        (i) => shortlist(["popular", "content", "itemcf", "hybrid"][i], 20),
      ),
      recommendation: objective(
        people[0].name + "的" + copy.input,
        "双路召回 + LR",
        "训练轮数",
        ["10 轮", "20 轮", "40 轮"],
        (i) => shortlist("rank", [10, 20, 40][i]),
      ),
      classification: objective(
        copy.criterion,
        "逻辑回归",
        "分类阈值",
        copy.cutoffs.map(percent),
        (i) => forecast(true, i),
      ),
      regression: objective(
        copy.person + copy.target,
        "线性回归",
        "特征组",
        [copy.person, copy.item, "组合"],
        (i) => forecast(false, i),
      ),
      clustering: objective(
        copy.category + "偏好",
        "K-Means",
        "聚类数量",
        ["2 组", "3 组", "4 组"],
        cluster,
      ),
      anomaly: objective(
        copy.person + "画像",
        "孤立森林",
        "异常比例",
        ["5%", "10%", "15%"],
        isolation,
      ),
      selection: objective(
        copy.person + "画像",
        "方差筛选",
        "方差门槛",
        copy.variances.map(String),
        select,
      ),
    };
  }
  globalThis.ReadyRecObjectives = Object.fromEntries(
    Object.entries(globalThis.ReadyRecScenarios).map(([name, data]) => [
      name,
      prepare(data),
    ]),
  );
})();
