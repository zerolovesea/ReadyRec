const assert = require("node:assert/strict");
require("../public/films.js");
require("../public/objectives.js");

const tasks = globalThis.ReadyRecObjectives;
const { train, viewers } = globalThis.ReadyRecFilms;
assert.deepEqual(Object.keys(tasks), [
  "strategy",
  "recommendation",
  "classification",
  "regression",
  "clustering",
  "anomaly",
  "selection",
]);
for (const task of Object.values(tasks)) {
  assert.throws(() => task.run(-1), RangeError);
  assert.throws(() => task.run(3), RangeError);
  const results = task.choices.map((_, i) => task.run(i));
  assert.equal(
    new Set(results.map((result) => JSON.stringify(result))).size,
    3,
  );
  for (const [i, result] of results.entries()) {
    assert.deepEqual(task.run(i), result);
    assert.equal(result.metrics.length, 2);
    assert.equal(result.columns.length, 3);
    assert.ok(result.rows.length >= 3);
    for (const row of result.rows) {
      assert.equal(row.length, 4);
      assert.ok(row[3] >= 0 && row[3] <= 1);
      assert.ok(row.slice(0, 3).every((value) => value.length > 0));
    }
  }
}
for (let i = 0; i < 3; i++) {
  for (const key of ["strategy", "recommendation"]) {
    const model =
      key === "strategy" ? ["popular", "content", "hybrid"][i] : "rank";
    const run = train(4, { epochs: key === "strategy" ? 20 : [10, 20, 40][i] });
    const rows = tasks[key].run(i).rows;
    assert.deepEqual(
      rows.map((r) => r[0]),
      run.recommend(viewers[0].id, model).map((m) => m.title),
    );
    assert.equal(
      tasks[key].run(i).metrics[0][1],
      Math.round(run.metrics[model].hit * 100) + "%",
    );
  }
  const binary = tasks.classification.run(i);
  for (const row of binary.rows)
    assert.equal(row[1] === "喜欢", row[3] >= [0.4, 0.6, 0.8][i]);
  const [mae, rmse] = tasks.regression.run(i).metrics.map((m) => Number(m[1]));
  assert.ok(rmse >= mae && mae > 0);
  assert.equal(tasks.clustering.run(i).metrics[0][1], 2 + i + " 组");
  assert.equal(
    tasks.anomaly.run(i).rows.filter((r) => r[1] === "待复核").length,
    i + 1,
  );
  const selected = tasks.selection.run(i);
  assert.equal(
    selected.metrics[0][1],
    selected.rows.filter((r) => r[1] === "保留").length + " 项",
  );
}
console.log("七类任务 21 组配置、阈值、名单与指标校验通过");
