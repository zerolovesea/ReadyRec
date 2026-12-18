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
    tower: {
      name: "双塔召回",
      task: "向量召回",
      param: "第一层宽度",
      values: [32, 64, 128],
      parts: [
        [
          "输入",
          "历史与目录",
          "一侧读取观众的历史偏好，另一侧读取影片和类型。",
        ],
        [
          "双塔网络",
          "两座塔，各自编码",
          "两座塔把观众和影片映射到同一向量空间。增加宽度能容纳更多特征，也会增加计算量。",
        ],
        [
          "匹配",
          "按相似度召回",
          "将两侧的向量归一化，再计算点积。得分越高，影片与观众兴趣越接近。",
        ],
      ],
    },
    fm: {
      name: "DeepFM",
      task: "候选排序",
      param: "隐藏层数",
      values: [1, 2, 3],
      parts: [
        [
          "输入",
          "共享特征",
          "把影片类型、观众偏好和历史评分等字段转成向量，供不同分支使用。",
        ],
        [
          "特征交互",
          "从单个字段到组合偏好",
          "线性分支看单个字段，FM 分支学习两两组合，深层网络捕捉更复杂的偏好。",
        ],
        [
          "打分",
          "合并三路信号",
          "汇总三路输出，给候选影片打分，决定哪些影片排在前面。",
        ],
      ],
    },
    forest: {
      name: "随机森林分类",
      task: "二分类",
      param: "决策树数量",
      values: [3, 5, 7],
      parts: [
        [
          "样本",
          "多份训练样本",
          "每棵树从样本中抽取一部分数据，学习不同的判断依据。",
        ],
        [
          "决策树",
          "多棵树分别判断",
          "每棵树都能沿不同的特征分支做判断。例如，用观影次数和完播率预测观众是否会喜欢一部电影。",
        ],
        [
          "分类",
          "汇总预测概率",
          "汇总各棵树的正类概率，再按分类阈值得到最终判断。",
        ],
      ],
    },
  };
  const wire = id("wires"),
    picker = all("[data-net]"),
    parts = document.querySelector(".ft-parts");
  let current = "tower",
    region = 1;
  const levels = { tower: 1, fm: 1, forest: 1 };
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
    const out = strip(485, 132, 1, 0, 2, true);
    if (current === "tower") {
      for (const cy of [72, 192]) {
        const a = strip(85, cy, 4, 21, 0),
          b = strip(212, cy, 4 + position * 2, position === 2 ? 12 : 16, 1),
          c = strip(345, cy, 4, 20, 1);
        connect(a, b);
        connect(b, c);
        connect(c, out);
        connect(a.slice(1, 2), b.slice(2, 3), true);
        connect(b.slice(2, 3), c.slice(1, 2), true);
        connect(c.slice(1, 2), out, true);
      }
    } else if (current === "fm") {
      const input = strip(85, 132, 7, 24, 0),
        lin = strip(282, 42, 1, 0, 1),
        pairs = strip(282, 115, 4, 15, 1);
      for (const branch of [lin, pairs]) {
        connect(input, branch);
        connect(branch, out);
      }
      let stack = input;
      for (let i = 0; i <= position; i++) {
        const layer = strip(282 + (i - position / 2) * 86, 205, 5 - i, 17, 1);
        connect(stack, layer);
        connect(stack.slice(-1), layer.slice(-1), true);
        stack = layer;
      }
      connect(stack, out);
      connect(stack.slice(-1), out, true);
    } else {
      const trees = models.forest.values[position];
      for (let i = 0; i < trees; i++) {
        const cy = 132 + ((i - (trees - 1) / 2) * 224) / trees;
        const root = strip(85, cy, 1, 0, 0),
          split = strip(204, cy, 2, 114 / trees, 1),
          leaves = strip(303, cy, 4, 48 / trees, 1),
          score = strip(385, cy, 1, 0, 1);
        connect(root, split);
        connect([split[0]], leaves.slice(0, 2));
        connect([split[1]], leaves.slice(2));
        connect(leaves, score);
        connect(score, out);
        if (i === Math.floor(trees / 2)) connect(score, out, true);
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
    内容: document.querySelector('[data-net="fm"] svg'),
    双塔: document.querySelector('[data-net="tower"] svg'),
  };
  const board = document.querySelector(".ft-board");
  const links = id("lines"),
    options = id("options"),
    rank = id("rank");
  const narrow = matchMedia("(max-width: 680px)");
  const plans = {
    single: { choices: ["热门", "ItemCF", 24, "LR", 10], ranking: true },
    cluster: { choices: ["热门", "双塔", "LR", "DeepFM", 10], ranking: true },
  };
  const recall = {
    热门: "按喜欢每部影片的观众人数排序，过滤已经看过的电影。",
    内容: "根据观众喜欢的电影类型，找出同类影片。",
    ItemCF: "从其他观众的共同喜好中，发现与已看影片相似的电影。",
    双塔: "在已登记的 GPU 服务器上分别编码观众和影片，按相似度召回。",
  };
  const scoring = {
    LR: "用逻辑回归估计观众喜欢每部影片的概率，按得分排序。",
    FM: "结合观众偏好与影片属性，学习两两特征之间的关系。",
    DNN: "用多层神经网络为候选影片打分，保留得分更高的影片。",
    DeepFM: "在远程 GPU 上结合二阶特征交互和深层网络，重新为候选影片打分。",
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
      (name) => !single || name !== "双塔",
    );
    function branch(name, sibling) {
      return {
        stage: "召回",
        name,
        engine: name === "双塔" ? "PyTorch" : cpu,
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
            name: "去重",
            engine: cpu,
            limit: mixed,
            label: "候选池大小",
            choices: [20, 24, 30],
            detail:
              "合并两路片单，按影片在各路的名次计算综合得分。同一部电影只保留一次。",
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
        engine: model === "DeepFM" ? "PyTorch" : cpu,
        limit: single ? mixed : 16,
        label: "精排模型",
        choices: single ? ["LR", "FM"] : ["LR", "FM", "DNN", "DeepFM"],
        detail: scoring[model],
      },
      {
        stage: single ? "输出" : "重排",
        name: single ? "Top K" : "FM",
        engine: cpu,
        limit: k,
        label: "每人推荐上限",
        choices: [3, 5, 10],
        detail:
          "每位观众最多收到 " +
          k +
          " 部电影。同一类型最多保留 5 部，给其他类型留出位置。",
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
        stage + " · " + name + " · " + engine + " · 每人最多 " + limit + " 部",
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
