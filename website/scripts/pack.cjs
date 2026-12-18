const { readFileSync, writeFileSync } = require("node:fs");
const { join } = require("node:path");

const read = (file) => readFileSync(join(__dirname, "../public", file));
const types = {
  png: "image/png",
  svg: "image/svg+xml",
  woff2: "font/woff2",
  md: "text/markdown",
  txt: "text/plain",
};
function embed(path) {
  const type = types[path.split(".").pop()];
  if (!type) throw new Error("未知资源类型 " + path);
  return "data:" + type + ";base64," + read(path).toString("base64");
}

function pack() {
  const css = (file) =>
    read(file)
      .toString()
      .replace(
        /url\(["']?(assets\/[\w.-]+)["']?\)/g,
        (_, path) => 'url("' + embed(path) + '")',
      );
  const script = (path) =>
    read(path)
      .toString()
      .replace(/^ \* +$/gm, " *")
      .replace(/<\/script/gi, "<\\/script");
  const legal = ["Lucide", "IS", "mono"].map((name) =>
    read("assets/" + name + "-LICENSE.txt").toString(),
  );
  return (
    read("index.html")
      .toString()
      .replace(
        /<script src="((?:assets\/)?[\w.-]+\.js)"><\/script>/g,
        (_, path) => "<script>\n" + script(path) + "</script>",
      )
      .replace(
        /(href|src)="((?:assets|docs)\/[\w.-]+)"/g,
        (_, kind, file) => kind + '="' + embed(file) + '"',
      )
      .replace(
        /<link rel="stylesheet" href="([\w-]+\.css)">/g,
        (_, file) => "<style>\n" + css(file) + "</style>",
      ) +
    "\n<!--\n" +
    legal.join("\n").replaceAll("--", "–") +
    "\n-->\n"
  );
}

module.exports = { pack };
if (require.main === module)
  writeFileSync(join(__dirname, "../design/ReadyRec-v3.html"), pack());
