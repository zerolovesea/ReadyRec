(() => {
  "use strict";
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
        const sum = gradients.reduce(
          (total, gradient) => total + gradient[j],
          0,
        );
        weights[j] -= (0.5 * sum) / samples.length;
      }
      const total = samples.reduce(
        (sum, { x, y }) => sum + Math.log1p(Math.exp(y ? -logit(x) : logit(x))),
        0,
      );
      loss.push(total / samples.length);
    }
    return { loss, probability };
  }

  function dataset({ people, items, events, labels }) {
    const models = ["popular", "content", "hybrid", "rank", "itemcf"];
    const poolSize = 10;

    function train(
      threshold,
      { epochs = 20, events: rows = events, shards = 1 } = {},
    ) {
      threshold = Number(threshold);
      epochs = Number(epochs);
      shards = Number(shards);
      if (![4, 5].includes(threshold))
        throw new RangeError("请选择有效的正样本条件");
      if (![10, 20, 40].includes(epochs) || ![1, 2, 4].includes(shards))
        throw new RangeError("请核对训练轮数和分片数");

      const catalog = new Map(items.map((item) => [item.id, item]));
      const users = new Map(
        people.map(({ id }) => [
          id,
          {
            seen: new Set(),
            seeds: [],
            likes: new Map(),
            test: null,
          },
        ]),
      );
      const fans = new Map(items.map(({ id }) => [id, new Set()]));
      const features = (user, item) => [
        1,
        user.likes.get(item.category) || 0,
        fans.get(item.id).size,
      ];
      const days = new Map();
      for (const row of rows) {
        const user = users.get(row.userId);
        const item = catalog.get(row.itemId);
        if (!user || !item) throw new Error("行为无法关联到用户或物品");
        if (!days.has(row.time)) days.set(row.time, []);
        days
          .get(row.time)
          .push({ user, item, y: Number(row.level >= threshold) });
      }
      const times = [...days.keys()].sort((a, b) => a - b);
      const last = days.get(times.pop());
      if (
        !times.length ||
        last.length !== users.size ||
        last.some(({ y }) => !y) ||
        new Set(last.map(({ user }) => user)).size !== users.size
      )
        throw new Error("最后一天须为每人留出一条正样本");
      for (const { user, item } of last) user.test = item.id;

      // Build every feature vector before observing ANY level from that day,
      // including simultaneous events of other users. First-day examples train only the bias.
      const samples = [];
      let positiveCount = 0;
      for (const time of times) {
        const day = days.get(time);
        for (const { user, item, y } of day)
          samples.push({ x: features(user, item), y });
        for (const { user, item, y } of day) {
          user.seen.add(item.id);
          if (!y) continue;
          positiveCount++;
          user.seeds.unshift(item.id);
          fans.get(item.id).add(user);
          user.likes.set(
            item.category,
            (user.likes.get(item.category) || 0) + 1,
          );
        }
      }
      const ranker = fitRanker(samples, epochs, shards);

      function topThree(user, model, exclude) {
        const candidates = items
          .filter((m) => !exclude.has(m.id))
          .map((item) => {
            const x = features(user, item);
            return {
              item,
              x,
              affinity: x[1],
              fans: x[2],
              fusion: 0,
              ranks: [],
            };
          });
        const byId = (a, b) => a.item.id.localeCompare(b.item.id);
        const byFans = (a, b) => b.fans - a.fans || byId(a, b);
        const popular = [...candidates].sort(byFans).slice(0, poolSize);
        const content = [...candidates]
          .sort((a, b) => b.affinity - a.affinity || byFans(a, b))
          .slice(0, poolSize);
        let order = model === "popular" ? popular : content;
        if (model === "itemcf") {
          // Cosine co-occurrence over positive users. More recent seeds carry
          // more weight. Explicit popularity backfill keeps cold starts usable.
          for (const entry of candidates) {
            const target = fans.get(entry.item.id);
            entry.similarity = user.seeds.reduce((total, id, index) => {
              if (!target.size) return total;
              const seed = fans.get(id);
              let overlap = 0;
              for (const person of seed) if (target.has(person)) overlap++;
              return (
                total +
                overlap / Math.sqrt(target.size * seed.size) / (index + 1)
              );
            }, 0);
          }
          order = candidates.sort(
            (a, b) => b.similarity - a.similarity || byFans(a, b),
          );
        }
        if (model === "hybrid" || model === "rank") {
          // The two lists point at the same catalog entries, so an overlap
          // contributes two reciprocal ranks to exactly one candidate.
          for (const [label, list] of [
            ["热门", popular],
            ["内容", content],
          ]) {
            list.forEach((item, i) => {
              item.fusion += 1 / (60 + i + 1);
              item.ranks.push(label + "第 " + (i + 1));
            });
          }
          order = candidates
            .filter((item) => item.fusion > 0)
            .sort((a, b) => b.fusion - a.fusion || byId(a, b))
            .slice(0, poolSize);
          if (model === "rank") {
            for (const item of order) item.score = ranker.probability(item.x);
            order.sort((a, b) => b.score - a.score);
          }
        }
        return order
          .slice(0, 3)
          .map(({ item, fans, affinity, ranks, fusion, score, similarity }) => {
            let reason = fans + labels.popularReason[threshold - 4];
            if (model === "content" && affinity)
              reason =
                item.category +
                labels.categoryReason[threshold - 4] +
                affinity +
                " 次";
            if (model === "itemcf")
              reason = similarity
                ? "协同得分 " + similarity.toFixed(3)
                : "热门补位";
            if (model === "hybrid") reason = ranks.join(" · ");
            if (model === "rank")
              reason =
                labels.probability[threshold - 4] +
                " " +
                (score * 100).toFixed(1) +
                "%";
            const value = {
              popular: fans,
              content: affinity,
              hybrid: fusion,
              rank: score,
              itemcf: similarity,
            }[model];
            return { ...item, reason, value };
          });
      }

      function evaluate(model) {
        let hits = 0;
        let gain = 0;
        for (const user of users.values()) {
          const index = topThree(user, model, user.seen).findIndex(
            (item) => item.id === user.test,
          );
          if (index < 0) continue;
          hits++;
          gain += 1 / Math.log2(index + 2);
        }
        return { hit: hits / users.size, ndcg: gain / users.size };
      }

      return {
        trainCount: samples.length,
        testCount: users.size,
        positiveCount,
        loss: ranker.loss,
        metrics: Object.fromEntries(
          models.map((model) => [model, evaluate(model)]),
        ),
        recommend(userId, model) {
          const user = users.get(userId);
          if (!user || !models.includes(model))
            throw new RangeError("请选择有效的用户和模型");
          // Only delivery excludes the holdout and items seen before the
          // selected window. Neither is used to fit the models or to score hits.
          const excluded = new Set(user.seen).add(user.test);
          for (const row of events)
            if (row.userId === userId && row.time < times[0])
              excluded.add(row.itemId);
          return topThree(user, model, excluded);
        },
      };
    }

    return { people, items, events, labels, train };
  }
  const { viewers, movies, ratings } = globalThis.ReadyRecFilms;
  const film = dataset({
    people: viewers,
    items: movies.map(({ genre, ...item }) => ({ ...item, category: genre })),
    events: ratings.map(({ userId, movieId, rating, time }) => ({
      userId,
      itemId: movieId,
      level: rating,
      time,
      target: rating,
    })),
    labels: {
      cutoffs: [0.4, 0.6, 0.8],
      variances: [0.001, 0.004, 0.007],
      person: "观众",
      item: "影片",
      title: "片名",
      category: "类型",
      unit: "部",
      input: "观影记录",
      positive: "喜欢",
      criterion: "评分 ≥ 4 星",
      target: "评分",
      unitY: " 星",
      maxY: 5,
      probability: ["喜欢概率", "五星概率"],
      popularReason: [" 人喜欢", " 人评五星"],
      categoryReason: ["偏好 ", "五星 "],
      features: ["均分占比", "喜欢率", "五星率", "题材覆盖"],
      outputs: [
        "候选片单",
        "个性化片单",
        "喜欢概率",
        "预测评分",
        "观众分群",
        "异常观众",
        "保留字段",
      ],
    },
  });

  // Independent, reproducible examples. One event per person per day, with a
  // known positive held out on day 7 for ranking. Day 6 has both classes.
  function activity(seed, prefix, groups, labels, observe) {
    const random = (n) =>
      Math.floor(((seed = (seed * 16807) % 2147483647) / 2147483647) * n);
    const people = viewers.map(({ name }, i) => ({
      name,
      id: prefix[0] + String(i + 1).padStart(2, "0"),
    }));
    const items = groups.flatMap(([category, cover, titles], g) =>
      titles.map((title, index) => ({
        id: prefix[1] + String(g * 5 + index + 1).padStart(2, "0"),
        category,
        title,
        cover,
      })),
    );
    const events = people
      .flatMap(({ id: userId }, i) => {
        const home = groups[i % groups.length][0];
        const pool = [...items];
        return Array.from({ length: 7 }, (_, day) => {
          const familiar =
            day === 0 || day === 6 || (day !== 1 && random(10) < 5);
          const group = pool.filter(
            (item) => (item.category === home) === familiar,
          );
          const eligible = group.length ? group : pool;
          const item = eligible[random(eligible.length)];
          pool.splice(pool.indexOf(item), 1);
          return {
            userId,
            itemId: item.id,
            time: Date.UTC(2025, 1, day + 1) / 1000,
            ...observe(random, item.category === home, day === 6),
          };
        });
      })
      .sort((a, b) => a.time - b.time);
    return dataset({ people, items, events, labels });
  }
  const actions = ["浏览", "细看", "收藏", "加购", "下单"];
  const shop = activity(
    2207,
    ["C", "SKU"],
    [
      [
        "咖啡",
        "coffee",
        ["手冲壶", "滤杯套装", "磨豆机", "陶瓷杯", "浅烘咖啡豆"],
      ],
      ["露营", "tent", ["双人帐篷", "折叠椅", "便携炉", "防潮垫", "营地灯"]],
      [
        "通勤",
        "bag",
        ["帆布托特包", "轻便背包", "随行杯", "折叠雨伞", "收纳袋"],
      ],
      [
        "文具",
        "paper",
        ["周计划本", "自动铅笔", "方格本", "便签套装", "黄铜书签"],
      ],
      [
        "音频",
        "audio",
        ["头戴耳机", "桌面音箱", "蓝牙耳塞", "唱片机", "便携音箱"],
      ],
    ],
    {
      cutoffs: [0.2, 0.6, 0.8],
      variances: [0.005, 0.012, 0.02],
      person: "访客",
      item: "商品",
      title: "商品",
      category: "品类",
      unit: "件",
      input: "访问记录",
      positive: "转化",
      criterion: "加购或下单",
      target: "停留时长",
      unitY: " 秒",
      maxY: 180,
      probability: ["转化概率", "下单概率"],
      popularReason: [" 人加购或下单", " 人下单"],
      categoryReason: ["转化 ", "下单 "],
      features: ["行为强度", "转化率", "下单率", "品类覆盖"],
      outputs: [
        "商品候选",
        "猜你喜欢",
        "转化概率",
        "停留时长",
        "访客分群",
        "异常访客",
        "保留字段",
      ],
      actions,
    },
    (random, familiar, holdout) => {
      const action = holdout
        ? "下单"
        : (familiar
            ? ["收藏", "加购", "加购", "下单", "下单"]
            : ["浏览", "浏览", "细看", "收藏", "加购"])[random(5)];
      const level = actions.indexOf(action) + 1;
      return { action, level, target: level * 24 + random(45) };
    },
  );
  const reading = activity(
    3137,
    ["R", "A"],
    [
      [
        "自然",
        "forest",
        ["候鸟地图", "林间来信", "苔藓花园", "荒野来客", "种子的旅行"],
      ],
      [
        "城市",
        "city",
        ["桥下生活", "小店档案", "夜行指南", "巷里春天", "街角建筑"],
      ],
      [
        "科学",
        "sci-fi",
        ["深空回声", "太阳风", "极光之谜", "引力透镜", "月球电台"],
      ],
      [
        "旅行",
        "adventure",
        ["越过山脊", "公路笔记", "徒步入门", "山谷露营", "寻访古道"],
      ],
      [
        "运动",
        "sea",
        ["海风日记", "桨板初体验", "浪的形状", "晨跑路线", "游出港湾"],
      ],
    ],
    {
      cutoffs: [0.4, 0.6, 0.8],
      variances: [0.003, 0.007, 0.012],
      person: "读者",
      item: "文章",
      title: "标题",
      category: "栏目",
      unit: "篇",
      input: "阅读记录",
      positive: "深读",
      criterion: "进度 ≥ 80%",
      target: "阅读时长",
      unitY: " 分",
      maxY: 15,
      probability: ["深读概率", "读完概率"],
      popularReason: [" 人深读", " 人读完"],
      categoryReason: ["深读 ", "读完 "],
      features: ["阅读强度", "深读率", "读完率", "栏目覆盖"],
      outputs: [
        "文章候选",
        "为你选读",
        "深读概率",
        "阅读时长",
        "读者分群",
        "异常读者",
        "保留字段",
      ],
    },
    (random, familiar, holdout) => {
      const progress = holdout
        ? 100
        : Math.min(100, (familiar ? 60 : 5) + random(familiar ? 55 : 88));
      const level =
        progress === 100
          ? 5
          : progress >= 80
            ? 4
            : progress >= 50
              ? 3
              : progress >= 20
                ? 2
                : 1;
      return {
        progress,
        level,
        target: Number((((5 + random(10)) * progress) / 100).toFixed(1)),
      };
    },
  );
  globalThis.ReadyRecScenarios = { shop, reading, film };
})();
