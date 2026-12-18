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
    "50d9b297dde6597d32d07d059c2df84c1ba9675d17286b4245cdf4413ee0a05f",
  "public/docs/experiments.md":
    "64f30f2ac39a1e17ae8c46b839dbd75e59f071024279ad064877edd68bb98caa",
  "public/docs/serving.md":
    "106e117b82b8304f4e5afe484dac196ab0d39d1b9a69cf90852c03d43fd20598",
  "src/screens/01.png":
    "6c1b5d0619c3e54505951a1eec5ef3e6922a24b0ebe598cc678b5e37d4d9c367",
  "src/screens/02.png":
    "628b147e4aedbd17c1864114311f71b9fa70c6dd82232a9693c28a06f3a9ff0b",
  "src/screens/03.png":
    "0987ab213864f55668735a3d4c08005ee127669d250c802bacf49146452f8000",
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
for (const id of ["01", "02", "03"]) {
  const screenshot = read("src/screens/" + id + ".png");
  if (
    screenshot.readUInt32BE(16) !== 1440 ||
    screenshot.readUInt32BE(20) !== 936
  )
    throw new Error("工作台预览图尺寸应为 1440 × 936：" + id);
  emit("public/assets/studio-" + id + ".png", screenshot);
}
const brand = read("src/ReadyRec.svg").toString().trim();
const page = read("src/index.html")
  .toString()
  .replaceAll("{{brand}}", () => brand)
  .replace("{{films}}", () => read("src/films.svg").toString())
  .replace(/{{([a-z0-9-]+)}}/g, icon);
if (page.includes("{{")) throw new Error("未处理的模板变量");
emit("public/index.html", page);
emit("design/ReadyRec-v3.html", pack());
console.log(
  checking ? "已核对官网、文档、视觉资源与离线版本" : "已生成官网与离线版本",
);
