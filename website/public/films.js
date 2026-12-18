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
  );

  function train(threshold) {
    threshold = Number(threshold);
    if (![4, 5].includes(threshold)) throw new RangeError("请选择 4 星或 5 星");
    const catalog = new Map(movies.map((movie) => [movie.id, movie]));
    const users = new Map(viewers.map(({ id }) => [id, {
      events: [], seen: new Set(), likes: new Map(),
    }]));
    for (const row of ratings) {
      const user = users.get(row.userId);
      const movie = catalog.get(row.movieId);
      if (!user || !movie) throw new Error("评分无法关联到观众或电影");
      user.events.push({ ...row, genre: movie.genre });
    }

    const fans = new Map(movies.map(({ id }) => [id, new Set()]));
    let trainCount = 0;
    let positiveCount = 0;
    for (const user of users.values()) {
      user.events.sort((a, b) => b.time - a.time);
      user.test = user.events.find((row) => row.rating >= threshold);
      if (!user.test) throw new Error("此观众没有可留出的正样本");
      for (const event of user.events) {
        if (event.time >= user.test.time) continue;
        trainCount++;
        user.seen.add(event.movieId);
        if (event.rating < threshold) continue;
        positiveCount++;
        fans.get(event.movieId).add(event.userId);
        user.likes.set(event.genre, (user.likes.get(event.genre) || 0) + 1);
      }
    }

    function topThree(user, model, exclude) {
      const affinity = (m) => model === "content" ? user.likes.get(m.genre) || 0 : 0;
      const popularity = (m) => fans.get(m.id).size;
      return movies
        .filter((movie) => !exclude.has(movie.id))
        .sort((a, b) => affinity(b) - affinity(a) || popularity(b) - popularity(a) ||
          a.id.localeCompare(b.id))
        .slice(0, 3)
        .map((movie) => ({
          ...movie,
          reason: affinity(movie)
            ? "喜欢过 " + affinity(movie) + " 部" + movie.genre + "片"
            : popularity(movie) + " 位观众喜欢",
        }));
    }

    function evaluate(model) {
      let hits = 0;
      let gain = 0;
      for (const user of users.values()) {
        const index = topThree(user, model, user.seen)
          .findIndex((movie) => movie.id === user.test.movieId);
        if (index < 0) continue;
        hits++;
        gain += 1 / Math.log2(index + 2);
      }
      return { hit: hits / users.size, ndcg: gain / users.size };
    }

    return {
      trainCount, testCount: users.size, positiveCount,
      metrics: { popular: evaluate("popular"), content: evaluate("content") },
      recommend(userId, model) {
        const user = users.get(userId);
        if (!user || !["popular", "content"].includes(model))
          throw new RangeError("请选择有效的观众和模型");
        // Delivery is later than evaluation. The test film has now been watched too.
        return topThree(user, model, new Set(user.events.map((row) => row.movieId)));
      },
    };
  }

  globalThis.ReadyRecFilms = { viewers, movies, ratings, train };
})();
