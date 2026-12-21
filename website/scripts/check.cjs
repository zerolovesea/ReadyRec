const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const { files, verifyFile } = require("./pages.cjs");
const root = join(__dirname, "..");
const read = (file) => readFileSync(join(root, file), "utf8");
const index = read("public/index.html");
const offline = read("design/ReadyRec-v3.html");
const ids = [...index.matchAll(/ id="([^"]+)"/g)].map((match) => match[1]);
assert.equal(ids.length, new Set(ids).size);
for (const [, id] of index.matchAll(
  /(?:aria-controls|aria-labelledby|aria-describedby|data-next)="([^"]+)"/g,
)) {
  assert(ids.includes(id), "未知控件 " + id);
}
assert(
  !/data-stage=|rrs-tunnel|经\s*SSH/i.test(index + read("public/sources.js")),
);
for (const [, id] of index.matchAll(/url\(#([\w-]+)\)/g)) {
  assert(ids.includes(id), "未知 SVG 资源 " + id);
}
for (const [tag] of index.matchAll(/<button\b[^>]*>/g)) {
  assert.equal(tag.split('"').length % 2, 1, "按钮属性引号不匹配 " + tag);
}
assert(!index.includes("<dialog"), "启动与预览应在页面内完成");
assert(
  !/打开工作台|打开团队站点|href="#launch"|data-template=|纯 Spark|Spark \+ PyTorch/.test(
    index,
  ),
);
assert(index.includes('src="assets/ScrollTrigger.min.js"'));
assert(offline.includes("gsap.registerPlugin(ScrollTrigger)"));
assert(offline.includes(read("public/signal.js")), "离线版缺少点线动画");
const scripts = [
  "motion.js",
  "signal.js",
  "sources.js",
  "features.js",
  "films.js",
  "scenarios.js",
  "objectives.js",
  "tasks.js",
  "resource.js",
  "studio.js",
  "example.js",
];
for (const file of scripts)
  assert(offline.includes(read("public/" + file)), file);
assert(
  !/从行为数据到个性化推荐|工作台预览|模拟数据|模拟演示|放大查看|还原大小|播放推理|lucide-play\b|lucide-pause\b/.test(
    index + scripts.map((file) => read("public/" + file)).join("\n"),
  ),
);
assert.deepEqual(
  [...index.matchAll(/data-net="([^"]+)"/g)].map((m) => m[1]),
  [
    "itemcf",
    "popular",
    "content",
    "tower",
    "hstu",
    "llm4rec",
    "generative",
    "rrf",
    "lr",
    "fm",
    "dnn",
    "deepfm",
    "wukong",
    "stem",
    "hinet",
    "diversity",
    "quota",
    "topk",
    "forest",
    "isolation",
  ],
);
assert(
  index.includes('data-compute="single"') &&
    index.includes('data-compute="cluster"'),
);
assert(ids.includes("ft-options") && ids.includes("ft-rank"));
const studio = read("src/studio.html");
require("../public/films.js");
require("../public/scenarios.js");
for (const item of globalThis.ReadyRecScenarios.shop.items) {
  assert(ids.includes("product-" + item.id), "缺少商品插画 " + item.id);
}
assert.deepEqual(
  [...index.matchAll(/data-scene="([^"]+)"/g)].map((m) => m[1]),
  ["shop", "reading", "film"],
);
assert(studio.includes("阅读平台") && index.includes("独立站商品推荐"));
assert(
  !/电影|影片|片单|观众|观影/.test(
    studio + read("src/example.html") + read("public/features.js"),
  ),
);

assert.deepEqual(
  [...index.matchAll(/data-goal="([^"]+)"/g)].map((m) => m[1]),
  [
    "strategy",
    "recommendation",
    "classification",
    "regression",
    "clustering",
    "anomaly",
    "selection",
  ],
);
assert.equal(studio.match(/role="tabpanel"/g)?.length, 8);
assert(!/<(?:img|video|iframe)\b|\.(?:gif|webp|png)\b/i.test(studio));
assert(
  !/<a\s[^>]*href="#/.test(index.split("<main")[1].split("</main>")[0]),
  "功能区不应包含页内跳转按钮",
);
assert(!index.includes("assets/studio-0"));
const repository = "https://github.com/zerolovesea/ReadyRec";
const external = new Set([
  repository,
  "https://pypi.org/project/readyrec/",
  repository + "/blob/main/docs/studio/install.md",
  repository + "/blob/main/docs/studio/connections.md",
  "https://grouplens.org/datasets/movielens/100k/",
  "https://files.grouplens.org/datasets/movielens/ml-100k/README",
  "https://gsap.com/standard-license/",
]);
assert(index.includes('href="' + repository + '"'));
assert(!/<base\b/i.test(index));
const linked = new Set(["index.html"]);
function resource(path) {
  assert(files.includes(path), "静态文件不在发布清单中 " + path);
  for (const base of [
    "https://example.org/",
    "https://example.org/ReadyRec/",
  ]) {
    assert.equal(new URL(path, base).href, base + path, "请使用站内相对路径");
  }
  linked.add(path);
}
for (const [, kind, path] of index.matchAll(/(?:\s)(href|src)="([^"]+)"/g)) {
  if (kind === "href" && path.startsWith("#"))
    assert(ids.includes(path.slice(1)));
  else if (kind !== "href" || !external.has(path)) resource(path);
}
for (const [, path] of read("public/ui.css").matchAll(
  /url\(["']?([^"')]+)["']?\)/g,
))
  resource(path);
assert.deepEqual(linked, new Set(files), "发布清单含未引用资源");
for (const file of files) {
  verifyFile(file);
  if (!/\.(?:svg|html|md|js|css)$/.test(file)) continue;
  const text = read("public/" + file);
  assert(
    !/(?:file:\/\/|\/(?:Users|home|Volumes|private|tmp)\/|-----BEGIN [^\n]*PRIVATE KEY-----|sourceMappingURL=)/i.test(
      text,
    ),
    "包含本地路径、私钥或调试引用 " + file,
  );
  if (file.endsWith(".md")) {
    for (const [, href] of text.matchAll(/\]\(([^)]+)\)/g))
      assert(external.has(href), "未知文档链接 " + href);
  }
}
assert(
  !/<(?:script|link|img) [^>]*(?:src|href)="(?!data:)/.test(offline),
  "离线版本仍依赖外部资源",
);
assert(
  !/(?:fetch\(|XMLHttpRequest|WebSocket|sendBeacon|127\.0\.0\.1|localhost)/.test(
    index + scripts.map((file) => read("public/" + file)).join("\n"),
  ),
);
const commands = [
  ...index.matchAll(
    /<div class="row command">[\s\S]*?<code[^>]*>([^<]+)<\/code>\s*<button class="swap"/g,
  ),
];
assert.deepEqual(
  commands.map((match) => match[1]),
  [
    "python3 -m venv .venv\n. .venv/bin/activate\npip install readyrec\nreadyrec",
    "uv tool install readyrec\nreadyrec",
    "docker compose up --build -d --wait\ndocker compose exec -T studio readyrec -url",
    "scripts/start-studio.command",
  ],
  "请核对安装命令和复制按钮",
);
for (const command of [
  "uvx readyrec",
  "readyrec --help",
  "readyrec version",
  "readyrec studio",
  "readyrec serve",
  "readyrec backup",
  "readyrec restore",
]) {
  assert(index.includes("<code>" + command + "</code>"), "缺少命令 " + command);
}
for (const source of [
  "PostgreSQL",
  "ClickHouse",
  "DuckDB",
  "Flink SQL Gateway",
]) {
  assert(index.includes(source), "缺少数据源说明 " + source);
}
console.log("静态资源、启动命令、控件引用与离线封装检查通过");
