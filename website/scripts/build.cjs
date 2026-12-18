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

// These public guides and simulated screen captures are reviewed together.
// The site must never collect material from the application's documentation or workspace.
const reviewed = {
  "public/docs/data.md":
    "69fe78b9d89d8c379e97276e19b1a34cdb1d5e770cc4e648de752cb3c9558d41",
  "public/docs/experiments.md":
    "32257ee9a83ea3de7afc571ca6988f1729b54f51a578b0d91ac66421432c3dbd",
  "public/docs/serving.md":
    "e84bdcb04a8e0832fe26260ab3606e74f2d06d740a46d175bea77f764ad418ad",
  "src/screens/01.png":
    "0f4a718b1128f36a024650efe0b83a6194f966ac86427990040893d9db374800",
  "src/screens/02.png":
    "c799635f4a710d2ecf6f3f760047a6bd028fda52c31c20dce03c5355ef391276",
  "src/screens/03.png":
    "7ab368fd2455b755603850be6a2b0793850a101176a3a9235641919c48b97eb9",
  "src/screens/04.png":
    "2159a29b78ba2ed15b334bd5fc36b3bd07e1d6e81bb389a28b46a0c2d8a8fe65",
  "src/screens/05.png":
    "b66da38132e5aa33de030022a8c1e88ce376b5f093a270d6fb1b065706fcfd64",
  "src/screens/06.png":
    "d29d606ec9e030895e223ec14fd623ef4ae98b052e19844af141243bea2422fa",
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
for (const id of ["01", "02", "03", "04", "05", "06"]) {
  const screenshot = read("src/screens/" + id + ".png");
  if (
    screenshot.readUInt32BE(16) !== 1440 ||
    screenshot.readUInt32BE(20) !== 936
  )
    throw new Error("工作台截图尺寸应为 1440 × 936：" + id);
  emit("public/assets/studio-" + id + ".png", screenshot);
}
const brand = read("src/ReadyRec.svg").toString().trim();
const page = read("src/index.html")
  .toString()
  .replace("{{sources}}", () => read("src/sources.html").toString())
  .replace("{{example}}", () => read("src/example.html").toString())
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
