(() => {
  "use strict";

  // Fictional catalog and viewing histories. No requests or stored model outputs.
  const viewers = [
    "小禾", "阿远", "小棠", "一帆", "夏末", "可乐", "朝雨", "橙子", "阿照", "白露",
    "初晴", "南星", "雨果", "北辰", "木子", "星野", "元宝", "点点", "苏叶", "小满",
  ].map((name, i) => ({ id: "U" + String(i + 1).padStart(2, "0"), name }));
  const movieId = (n) => "M" + String(n).padStart(2, "0");
  const movies = [
    ["科幻", "sci-fi", ["月背来信", "双月之夜", "引力之外", "星港零点", "最后一艘飞船"]],
    ["冒险", "adventure", ["穿越红谷", "沙海公路", "追光越野", "西行八百里", "风过荒原"]],
    ["剧情", "city", ["日落天台", "末班电车", "离城之前", "夜班琴师", "街角的夏天"]],
    ["悬疑", "forest", ["松林旅店", "雾谷来客", "失踪的候鸟", "湖边无人", "第七间木屋"]],
    ["运动", "sea", ["浪尖之上", "夏日冲浪队", "迎风入海", "潮汐赛季", "蓝湾决赛"]],
  ].flatMap(([genre, cover, titles], group) =>
    titles.map((title, i) => ({ id: movieId(5 * group + i + 1), title, genre, cover })),
  );

  // Each pair gives the film number and stars for that evening. All viewers'
  // seventh evenings follow the entire training window, at either threshold.
  const ratings = Object.entries({
    U01: [[1,5], [16,3], [4,4], [21,2], [8,4], [3,5], [2,5]],
    U02: [[11,4], [6,5], [23,3], [9,4], [17,2], [10,5], [7,5]],
    U03: [[13,5], [3,3], [12,4], [16,4], [25,2], [15,5], [11,5]],
    U04: [[2,3], [21,5], [23,4], [6,2], [22,5], [14,3], [25,5]],
    U05: [[16,5], [1,3], [11,4], [19,5], [9,2], [17,4], [20,5]],
    U06: [[11,5], [1,4], [4,2], [15,4], [2,4], [23,5], [6,5]],
    U07: [[7,4], [11,5], [14,4], [13,4], [3,1], [21,3], [12,5]],
    U08: [[1,5], [6,4], [5,5], [22,3], [16,2], [3,4], [4,5]],
    U09: [[18,4], [10,3], [17,5], [20,3], [5,2], [12,5], [16,5]],
    U10: [[21,4], [7,5], [25,3], [2,5], [6,5], [18,2], [9,5]],
    U11: [[22,4], [24,5], [11,3], [8,4], [1,4], [25,5], [21,5]],
    U12: [[16,4], [13,2], [2,5], [5,4], [12,3], [3,4], [1,5]],
    U13: [[11,3], [9,5], [18,2], [6,4], [8,4], [22,2], [2,5]],
    U14: [[14,5], [5,3], [23,4], [12,5], [11,4], [4,2], [19,5]],
    U15: [[7,2], [2,5], [20,5], [24,3], [16,4], [18,5], [17,5]],
    U16: [[25,4], [8,5], [10,4], [17,2], [21,5], [12,3], [22,5]],
    U17: [[3,5], [12,4], [19,4], [11,5], [4,4], [6,2], [15,5]],
    U18: [[17,3], [24,4], [7,4], [15,4], [21,5], [1,2], [23,5]],
    U19: [[5,3], [16,5], [11,4], [14,4], [8,1], [19,5], [2,5]],
    U20: [[6,5], [22,3], [1,3], [7,5], [24,3], [10,4], [8,5]],
  }).flatMap(([userId, evenings]) =>
    evenings.map(([n, rating], day) => ({
      userId, movieId: movieId(n), rating, time: Date.UTC(2025, 0, day + 1, 12) / 1000,
    })),
  ).sort((a, b) => a.time - b.time);

  // Full-batch logistic regression. All shards use the same weights during an
  // epoch. Only after summing their gradients do we take one update step.
  function fitRanker(samples, epochs, shards) {
    const parts = Array.from({ length: shards }, () => []);
    samples.forEach((sample, i) => parts[i % shards].push(sample));
    const weights = [0, 0, 0];
    const loss = [];
    const logit = (x) => weights[0] + weights[1] * x[1] + weights[2] * x[2];
    const probability = (x) => 1 / (1 + Math.exp(-logit(x)));
    for (let epoch = 0; epoch < epochs; epoch++) {
      const gradients = parts.map((part) => {
        const gradient = [0, 0, 0];
        for (const { x, y } of part) {
          const residual = probability(x) - y;
          for (let j = 0; j < x.length; j++) gradient[j] += residual * x[j];
        }
        return gradient;
      });
      for (let j = 0; j < weights.length; j++) {
        const sum = gradients.reduce((total, gradient) => total + gradient[j], 0);
        weights[j] -= 0.5 * sum / samples.length;
      }
      const total = samples.reduce((sum, { x, y }) =>
        sum + Math.log1p(Math.exp(y ? -logit(x) : logit(x))), 0);
      loss.push(total / samples.length);
    }
    return { loss, probability };
  }

  const models = ["popular", "content", "hybrid", "rank"];
  const poolSize = 10;

  function train(threshold, { epochs = 20, ratings: rows = ratings, shards = 1 } = {}) {
    threshold = Number(threshold);
    epochs = Number(epochs);
    shards = Number(shards);
    if (![4, 5].includes(threshold)) throw new RangeError("请选择 4 星或 5 星");
    if (![10, 20, 40].includes(epochs) || ![1, 2, 4].includes(shards))
      throw new RangeError("请核对训练轮数和分片数");

    const catalog = new Map(movies.map((movie) => [movie.id, movie]));
    const users = new Map(viewers.map(({ id }) => [id, {
      seen: new Set(), likes: new Map(), test: null,
    }]));
    const fans = new Map(movies.map(({ id }) => [id, new Set()]));
    const features = (user, movie) => [
      1, user.likes.get(movie.genre) || 0, fans.get(movie.id).size,
    ];
    const nights = new Map();
    for (const row of rows) {
      const user = users.get(row.userId);
      const movie = catalog.get(row.movieId);
      if (!user || !movie) throw new Error("评分无法关联到观众或电影");
      if (!nights.has(row.time)) nights.set(row.time, []);
      nights.get(row.time).push({ user, movie, y: Number(row.rating >= threshold) });
    }
    const times = [...nights.keys()].sort((a, b) => a - b);
    const last = nights.get(times.pop());
    if (!times.length || last.length !== users.size ||
        last.some(({ y }) => !y) || new Set(last.map(({ user }) => user)).size !== users.size)
      throw new Error("每位观众最后一晚须留出一条喜欢的电影评分");
    for (const { user, movie } of last) user.test = movie.id;

    // Build every feature vector before observing ANY rating from that night,
    // including other viewers' ratings. First-night examples train only the bias.
    const samples = [];
    let positiveCount = 0;
    for (const time of times) {
      const night = nights.get(time);
      for (const { user, movie, y } of night)
        samples.push({ x: features(user, movie), y });
      for (const { user, movie, y } of night) {
        user.seen.add(movie.id);
        if (!y) continue;
        positiveCount++;
        fans.get(movie.id).add(user);
        user.likes.set(movie.genre, (user.likes.get(movie.genre) || 0) + 1);
      }
    }
    const ranker = fitRanker(samples, epochs, shards);

    function topThree(user, model, exclude) {
      const candidates = movies.filter((m) => !exclude.has(m.id)).map((movie) => {
        const x = features(user, movie);
        return { movie, x, affinity: x[1], fans: x[2], fusion: 0, ranks: [] };
      });
      const byId = (a, b) => a.movie.id.localeCompare(b.movie.id);
      const byFans = (a, b) => b.fans - a.fans || byId(a, b);
      const popular = [...candidates].sort(byFans).slice(0, poolSize);
      const content = [...candidates].sort((a, b) => b.affinity - a.affinity || byFans(a, b))
        .slice(0, poolSize);
      let order = model === "popular" ? popular : content;
      if (model === "hybrid" || model === "rank") {
        // The two lists point at the same catalog entries, so an overlap
        // contributes two reciprocal ranks to exactly one candidate.
        for (const [label, list] of [["热门", popular], ["内容", content]]) {
          list.forEach((item, i) => {
            item.fusion += 1 / (60 + i + 1);
            item.ranks.push(label + "第 " + (i + 1));
          });
        }
        order = candidates.filter((item) => item.fusion > 0)
          .sort((a, b) => b.fusion - a.fusion || byId(a, b)).slice(0, poolSize);
        if (model === "rank") {
          for (const item of order) item.score = ranker.probability(item.x);
          order.sort((a, b) => b.score - a.score);
        }
      }
      return order.slice(0, 3).map(({ movie, fans, affinity, ranks, fusion, score }) => {
        let reason = fans + " 位观众喜欢";
        if (model === "content" && affinity) reason = "喜欢过 " + affinity + " 部" + movie.genre + "片";
        if (model === "hybrid") reason = ranks.join(" · ");
        if (model === "rank") reason = "预测喜欢概率 " + (score * 100).toFixed(1) + "%";
        const value = { popular: fans, content: affinity, hybrid: fusion, rank: score }[model];
        return { ...movie, reason, value };
      });
    }

    function evaluate(model) {
      let hits = 0;
      let gain = 0;
      for (const user of users.values()) {
        const index = topThree(user, model, user.seen)
          .findIndex((movie) => movie.id === user.test);
        if (index < 0) continue;
        hits++;
        gain += 1 / Math.log2(index + 2);
      }
      return { hit: hits / users.size, ndcg: gain / users.size };
    }

    return {
      trainCount: samples.length, testCount: users.size, positiveCount, loss: ranker.loss,
      metrics: Object.fromEntries(models.map((model) => [model, evaluate(model)])),
      recommend(userId, model) {
        const user = users.get(userId);
        if (!user || !models.includes(model))
          throw new RangeError("请选择有效的观众和模型");
        // Only delivery excludes the holdout and films watched before the
        // selected window. Neither is used to fit the models or to score hits.
        const watched = new Set(user.seen).add(user.test);
        for (const row of ratings)
          if (row.userId === userId && row.time < times[0]) watched.add(row.movieId);
        return topThree(user, model, watched);
      },
    };
  }

  globalThis.ReadyRecFilms = { viewers, movies, ratings, train };
})();
