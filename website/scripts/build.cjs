const { mkdirSync, readFileSync, writeFileSync } = require("node:fs");
const { join, dirname } = require("node:path");
const { createHash } = require("node:crypto");
const { pack } = require("./pack.cjs");

const root = join(__dirname, "..");
const read = (file) => readFileSync(join(root, file));
const checking = process.argv.includes("--check");
function emit(file, content) {
  const target = join(root, file);
  if (checking) {
    if (!read(file).equals(Buffer.from(content)))
      throw new Error("请重新生成 " + file);
    return;
  }
  mkdirSync(dirname(target), { recursive: true });
  writeFileSync(target, content);
}

function icon(_, name) {
  const source = read(
    "node_modules/lucide-static/icons/" + name + ".svg",
  ).toString();
  return source
    .slice(source.indexOf("<svg"))
    .trim()
    .replace("<svg", '<svg aria-hidden="true" focusable="false"')
    .replace('stroke-width="2"', 'stroke-width="1.6"')
    .replace(/\s+/g, " ");
}

// These public guides are reviewed before publication.
// The site must never collect material from the application's documentation or workspace.
const reviewed = {
  "public/docs/data.md":
    "70476443a005e0f34b723fb80242e7d63c2c35849169a1646fa704f83142dded",
  "public/docs/experiments.md":
    "03fdd4277d1c2907aaa306c13ce3b03846ed9cdc29f9fa8cebbd9ca0ce3cba0e",
  "public/docs/serving.md":
    "061aa7b76230114d164835f2a06171d2e4bfd6ed15465804c7477d8059ae2a71",
};
for (const [file, hash] of Object.entries(reviewed)) {
  if (createHash("sha256").update(read(file)).digest("hex") !== hash) {
    throw new Error("请先检查公开范围，再更新文件摘要：" + file);
  }
}

const font = "node_modules/@fontsource-variable/instrument-sans/";
emit(
  "public/assets/IS.woff2",
  read(font + "files/instrument-sans-latin-wght-normal.woff2"),
);
emit("public/assets/IS-LICENSE.txt", read(font + "LICENSE"));
const brand = read("src/ReadyRec.svg").toString().trim();
const page = read("src/index.html")
  .toString()
  .replace("{{sources}}", () => read("src/sources.html").toString())
  .replace("{{example}}", () => read("src/example.html").toString())
  .replace("{{studio}}", () => read("src/studio.html").toString())
  .replace("{{tasks}}", () => read("src/tasks.html").toString())
  .replace("{{resource}}", () => read("src/resource.html").toString())
  .replace("{{explore}}", () => read("src/explore.html").toString())
  .replaceAll("{{brand}}", () => brand)
  .replace("{{films}}", () => read("src/films.svg").toString())
  .replace(/{{([a-z0-9-]+)}}/g, icon);
if (page.includes("{{")) throw new Error("未处理的模板变量");
emit("public/index.html", page);
emit("design/ReadyRec-v3.html", pack());
console.log(
  checking ? "已核对官网、文档、视觉资源与离线版本" : "已生成官网与离线版本",
);
