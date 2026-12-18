(() => {
  const panel = document.querySelector(".rrs-sources");
  if (!panel) return;

  const find = (selector) => panel.querySelector(selector);
  const categories = [...panel.querySelectorAll("[data-rrs-pick]")];
  const branches = [...panel.querySelectorAll("[data-rrs-kind]")];
  const providers = [...panel.querySelectorAll(".rrs-marks button")];
  const tunnel = find(".rrs-tunnel");
  const label = find(".rrs-name");
  const description = find(".rrs-description");
  const step = find(".rrs-gate span");
  const glyph = find(".rrs-glyph");
  const reduced = window.matchMedia("(prefers-reduced-motion: reduce)");
  const chosen = new Map();
  let current = find('.rrs-marks [aria-pressed="true"]');
  const routes = {
    database: [
      "直接连接",
      "M3 8h17m-4-4 4 4-4 4M21 16H4m4-4-4 4 4 4",
      "先测试连接，查看表结构。选好字段并确认后，再将数据导入项目。",
    ],
    cloud: [
      "TLS 连接",
      "M12 2 4 6v6c0 5 6 9 8 10 2-1 8-5 8-10V6zM9 12l2 2 4-4",
      "使用 MySQL 或 PostgreSQL 连接云实例，核验服务端证书。",
    ],
    ssh: [
      "SSH 转发",
      "M4 4h16v16H4zM8 9l3 3-3 3m5 0h3",
      "经已配置的 SSH 跳板机转发，仍使用数据库账号读取表。",
    ],
    local: [
      "本地读取",
      "M4 4h16v16H4zM4 10h16M10 10v10",
      "选择 CSV、TSV 或 TXT 文件，核对表头与数据类型。",
    ],
    excel: [
      "选择工作表",
      "M4 4h16v16H4zM4 10h16M10 10v10M4 15h16",
      "从 Excel 工作簿中选取工作表，预览并确认导入。",
    ],
    object: [
      "临时链接",
      "M10 13a5 5 0 0 0 7 .5l3-3a5 5 0 0 0-7-7l-2 2M14 11a5 5 0 0 0-7-.5l-3 3a5 5 0 0 0 7 7l2-2",
      "通过临时授权链接读取一个 CSV、TSV 或 TXT 文件。",
    ],
    warehouse: [
      "只读导入",
      "M3 6q9-6 18 0v12q-9 6-18 0zM3 6q9 6 18 0M3 12q9 6 18 0",
      "授权后分页读取小表的指定字段，无需提交查询作业。",
    ],
    hive: [
      "分区读取",
      "m12 3 10 5-10 5L2 8zM2 12l10 5 10-5M2 16l10 5 10-5",
      "选择已授权的表、分区和字段，核对样本后保存到项目。",
    ],
  };

  // Keep the logo buttons stationary. When the active one has neighbours on
  // its right, lead the route between the rows instead of through those logos.
  function connect() {
    const area = find(".rrs-in").getBoundingClientRect();
    if (!area.width) return;
    const scale = 212 / area.width;
    const source = current.getBoundingClientRect();
    branches.forEach((branch, i) => {
      const row = i * 50 + 25;
      let y = row;
      let start = "M0 " + row;
      if (branch.contains(current)) {
        if (current.nextElementSibling) {
          const x = (source.left + source.width / 2 - area.left) * scale;
          const direction = i === 0 || i === 3 ? 1 : -1;
          y += direction * 25;
          start = `M${x} ${row} v${direction * 17} Q${x} ${y} ${x + 8 * scale} ${y} H0`;
        } else start = `M${(source.right - area.left) * scale} ${row}`;
      }
      for (const line of branch.querySelectorAll(".rrs-in path"))
        line.setAttribute("d", start + " C110 " + y + " 98 150 212 150");
    });
  }

  function display(button) {
    const branch = button.closest("[data-rrs-kind]");
    const kind = branch.dataset.rrsKind;
    const name = button.getAttribute("aria-label");
    const sql = kind === "database" || kind === "cloud";
    const ssh = sql && tunnel.getAttribute("aria-checked") === "true";
    const [path, icon, detail] =
      routes[ssh ? "ssh" : name === "Excel" ? "excel" : kind];
    current = button;
    chosen.set(kind, button);
    for (const option of categories)
      option.setAttribute(
        "aria-pressed",
        String(option.dataset.rrsPick === kind),
      );
    for (const group of branches)
      group.toggleAttribute("data-rrs-current", group === branch);
    for (const option of providers)
      option.setAttribute("aria-pressed", String(option === button));
    label.textContent = name;
    step.textContent = path;
    glyph.setAttribute("d", icon);
    tunnel.hidden = !sql;
    description.textContent = detail;
    connect();
    find(".rrs-live").textContent =
      name + "，" + path + "，项目快照。" + detail;
    if (reduced.matches) return;
    for (const target of [label, description, find(".rrs-gate svg")]) {
      target.getAnimations().forEach((animation) => animation.cancel());
      target.animate(
        [
          { opacity: 0.4, transform: "translateY(4px)" },
          { opacity: 1, transform: "none" },
        ],
        { duration: 230, easing: "ease-out" },
      );
    }
  }

  connect();
  if ("ResizeObserver" in window)
    new ResizeObserver(connect).observe(find(".rrs-map"));
  else window.addEventListener("resize", connect);
  for (const category of categories)
    category.addEventListener("click", () => {
      const kind = category.dataset.rrsPick;
      display(
        chosen.get(kind) ||
          find('[data-rrs-kind="' + kind + '"] button:last-child'),
      );
    });
  for (const provider of providers)
    provider.addEventListener("click", () => display(provider));
  tunnel.addEventListener("click", () => {
    tunnel.setAttribute(
      "aria-checked",
      String(tunnel.getAttribute("aria-checked") !== "true"),
    );
    display(current);
  });
  for (const options of [categories, providers]) {
    for (const [i, button] of options.entries()) {
      button.addEventListener("keydown", (event) => {
        const index = {
          ArrowRight: (i + 1) % options.length,
          ArrowLeft: (i - 1 + options.length) % options.length,
          Home: 0,
          End: options.length - 1,
        }[event.key];
        if (index === undefined) return;
        event.preventDefault();
        options[index].focus();
        options[index].click();
      });
    }
  }
  if ("IntersectionObserver" in window) {
    const observer = new IntersectionObserver(([entry]) =>
      panel.toggleAttribute("data-rrs-paused", !entry.isIntersecting),
    );
    observer.observe(panel);
  }
})();
