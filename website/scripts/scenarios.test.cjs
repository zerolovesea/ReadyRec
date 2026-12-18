const assert = require("node:assert/strict");
require("../public/films.js");
require("../public/scenarios.js");
const scenes = globalThis.ReadyRecScenarios;
assert.deepEqual(Object.keys(scenes), ["shop", "reading", "film"]);
for (const [name, data] of Object.entries(scenes)) {
  const { people, items, events, train } = data;
  assert.equal(events.length, 140);
  assert.equal(
    new Set(events.map((r) => r.userId + "/" + r.itemId)).size,
    events.length,
  );
  for (const row of events) {
    if (name === "shop")
      assert.equal(row.action, data.labels.actions[row.level - 1]);
    if (name === "reading") {
      assert.equal(row.progress >= 80, row.level >= 4);
      assert.equal(row.progress === 100, row.level === 5);
    }
    assert.ok(row.target > 0 && row.target <= data.labels.maxY);
  }
  for (const days of [5, 7]) {
    const selected = events.slice(-people.length * days);
    const history = selected.slice(0, -people.length);
    const test = selected.slice(-people.length);
    for (const threshold of [4, 5]) {
      const run = train(threshold, { events: selected });
      const positive = history.filter((r) => r.level >= threshold);
      assert.equal(run.trainCount, history.length);
      assert.equal(run.testCount, test.length);
      assert.equal(run.positiveCount, positive.length);

      // Independent binary vectors, rather than the engine's inverted index.
      const vectors = new Map(
        items.map(({ id }) => [
          id,
          people.map((p) =>
            Number(positive.some((e) => e.userId === p.id && e.itemId === id)),
          ),
        ]),
      );
      const dot = (a, b) => a.reduce((sum, x, i) => sum + x * b[i], 0);
      const length = (a) => Math.sqrt(dot(a, a));
      let hits = 0,
        gain = 0;
      for (const { userId, itemId } of test) {
        const forUser = (rows) =>
          rows.filter((e) => e.userId === userId).map((e) => e.itemId);
        const seeds = forUser(positive)
          .reverse()
          .map((id) => vectors.get(id));
        const list = items
          .map(({ id }) => {
            const v = vectors.get(id);
            const score = seeds.reduce(
              (sum, s, i) =>
                sum +
                (length(v) ? dot(s, v) / (length(s) * length(v) * (i + 1)) : 0),
              0,
            );
            return { id, score, pop: dot(v, v) };
          })
          .sort(
            (a, b) =>
              b.score - a.score || b.pop - a.pop || a.id.localeCompare(b.id),
          );
        const top = (rows) =>
          list.filter((r) => !forUser(rows).includes(r.id)).slice(0, 3);
        const rank = top(history).findIndex((r) => r.id === itemId);
        if (rank >= 0) {
          hits++;
          gain += 1 / Math.log2(rank + 2);
        }
        const delivered = run.recommend(userId, "itemcf");
        top(events).forEach(({ id, score }, i) => {
          assert.equal(delivered[i].id, id);
          assert(Math.abs(delivered[i].value - score) < 1e-10);
          assert.equal(delivered[i].reason === "热门补位", score === 0);
        });
        for (const model of Object.keys(run.metrics)) {
          const results = run.recommend(userId, model);
          assert.equal(new Set(results.map((e) => e.id)).size, 3);
          assert(results.every((e) => !forUser(events).includes(e.id)));
        }
      }
      assert.equal(run.metrics.itemcf.hit, hits / people.length);
      assert(Math.abs(run.metrics.itemcf.ndcg - gain / people.length) < 1e-10);
    }
  }
}
console.log(
  "三个场景的标签、ItemCF 相似度、留出评估、热门补位和历史过滤校验通过",
);
