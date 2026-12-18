const assert = require("node:assert/strict");
const fs = require("node:fs");
const { join, dirname } = require("node:path");

const root = join(__dirname, "..");
const publicDir = join(root, "public");

// Only these resources can enter the artifact, even if public/ contains old files.
const files = [
  "index.html",
  "motion.js",
  "signal.js",
  "ui.css",
  "assets/favicon.svg",
  "assets/studio-mark.png",
  "assets/studio-01.png",
  "assets/studio-02.png",
  "assets/studio-03.png",
  "assets/gsap.min.js",
  "assets/ScrollTrigger.min.js",
  "assets/IS.woff2",
  "assets/IS-LICENSE.txt",
  "assets/mono.woff2",
  "assets/mono-LICENSE.txt",
  "assets/Lucide-LICENSE.txt",
  "docs/data.md",
  "docs/experiments.md",
  "docs/serving.md",
];

function verifyFile(file) {
  const source = join(publicDir, file);
  assert.equal(fs.realpathSync(source), source, "不允许符号链接 " + file);
  assert(fs.statSync(source).isFile(), "不是普通文件 " + file);
}

function stage() {
  files.forEach(verifyFile);
  const output = join(root, "output");
  fs.mkdirSync(output, { recursive: true });
  assert.equal(fs.realpathSync(output), output, "输出目录不能是符号链接");
  const target = join(output, "pages");
  fs.rmSync(target, { recursive: true, force: true });
  for (const file of files) {
    const destination = join(target, file);
    fs.mkdirSync(dirname(destination), { recursive: true });
    fs.copyFileSync(
      join(publicDir, file),
      destination,
      fs.constants.COPYFILE_EXCL,
    );
  }
  console.log("已导出 " + files.length + " 个静态文件到 website/output/pages/");
}

module.exports = { files, verifyFile };
if (require.main === module) stage();
