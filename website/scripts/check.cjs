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
for (const [, name] of index.matchAll(/data-stage="([^"]+)"/g)) {
  assert(ids.includes(name + "-tab") && ids.includes(name + "-screen"), name);
}
for (const [, id] of index.matchAll(/url\(#([\w-]+)\)/g)) {
  assert(ids.includes(id), "未知 SVG 资源 " + id);
}
for (const [tag] of index.matchAll(/<button\b[^>]*>/g)) {
  assert.equal(tag.split('"').length % 2, 1, "按钮属性引号不匹配 " + tag);
}
assert(!index.includes("<dialog"), "启动与预览应在页面内完成");
assert(index.includes('href="#launch"') && ids.includes("team-form"));
assert(index.includes('src="assets/ScrollTrigger.min.js"'));
assert(offline.includes("gsap.registerPlugin(ScrollTrigger)"));
assert(offline.includes(read("public/signal.js")), "离线版缺少点线动画");
const repository = "https://github.com/zerolovesea/ReadyRec";
const external = new Set([
  repository,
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
    index + read("public/motion.js") + read("public/signal.js"),
  ),
);
assert(index.includes("scripts/start-studio.command"));
console.log("静态资源、启动命令、控件引用与离线封装检查通过");
