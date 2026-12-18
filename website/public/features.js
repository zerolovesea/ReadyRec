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
    wukong: {
      name: "WuKong",
      task: "点击率预估",
      param: "交互层数",
      values: [1, 2, 4],
      parts: [
        ["特征", "观众和影片", "把观众、影片、类别和数值特征分别编码。"],
        [
          "特征交互",
          "交互与压缩并行",
          "一条分支学习特征组合，另一条压缩原始信息。叠加多层，捕捉更复杂的偏好。",
        ],
        [
          "点击率",
          "谁会点开这部电影？",
          "用曝光与点击标签训练，为每部候选影片估计点击概率。",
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
          "点开与看完",
          "同一次曝光关联两份标签，分别学习点击与完播。",
        ],
        [
          "专家门控",
          "共享信息，分别学习",
          "每个目标选择共享专家和任务专家的输出。借用另一任务的表示时，阻断反向梯度。",
        ],
        [
          "两路评分",
          "兼顾点击和完播",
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
          "在当前入口的候选范围内，综合两项预测选出影片。",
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
          "按时间读入观影记录",
          "每个位置只能看到当前和更早的行为。",
        ],
        [
          "时序交互",
          "识别兴趣的变化",
          "相对位置和时间间隔影响每次行为的权重。门控单元决定保留哪些兴趣。",
        ],
        [
          "下一项",
          "接下来想看什么？",
          "用最近一次有效行为的表示和上下文，在目录中检索未看过的影片。",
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
          "把观影记录变成提示",
          "将上下文和影片向量投影为语言模型可以读取的连续输入。",
        ],
        [
          "冻结语言模型",
          "训练连接两端的映射",
          "保留 SmolLM2 的预训练权重，学习如何把行为送入模型，再把输出映射回影片向量空间。",
        ],
        [
          "向量检索",
          "只从已有目录中选片",
          "比较观众和候选影片的向量相似度，返回匹配的物品编号。",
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
          "用因果注意力将已知的观影记录编码为兴趣向量。",
        ],
        [
          "分组码",
          "先选分组，再选影片",
          "先预测分组，再在组内预测具体影片。只沿训练目录中有效的路径解码。",
        ],
        [
          "物品码",
          "还原影片编号",
          "按两步的联合概率对路径排序。过滤已看过的影片，输出候选名单。",
        ],
      ],
    },
  };
  const wire = id("wires"),
    picker = all("[data-net]"),
    parts = document.querySelector(".ft-parts");
  let current = "wukong",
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
    if (current === "wukong") {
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
          (multiScene ? ["首页", "共享", "详情"] : ["点击", "共享", "完播"])[i],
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
        fan(gate, token(499, gate[0][1], i ? "完播" : "点击", 2)),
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
    } else {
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
    内容: nodes[2].querySelector("svg"),
    HSTU: document.querySelector('[data-net="hstu"] svg'),
    LLM4Rec: document.querySelector('[data-net="llm4rec"] svg'),
    生成式: document.querySelector('[data-net="generative"] svg'),
  };
  const gpuModels = new Set(["HSTU", "LLM4Rec", "生成式", "WuKong", "STEM"]);
  const board = document.querySelector(".ft-board");
  const links = id("lines"),
    options = id("options"),
    rank = id("rank");
  const narrow = matchMedia("(max-width: 680px)");
  const plans = {
    single: { choices: ["热门", "ItemCF", 24, "LR", 10], ranking: true },
    cluster: { choices: ["HSTU", "生成式", "LR", "WuKong", 10], ranking: true },
  };
  const recall = {
    热门: "按喜欢每部影片的观众人数排序，过滤已经看过的电影。",
    内容: "根据观众喜欢的电影类型，找出同类影片。",
    ItemCF: "从其他观众的共同喜好中，发现与已看影片相似的电影。",
    HSTU: "结合行为顺序与时间间隔，检索下一部可能想看的影片。",
    LLM4Rec: "用预置的 SmolLM2 编码观影历史，检索相似影片。",
    生成式: "逐步生成分组和影片编号，只保留目录里的有效候选。",
  };
  const scoring = {
    LR: "用逻辑回归估计观众喜欢每部影片的概率，按得分排序。",
    FM: "结合观众偏好与影片属性，学习两两特征之间的关系。",
    DNN: "用多层神经网络为候选影片打分，保留得分更高的影片。",
    WuKong: "通过多层特征交互，为每一部候选影片打分。",
    STEM: "分别预测两项目标，按配置的权重排序。需要两份标签。",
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
        engine: gpuModels.has(model) ? "PyTorch" : cpu,
        limit: single ? mixed : 16,
        label: "精排模型",
        choices: single ? ["LR", "FM"] : ["LR", "DNN", "WuKong", "STEM"],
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
