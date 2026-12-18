(() => {
  "use strict";
  const id = (key) => document.getElementById("ft-" + key);
  const all = (selector) => [...document.querySelectorAll(selector)];
  const reduce = matchMedia("(prefers-reduced-motion: reduce)");
  const press = (button, selected) =>
    button.setAttribute("aria-pressed", String(selected));
  const ns = "http://www.w3.org/2000/svg";
  function shape(parent, type, props) {
    const node = document.createElementNS(ns, type);
    for (const [key, value] of Object.entries(props))
      node.setAttribute(key, value);
    parent.append(node);
    return node;
  }
  function appear(element) {
    if (!reduce.matches)
      element.animate(
        [
          { opacity: 0.2, transform: "translateY(5px)" },
          { opacity: 1, transform: "none" },
        ],
        { duration: 320, easing: "cubic-bezier(.2,.7,.25,1)" },
      );
  }
  const models = {
    itemcf: {
      name: "ItemCF",
      task: "物品协同过滤",
      param: "候选数量",
      values: [2, 3, 5],
      parts: [
        ["行为", "谁也对这件商品感兴趣？", "用访客加购或下单的商品作为起点。"],
        [
          "相似商品",
          "从共同偏好中找相似款",
          "用余弦相似度比较两件商品的加购和下单人群，减弱爆款的影响。",
        ],
        [
          "候选",
          "排除已经看过的商品",
          "汇总多个起点的相似度，给最近的行为更高权重。",
        ],
      ],
    },
    popular: {
      name: "热门召回",
      task: "冷启动",
      param: "候选数量",
      values: [2, 3, 5],
      parts: [
        ["反馈", "哪些文章受欢迎？", "统计读过文章 80% 以上的读者。"],
        [
          "去重计数",
          "同一位读者只计一次",
          "同一篇文章被反复阅读，只增加一次热度。",
        ],
        [
          "热榜",
          "给新读者的第一份推荐",
          "去掉已读文章，按深读人数从高到低取候选。",
        ],
      ],
    },
    content: {
      name: "内容召回",
      task: "分组偏好",
      param: "候选数量",
      values: [2, 3, 5],
      parts: [
        ["历史兴趣", "最近在读什么？", "按栏目汇总每位读者深读过的文章。"],
        [
          "栏目匹配",
          "从熟悉的栏目里选新文",
          "读者常读自然和旅行，就优先从这两个栏目寻找未读文章。",
        ],
        [
          "候选",
          "偏好相同时比较热度",
          "同一栏目中，更多人深读的文章排在前面。",
        ],
      ],
    },
    tower: {
      name: "双塔召回",
      task: "向量检索",
      param: "向量维度",
      values: [32, 64, 128],
      parts: [
        [
          "两路输入",
          "谁在逛，店里有什么？",
          "访客的历史行为与商品信息分别进入两座塔。",
        ],
        [
          "双塔编码",
          "把访客和商品放到同一个空间",
          "两座塔分别学习向量，让真实交互过的访客和商品更接近。",
        ],
        [
          "匹配",
          "从商品库检索候选",
          "按向量匹配得分选出靠前的商品，交给下一步排序。",
        ],
      ],
    },
    rrf: {
      name: "RRF",
      task: "倒数排名融合",
      param: "候选池大小",
      values: [2, 3, 4],
      parts: [
        [
          "多路召回",
          "热门、内容和协同召回",
          "不同模型的打分尺度不同，先看每件商品在各路的名次。",
        ],
        [
          "融合去重",
          "多路命中，只占一个位置",
          "每一路贡献 1 / (60 + 名次)。同一商品的分数相加，保留一条记录。",
        ],
        [
          "候选池",
          "按融合分截断",
          "取排名靠前的商品进入粗排，控制下游计算量。",
        ],
      ],
    },
    lr: {
      name: "逻辑回归 · LR",
      task: "快速打分",
      param: "输入特征数",
      values: [3, 5, 7],
      parts: [
        [
          "输入",
          "从行为中提取特征",
          "把历史购买次数、品类偏好和商品热度整理成数值。",
        ],
        [
          "加权求和",
          "每个特征都有自己的权重",
          "用历史样本学习权重和偏置，快速给候选商品打分。",
        ],
        [
          "概率",
          "保留转化概率较高的商品",
          "用 Sigmoid 把分数映射到 0 到 1，再按概率排序。",
        ],
      ],
    },
    fm: {
      name: "因子分解机 · FM",
      task: "二阶交互",
      param: "隐向量维度",
      values: [4, 8, 16],
      parts: [
        [
          "输入",
          "哪些信号可以组合？",
          "把访客特征、商品特征和当前场景一起输入模型。",
        ],
        [
          "两两交互",
          "发现单个特征看不出的偏好",
          "用隐向量内积衡量成对特征的影响，例如通勤人群对轻便背包的偏好。",
        ],
        [
          "打分",
          "合并线性项和交互项",
          "综合各个特征及其组合的影响，对候选商品排序。",
        ],
      ],
    },
    dnn: {
      name: "DNN",
      task: "非线性排序",
      param: "隐藏层宽度",
      values: [32, 64, 128],
      parts: [
        [
          "输入",
          "每一行代表一对访客和商品",
          "把访客行为和候选商品的属性拼接为特征向量。",
        ],
        [
          "隐藏层",
          "学习非线性关系",
          "全连接层组合不同特征，激活函数让模型能表达更复杂的关系。",
        ],
        ["输出", "按目标概率筛选", "根据训练标签，为每一项预测正反馈概率。"],
      ],
    },
    deepfm: {
      name: "DeepFM",
      task: "点击率预估",
      param: "隐藏层宽度",
      values: [32, 64, 128],
      parts: [
        [
          "共享嵌入",
          "一份输入，两条路径",
          "把用户、商品和场景特征映射成向量，交给两个分支。",
        ],
        [
          "FM + DNN",
          "同时学习简单搭配和复杂偏好",
          "FM 分支建模两两交互，深度分支学习更复杂的特征组合。",
        ],
        [
          "点击率",
          "合并两路得分",
          "合并线性项、FM 和深度分支的输出，预测每个商品的点击概率。",
        ],
      ],
    },
    diversity: {
      name: "多样性重排",
      task: "列表优化",
      param: "多样性权重",
      values: [0, 0.2, 0.5],
      parts: [
        [
          "原始排序",
          "前几名都来自同一栏目？",
          "用已排序的文章和栏目作为输入。",
        ],
        [
          "调整顺序",
          "给其他栏目留出位置",
          "每选一篇，降低已选栏目后续文章的优先级。权重为零时保留原排序。",
        ],
        [
          "推荐列表",
          "兼顾兴趣和新鲜感",
          "观察文章编号的位置变化，比较不同权重下的栏目分布。",
        ],
      ],
    },
    quota: {
      name: "分组上限",
      task: "列表约束",
      param: "每组最多",
      values: [1, 2, 3],
      parts: [
        [
          "原始排序",
          "一屏有几件同类商品？",
          "按模型得分浏览商品，每件商品都带有品类。",
        ],
        [
          "分组计数",
          "限制同品类出现次数",
          "某个品类达到上限，就跳过后面的同类商品，继续看其他品类。",
        ],
        [
          "推荐列表",
          "保留合规商品的顺序",
          "如果没有足够多的不同品类，最终列表可能短于预设长度。",
        ],
      ],
    },
    topk: {
      name: "Top K",
      task: "推荐交付",
      param: "每人返回",
      values: [2, 3, 5],
      parts: [
        ["候选", "当前用户的有序列表", "上游已经完成打分、去重和筛选。"],
        [
          "截取前 K 项",
          "首页放几件商品？",
          "按页面展示位数量设置返回上限，只保留前 K 件商品。",
        ],
        [
          "交付",
          "在线查询或批量导出",
          "按用户查询推荐结果，或把用户、商品和顺序写入明细。",
        ],
      ],
    },
    forest: {
      name: "随机森林",
      task: "分类与回归",
      param: "最大深度",
      values: [2, 3, 4],
      parts: [
        [
          "样本",
          "把行为整理成特征表",
          "分类可以预测是否下单，回归可以预测停留时长。",
        ],
        [
          "决策树",
          "每棵树用不同的样本和特征",
          "节点根据特征阈值分出两条路径。树越深，能区分的情形越细。",
        ],
        [
          "汇总",
          "汇总多棵树的预测",
          "分类汇总各树的正类概率，回归取各树预测值的平均。",
        ],
      ],
    },
    isolation: {
      name: "孤立森林",
      task: "异常检测",
      param: "最大深度",
      values: [2, 3, 4],
      parts: [
        [
          "画像",
          "哪些访客的行为很少见？",
          "将浏览频率、转化率与品类覆盖等特征组成访客画像。",
        ],
        [
          "随机切分",
          "越容易单独分出，越值得留意",
          "随机选取特征与切分点，记录每位访客在多棵树上的路径长度。",
        ],
        [
          "异常分",
          "按异常程度安排复核",
          "平均路径越短，异常分通常越高。按可复核人数选择阈值。",
        ],
      ],
    },
    wukong: {
      name: "WuKong",
      task: "点击率预估",
      param: "交互层数",
      values: [1, 2, 4],
      parts: [
        ["特征", "访客和商品", "把访客、商品、类别和数值特征分别编码。"],
        [
          "特征交互",
          "交互与压缩并行",
          "一条分支学习特征组合，另一条压缩原始信息。叠加多层，捕捉更复杂的偏好。",
        ],
        [
          "点击率",
          "谁会点开这件商品？",
          "用曝光与点击标签训练，为每件候选商品估计点击概率。",
        ],
      ],
    },
    stem: {
      name: "STEM",
      task: "双目标精排",
      param: "每组专家数",
      values: [2, 4, 6],
      parts: [
        [
          "双目标",
          "点击与下单",
          "同一次曝光关联两份标签，分别学习点击与下单。",
        ],
        [
          "专家门控",
          "共享信息，分别学习",
          "每个目标选择共享专家和任务专家的输出。借用另一任务的表示时，阻断反向梯度。",
        ],
        [
          "两路评分",
          "兼顾点击和下单",
          "两路分别打分，按设置的权重决定最终排名。",
        ],
      ],
    },
    hinet: {
      name: "HiNet",
      task: "多场景多任务",
      param: "每组专家数",
      values: [2, 4, 6],
      parts: [
        [
          "场景",
          "首页与详情页",
          "用场景列区分入口，各场景保留自己的行为历史和候选目录。",
        ],
        [
          "分层提取",
          "先区分场景，再分配任务",
          "结合共享特征、当前场景和其他场景的信号，再交给两个任务各自的专家。",
        ],
        [
          "任务评分",
          "按场景排序",
          "在当前入口的候选范围内，综合两项预测选出商品。",
        ],
      ],
    },
    hstu: {
      name: "HSTU",
      task: "序列召回",
      param: "序列层数",
      values: [1, 2, 4],
      parts: [
        [
          "历史行为",
          "按时间读入阅读记录",
          "每个位置只能看到当前和更早的行为。",
        ],
        [
          "时序交互",
          "识别兴趣的变化",
          "相对位置和时间间隔影响每次行为的权重。门控单元决定保留哪些兴趣。",
        ],
        [
          "下一项",
          "接下来想读什么？",
          "用最近一次有效行为的表示和上下文，在目录中检索未读过的文章。",
        ],
      ],
    },
    llm4rec: {
      name: "LLM4Rec",
      task: "SmolLM2-135M",
      param: "物品向量维度",
      values: [32, 64, 128],
      parts: [
        [
          "行为向量",
          "把阅读记录变成提示",
          "将上下文和文章向量投影为语言模型可以读取的连续输入。",
        ],
        [
          "冻结语言模型",
          "训练连接两端的映射",
          "保留 SmolLM2 的预训练权重，学习如何把行为送入模型，再把输出映射回文章向量空间。",
        ],
        [
          "向量检索",
          "在已有文章中检索",
          "比较读者和候选文章的向量相似度，返回匹配的物品编号。",
        ],
      ],
    },
    generative: {
      name: "生成式召回",
      task: "两步解码",
      param: "编码层数",
      values: [1, 2, 4],
      parts: [
        [
          "历史编码",
          "读取有序行为",
          "用因果注意力将已知的阅读记录编码为兴趣向量。",
        ],
        [
          "分组码",
          "先选分组，再选文章",
          "先预测分组，再在组内预测具体文章。只沿训练目录中有效的路径解码。",
        ],
        [
          "物品码",
          "还原文章编号",
          "按两步的联合概率对路径排序。过滤已读过的文章，输出候选名单。",
        ],
      ],
    },
  };
  const wire = id("wires"),
    picker = all("[data-net]"),
    parts = document.querySelector(".ft-parts");
  let current = "itemcf",
    region = 1;
  const levels = Object.fromEntries(Object.keys(models).map((key) => [key, 1]));
  function diagram() {
    const position = levels[current];
    const bonds = document.createDocumentFragment(),
      dots = document.createDocumentFragment();
    function strip(x, y, n, pitch, section, solid = false) {
      return Array.from({ length: n }, (_, i) => {
        const cy = y + (i - (n - 1) / 2) * pitch;
        shape(dots, "circle", {
          cx: x,
          cy,
          r: n === 1 ? 7 : n > 6 ? 3.6 : 4.7,
          "data-area": section,
          class: solid ? "ft-solid" : "ft-dot",
        });
        return [x, cy];
      });
    }
    function connect(a, b, focus = false) {
      for (const [x, y] of a)
        for (const [u, v] of b) {
          const mid = (x + u) * 0.5;
          const path = {
            d:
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
          };
          shape(bonds, "path", path);
          if (focus) shape(bonds, "path", { ...path, class: "ft-charge" });
        }
    }
    function token(x, y, text, area = 1, width = 48) {
      shape(dots, "rect", {
        x: x - width / 2,
        y: y - 14,
        width,
        height: 28,
        rx: 7,
        class: "ft-block",
        "data-area": area,
      });
      shape(dots, "text", { x, y, class: "ft-token" }).textContent = text;
      return [[x, y]];
    }
    function fan(from, to, index = 0) {
      connect(from, to);
      connect([from[index % from.length]], [to[index % to.length]], true);
    }
    const depth = models[current].values[position];
    // Keep layer hit targets in the same three columns across model families.
    const align = (i, n, step = 44) => 132 + (i - (n - 1) / 2) * step;
    const hiddenWidth = [3, 5, 7][position];
    if (["itemcf", "popular", "content"].includes(current)) {
      const users = strip(66, 132, 7, 30, 0);
      const groups =
        current === "popular"
          ? ["12 人", "9 人", "6 人", "4 人", "3 人"]
          : current === "content"
            ? ["自然", "旅行", "科学"]
            : ["SKU 1", "SKU 5", "SKU 8", "SKU 9"];
      const nodes = groups.map((name, i) =>
        token(276, align(i, groups.length, 46), name, 1, 76),
      );
      for (const [i, user] of users.entries()) {
        const first = i % nodes.length;
        connect([user], nodes[first], i === 0 || i === 3);
        if (current === "itemcf" || i % 2 === 0)
          connect([user], nodes[(first + 1) % nodes.length], i === 2);
      }
      const picks = strip(500, 132, depth, 40, 2, true);
      picks.forEach((point, i) => {
        connect(nodes[i % nodes.length], [point], i < 2);
        if (current === "itemcf")
          connect(nodes[(i + 2) % nodes.length], [point], i === 2);
      });
    } else if (current === "tower") {
      const joint = token(405, 132, "·", 1, 36);
      for (const [index, y] of [64, 200].entries()) {
        const input = token(62, y, index ? "商品" : "访客", 0, 62);
        const dims = strip(186, y, 5, 22, 1);
        const embedding = strip(302, y, hiddenWidth, 16, 1, true);
        fan(input, dims, index + 1);
        fan(dims, embedding, index + 2);
        fan(embedding, joint, index + 1);
      }
      fan(joint, strip(506, 132, 4, 42, 2, true), 1);
    } else if (current === "rrf") {
      const routes = [
        ["热门", "A", "B", "C"],
        ["内容", "C", "B", "D"],
        ["协同", "B", "C", "A"],
      ];
      const scores = new Map();
      const inputs = routes.map(([label, ...keys], i) => {
        const input = token(83, align(i, 3, 76), label, 0, 68);
        keys.forEach((key, j) =>
          scores.set(key, (scores.get(key) || 0) + 1 / (61 + j)),
        );
        return input;
      });
      const sorted = [...scores].sort((a, b) => b[1] - a[1]);
      sorted.forEach(([name, score], i) => {
        const merge = token(
          281,
          align(i, 4, 54),
          name + "  " + score.toFixed(3),
          1,
          100,
        );
        routes.forEach((r, j) => {
          if (r.includes(name)) connect(inputs[j], merge, i === 0);
        });
        if (i < depth)
          connect(
            merge,
            token(497, align(i, depth, 48), "#" + (i + 1) + "  " + name, 2, 68),
            true,
          );
      });
    } else if (current === "lr") {
      const input = strip(68, 132, depth, 32, 0);
      const weighted = input.map(
        ([, y], i) => token(202, y, "w" + (i + 1), 1, 40)[0],
      );
      input.forEach((node, i) => connect([node], [weighted[i]], i % 2 === 0));
      const sum = token(337, 132, "Σ");
      const score = token(447, 132, "σ", 2, 40);
      fan(weighted, sum, 1);
      fan(sum, score);
      fan(score, strip(525, 132, 1, 0, 2, true));
    } else if (["fm", "deepfm", "dnn"].includes(current)) {
      const input = strip(61, 132, 6, 34, 0);
      const score = token(442, 132, current === "dnn" ? "σ" : "Σ", 2, 40);
      if (current !== "dnn") {
        const y = current === "fm" ? 132 : 60;
        const factors = strip(
          203,
          y,
          current === "fm" ? hiddenWidth : 4,
          24,
          1,
        );
        const interaction = token(340, y, "FM", 1, 52);
        fan(input, factors, 2);
        fan(factors, interaction, 1);
        fan(interaction, score);
      }
      if (current !== "fm") {
        const y = current === "dnn" ? 132 : 197;
        const first = strip(
          203,
          y,
          hiddenWidth,
          current === "dnn" ? 32 : 16,
          1,
        );
        const second = strip(340, y, 4, 22, 1);
        fan(input, first, 1);
        fan(first, second, 2);
        fan(second, score, 2);
      }
      fan(score, strip(524, 132, 1, 0, 2, true));
    } else if (current === "forest" || current === "isolation") {
      const root = strip(58, 132, 4, 45, 0);
      const summary = token(
        454,
        132,
        current === "forest" ? "平均" : "路径",
        2,
        54,
      );
      for (let tree = 0; tree < 3; tree++) {
        const center = align(tree, 3, 84);
        let parents = strip(153, center, 1, 0, 1);
        fan(root, parents, tree);
        for (let layer = 1; layer <= depth; layer++) {
          const count = 2 ** layer;
          const x = 153 + (layer * 234) / depth;
          const children = Array.from({ length: count }, (_, i) => {
            const y = center + ((i - (count - 1) / 2) * 72) / count;
            const point = [x, y];
            shape(dots, "circle", {
              cx: x,
              cy: y,
              r: Math.min(4.2, 28 / count),
              "data-area": 1,
              class: "ft-dot",
            });
            connect(
              [parents[Math.floor(i / 2)]],
              [point],
              i === (tree === 0 ? 0 : tree === 1 ? count / 2 : count - 1),
            );
            return point;
          });
          parents = children;
        }
        const prediction =
          tree === 0 ? 0 : tree === 1 ? parents.length / 2 : parents.length - 1;
        connect([parents[prediction]], summary, true);
      }
      fan(summary, strip(531, 132, 1, 0, 2, true));
    } else if (["diversity", "quota", "topk"].includes(current)) {
      const scores = [1, 0.91, 0.76, 0.66, 0.57];
      const groups = ["A", "A", "A", "B", "C"];
      const counts = { A: 0, B: 0, C: 0 };
      const remaining = groups.map((key, i) => ({
        key,
        name: key + (groups.slice(0, i).filter((k) => k === key).length + 1),
        i,
      }));
      const selected = [];
      const penalized = (x) =>
        scores[x.i] - (current === "diversity" ? counts[x.key] * depth : 0);
      while (remaining.length) {
        remaining.sort((a, b) => penalized(b) - penalized(a));
        const next = remaining.shift();
        if (current === "quota" && counts[next.key] >= depth) continue;
        if (current === "topk" && selected.length >= depth) break;
        counts[next.key]++;
        selected.push(next);
      }
      groups.forEach((key, i) => {
        const y = align(i, 5);
        const original = token(
          83,
          y,
          key +
            (groups.slice(0, i).filter((k) => k === key).length + 1) +
            "  " +
            scores[i].toFixed(2),
          0,
          104,
        );
        const j = selected.findIndex((r) => r.i === i);
        const target = j < 0 ? y : align(j, selected.length);
        const node = strip(284, y, 1, 0, 1);
        connect(original, node, j >= 0);
        if (j >= 0)
          connect(
            node,
            token(489, target, "#" + (j + 1) + "  " + selected[j].name, 2, 76),
            true,
          );
      });
    } else if (current === "wukong") {
      let stack = strip(72, 132, 7, 27, 0);
      for (let level = 0; level < depth; level++) {
        const x = 282 + (level - (depth - 1) / 2) * 73;
        const interactions = strip(x, 67, 4, 21, 1);
        const direct = strip(x, 197, 4, 21, 1);
        fan(stack, interactions, level + 1);
        fan(stack, direct, level + 5);
        stack = [...interactions, ...direct];
      }
      const score = token(448, 132, "σ", 2, 36);
      fan(stack, score, 2);
      fan(score, strip(525, 132, 1, 0, 2, true));
    } else if (current === "stem" || current === "hinet") {
      const multiScene = current === "hinet";
      const gates = [69, 195].map((y) => token(379, y, "Σ", 1, 34));
      const shared = multiScene ? token(167, 132, "α", 1, 36) : null;
      for (const [i, y] of [52, 132, 212].entries()) {
        const input = token(
          69,
          y,
          (multiScene ? ["首页", "共享", "详情"] : ["点击", "共享", "下单"])[i],
          0,
        );
        const experts = strip(254, y, depth, 57 / (depth - 1), 1);
        if (multiScene) {
          fan(input, shared);
          fan(shared, experts, i);
        } else fan(input, experts, i);
        for (const gate of gates) fan(experts, gate, i);
      }
      gates.forEach((gate, i) =>
        fan(gate, token(499, gate[0][1], i ? "下单" : "点击", 2)),
      );
    } else if (current === "hstu") {
      let sequence = strip(75, 132, 6, 36, 0);
      for (let level = 0; level < depth; level++) {
        const next = strip(285 + (level - (depth - 1) / 2) * 76, 132, 6, 36, 1);
        next.forEach((node, i) => connect(sequence.slice(0, i + 1), [node]));
        connect([sequence[level + 1]], [next[level + 2]], true);
        sequence = next;
      }
      fan(sequence.slice(-1), strip(502, 132, 4, 32, 2), 2);
    } else if (current === "llm4rec") {
      const input = strip(60, 132, 5, 36, 0);
      const projected = strip(174, 132, 4 + position * 2, 22, 1);
      fan(input, projected, 2);
      const llm = token(282, 132, "SmolLM2", 1, 92);
      fan(projected, llm, 2);
      const query = strip(390, 132, projected.length, 22, 1);
      fan(llm, query, 2);
      fan(query, strip(502, 132, 4, 36, 2), 2);
    } else if (current === "generative") {
      let history = strip(53, 132, 5, 36, 0);
      for (let level = 0; level < depth; level++) {
        const layer = strip(
          201 + (level - (depth - 1) / 2) * 52,
          132,
          4,
          29,
          0,
        );
        fan(history, layer, level + 1);
        history = layer;
      }
      for (let i = 0; i < 3; i++) {
        const y = 52 + i * 80;
        const group = token(373, y, "G" + (i + 1));
        const items = strip(508, y, 3, 22, 2);
        if (i === 1) {
          fan(history, group, 2);
          fan(group, items, 1);
        } else {
          connect(history, group);
          connect(group, items);
        }
      }
    }
    wire.replaceChildren(bonds, dots);
    appear(wire);
  }
  function inspect(index) {
    region = index;
    const [, name, detail] = models[current].parts[index];
    id("layer-name").textContent = name;
    id("layer-detail").textContent = detail;
    all(".ft-parts button").forEach((b, i) => press(b, index === i));
    wire.dataset.layer = index;
    appear(id("layer-name").parentElement);
  }
  function setValue(i) {
    levels[current] = i;
    all("#ft-values button").forEach((b, j) => press(b, i === j));
    if (region !== 1) inspect(1);
    diagram();
  }
  function pick(name) {
    current = name;
    const model = models[name];
    for (const b of picker) press(b, b.dataset.net === name);
    id("name").textContent = model.name;
    id("task").textContent = model.task;
    id("param-label").textContent = model.param;
    for (const [el, labels, action] of [
      [parts, model.parts.map((x) => x[0]), inspect],
      [id("values"), model.values, setValue],
    ]) {
      el.replaceChildren(
        ...labels.map((text, i) => {
          const btn = document.createElement("button");
          btn.type = "button";
          btn.textContent = text;
          btn.addEventListener("click", () => action(i));
          return btn;
        }),
      );
    }
    inspect(1);
    setValue(levels[name]);
  }
  picker.forEach((b) => b.addEventListener("click", () => pick(b.dataset.net)));
  pick(current);
  // Points and whitespace in the same layer share a generous hit area.
  function layerAt(event) {
    if (event.target.hasAttribute("data-area"))
      return Number(event.target.dataset.area);
    const rect = wire.getBoundingClientRect();
    const x = (event.clientX - rect.left) / rect.width;
    return x < 0.27 ? 0 : x > 0.755 ? 2 : 1;
  }
  wire.addEventListener("click", (event) => inspect(layerAt(event)));
  wire.addEventListener("pointermove", (event) => {
    if (event.pointerType === "mouse") wire.dataset.hover = layerAt(event);
  });
  wire.addEventListener("pointerleave", () => delete wire.dataset.hover);

  // Each execution mode retains its edits. Only compatible models are offered.
  const nodes = all(".ft-nodes button");
  const modes = all("[data-compute]");
  const branchIcons = {
    热门: nodes[0].querySelector("svg"),
    ItemCF: nodes[1].querySelector("svg"),
    双塔: document.querySelector('[data-net="tower"] svg'),
    内容: nodes[2].querySelector("svg"),
    HSTU: document.querySelector('[data-net="hstu"] svg'),
    LLM4Rec: document.querySelector('[data-net="llm4rec"] svg'),
    生成式: document.querySelector('[data-net="generative"] svg'),
  };
  const gpuModels = new Set([
    "双塔",
    "DeepFM",
    "HSTU",
    "LLM4Rec",
    "生成式",
    "WuKong",
    "STEM",
  ]);
  const board = document.querySelector(".ft-board");
  const links = id("lines"),
    options = id("options"),
    rank = id("rank");
  const narrow = matchMedia("(max-width: 680px)");
  const plans = {
    single: { choices: ["热门", "ItemCF", 24, "LR", 10], ranking: true },
    cluster: { choices: ["双塔", "ItemCF", "LR", "DeepFM", 10], ranking: true },
  };
  const recall = {
    热门: "按不同用户的正反馈人数排序，排除已经看过的内容。",
    内容: "根据读者的栏目偏好，找到同类文章。",
    ItemCF: "从共同加购记录中，找到与历史商品相似的新候选。",
    双塔: "两座塔分别编码用户和物品，按向量匹配得分召回。",
    HSTU: "结合行为顺序与时间间隔，检索下一篇可能想读的文章。",
    LLM4Rec: "用 SmolLM2 编码阅读历史，从文章库中检索候选。",
    生成式: "逐步生成分组和物品编号，只保留目录里的有效候选。",
  };
  const scoring = {
    LR: "用逻辑回归估计正反馈概率，按得分排序。",
    FM: "结合用户偏好与物品属性，学习两两特征之间的关系。",
    DNN: "用多层神经网络为候选打分，保留得分较高的物品。",
    DeepFM: "融合 FM 与深度网络的结果，兼顾低阶和高阶特征交互。",
    WuKong: "通过多层特征交互，预测候选商品的点击率。",
    STEM: "分别预测点击与下单，按配置的权重排序。需要两份标签。",
  };
  let mode = "single",
    active = 3;
  function steps() {
    const single = mode === "single";
    const {
      choices: [a, b, mixed, model, k],
    } = plans[mode];
    const cpu = single ? "CPU" : "Spark";
    const algorithms = Object.keys(recall).filter(
      (name) => !single || !gpuModels.has(name),
    );
    function branch(name, sibling) {
      return {
        stage: "召回",
        name,
        engine: gpuModels.has(name) ? "PyTorch" : cpu,
        limit: 30,
        label: "召回模型",
        choices: algorithms.filter((x) => x !== sibling),
        detail: recall[name],
      };
    }
    return [
      branch(a, b),
      branch(b, a),
      single
        ? {
            stage: "融合",
            name: "RRF 去重",
            engine: cpu,
            limit: mixed,
            label: "候选池大小",
            choices: [20, 24, 30],
            detail:
              "将同一物品在两路的倒数排名分相加，去重后保留分数最高的候选。",
          }
        : {
            stage: "粗排",
            name: mixed,
            engine: cpu,
            limit: 24,
            label: "粗排模型",
            choices: ["LR", "FM", "DNN"],
            detail: "合并两路候选并去重。" + scoring[mixed],
          },
      {
        stage: "精排",
        name: model,
        engine: gpuModels.has(model) ? "PyTorch" : cpu,
        limit: single ? mixed : 16,
        label: "精排模型",
        choices: single
          ? ["LR", "FM"]
          : ["LR", "FM", "DNN", "DeepFM", "WuKong", "STEM"],
        detail: scoring[model],
      },
      {
        stage: single ? "输出" : "重排",
        name: single ? "Top K" : "FM",
        engine: cpu,
        limit: k,
        label: "每人推荐上限",
        choices: [3, 5, 10],
        detail: "每人最多推荐 " + k + " 项，每类最多 5 项。",
      },
    ];
  }
  function drawLinks() {
    const rect = board.getBoundingClientRect();
    const boxes = nodes.map((n) => n.getBoundingClientRect());
    const vertical = narrow.matches;
    links.replaceChildren();
    const edges = plans[mode].ranking
      ? [
          [0, 2],
          [1, 2],
          [2, 3],
          [3, 4],
        ]
      : [
          [0, 2],
          [1, 2],
          [2, 4],
        ];
    for (const [from, to] of edges) {
      const a = boxes[from],
        b = boxes[to];
      const x = a.right - rect.left - (vertical ? a.width / 2 : 0);
      const y = a.bottom - rect.top - (vertical ? 0 : a.height / 2);
      const u = b.left - rect.left + (vertical ? b.width / 2 : 0);
      const v = b.top - rect.top + (vertical ? 0 : b.height / 2);
      const controls = vertical
        ? [x, (y + v) / 2, u, (y + v) / 2]
        : [(x + u) / 2, y, (x + u) / 2, v];
      const d =
        "M" + x + " " + y + " C" + controls.join(" ") + " " + u + " " + v;
      const group = shape(links, "g", { "data-from": from, "data-to": to });
      shape(group, "path", { d });
      shape(group, "path", { d, class: "ft-trace", pathLength: "100" });
      for (const [cx, cy] of [
        [x, y],
        [u, v],
      ])
        shape(group, "circle", { cx, cy, r: 3 });
    }
    light();
  }
  function light(index = active) {
    for (const g of links.children) {
      const { from, to } = g.dataset;
      g.classList.toggle(
        "ft-selected",
        Number(to) === index || Number(from) === index,
      );
    }
  }
  function renderSteps() {
    const { ranking, choices } = plans[mode];
    const data = steps();
    modes.forEach((b) => press(b, b.dataset.compute === mode));
    rank.setAttribute("aria-checked", String(ranking));
    board.classList.toggle("ft-short", !ranking);
    nodes[3].hidden = !ranking;
    const location =
      mode === "single"
        ? "由运行 ReadyRec 的主机计算，可以是个人电脑或远程服务器。"
        : data.some((step, i) => step.engine === "PyTorch" && !nodes[i].hidden)
          ? "Spark 处理数据，PyTorch 节点使用已授权的远程 GPU。"
          : "各节点由 Spark 执行，可分别设置核数、内存和执行器数量。";
    if (id("location").textContent !== location)
      id("location").textContent = location;
    data.forEach(({ stage, name, engine, limit }, i) => {
      const n = nodes[i];
      press(n, active === i);
      if (i < 2)
        n.querySelector("svg").replaceWith(branchIcons[name].cloneNode(true));
      n.querySelector("span").textContent = stage;
      n.querySelector("b").textContent = name;
      n.querySelector("small").textContent = engine;
      n.dataset.limit = limit;
      n.setAttribute(
        "aria-label",
        stage + " · " + name + " · " + engine + " · 每人最多 " + limit + " 项",
      );
    });
    const step = data[active];
    id("limit").textContent = step.limit;
    id("node-title").textContent = step.label;
    id("node-copy").textContent = step.detail;
    options.setAttribute("aria-label", step.label);
    options.replaceChildren(
      ...step.choices.map((value, i) => {
        const button = document.createElement("button");
        button.type = "button";
        button.textContent = value;
        press(button, choices[active] === value);
        button.addEventListener("click", () => {
          if (choices[active] === value) return;
          choices[active] = value;
          renderSteps();
          options.children[i].focus({ preventScroll: true });
          appear(nodes[active].querySelector("b"));
        });
        return button;
      }),
    );
    appear(document.querySelector(".ft-result"));
    drawLinks();
  }
  modes.forEach((b) =>
    b.addEventListener("click", () => {
      mode = b.dataset.compute;
      if (active === 3 && !plans[mode].ranking) active = 2;
      renderSteps();
      appear(board);
    }),
  );
  rank.addEventListener("click", () => {
    const plan = plans[mode];
    plan.ranking = !plan.ranking;
    active = plan.ranking ? 3 : 2;
    renderSteps();
    appear(board);
  });
  nodes.forEach((node, i) => {
    node.addEventListener("pointerenter", (e) => {
      if (e.pointerType === "mouse") light(i);
    });
    node.addEventListener("pointerleave", () => light());
    node.addEventListener("click", () => {
      active = i;
      renderSteps();
    });
  });
  if ("ResizeObserver" in window) new ResizeObserver(drawLinks).observe(board);
  else window.addEventListener("resize", drawLinks);
  narrow.addEventListener("change", drawLinks);
  renderSteps();

  if ("IntersectionObserver" in window) {
    const observer = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        const el = entry.target;
        el.classList.toggle("ft-visible", entry.isIntersecting);
      }
    });
    observer.observe(board);
    observer.observe(wire);
  }
})();
