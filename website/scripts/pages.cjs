const assert = require("node:assert/strict");
const { createHash } = require("node:crypto");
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
  "sources.css",
  "sources.js",
  "features.css",
  "features.js",
  "films.js",
  "example.js",
  "example.css",
  "assets/favicon.svg",
  "assets/studio-mark.png",
  "assets/studio-01.png",
  "assets/studio-02.png",
  "assets/studio-03.png",
  "assets/studio-04.png",
  "assets/studio-05.png",
  "assets/studio-06.png",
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
  // Version dependencies first so a changed font also updates the CSS URL.
  // Keep the same relative paths for both project Pages and custom domains.
  function version(file, pattern) {
    const path = join(target, file);
    const content = fs.readFileSync(path, "utf8");
    const result = content.replace(pattern, (_, prefix, url, quote) => {
      assert(files.includes(url), "资源不在发布清单中 " + url);
      const hash = createHash("sha256")
        .update(fs.readFileSync(join(target, url)))
        .digest("hex")
        .slice(0, 12);
      return prefix + url + "?v=" + hash + quote;
    });
    fs.writeFileSync(path, result);
  }
  version("ui.css", /(url\(["'])(assets\/[^"']+)(["'])/g);
  version(
    "index.html",
    /((?:href|src)=["'])((?:assets\/|docs\/)[^"']+|[\w-]+\.(?:css|js))(["'])/g,
  );
  console.log("已导出 " + files.length + " 个静态文件到 website/output/pages/");
}

module.exports = { files, verifyFile };
if (require.main === module) stage();
