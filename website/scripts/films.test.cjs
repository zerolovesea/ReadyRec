const assert = require("node:assert/strict");
require("../public/films.js");
require("../public/scenarios.js");
const { viewers, movies, ratings } = globalThis.ReadyRecFilms;
// Keep the original independent movie reference in its native field names.
const train = (threshold, {ratings: rows, ...config} = {}) => {
  const run = globalThis.ReadyRecScenarios.film.train(threshold, {
    ...config, events: rows?.map(({userId, movieId, rating, time}) =>
      ({userId, itemId:movieId, level:rating, time}))
  });
  return {...run, recommend: (...args) => run.recommend(...args)
    .map(({category, ...rest})=>({...rest,genre:category}))};
};
const ids = (rows) => rows.map(({ id }) => id);
const genres = new Map(movies.map((m) => [m.id, m.genre]));
const users = new Set(ids(viewers));
assert.equal(users.size, viewers.length);
assert.ok(users.size >= 12 && users.size <= 30);
assert.equal(genres.size, movies.length);
for (const movie of movies) {
  assert.ok(movie.title && movie.genre);
  assert.ok(["city", "sea", "sci-fi", "adventure", "forest"].includes(movie.cover));
}
for (const row of ratings) {
  assert.ok(users.has(row.userId) && genres.has(row.movieId));
  assert.ok(Number.isInteger(row.rating) && row.rating >= 1 && row.rating <= 5);
}
assert.equal(new Set(ratings.map((r) => r.userId + "/" + r.movieId)).size, ratings.length);

const models = ["popular", "content", "hybrid", "rank"];
const close = (a, b) => assert.ok(Math.abs(a - b) < 1e-12, a + " != " + b);

// Deliberately scan the raw table for every feature. The application instead
// maintains incremental indexes. Strict '<' excludes both the target itself
// and all other ratings at its timestamp, even when the input is shuffled.
function reference(rows, threshold, epochs) {
  const cutoff = Math.max(...rows.map((r) => r.time));
  const test = rows.filter((r) => r.time === cutoff);
  const history = rows.filter((r) => r.time < cutoff);
  const liked = history.filter((r) => r.rating >= threshold);
  assert.equal(test.length, users.size);
  assert.deepEqual(new Set(test.map((r) => r.userId)), users);
  assert.ok(test.every((r) => r.rating === 5));

  function features(userId, movieId, time) {
    const past = liked.filter((r) => r.time < time);
    return [
      1,
      past.filter((r) => r.userId === userId && genres.get(r.movieId) === genres.get(movieId)).length,
      past.filter((r) => r.movieId === movieId).length,
    ];
  }
  // Independent, unsharded reference for every epoch, using log probabilities.
  const examples = history.map((r) => ({
    x: features(r.userId, r.movieId, r.time), target: Number(r.rating >= threshold),
  }));
  let beta = [0, 0, 0];
  function predict(x) {
    const odds = Math.exp(x.reduce((sum, v, j) => sum + v * beta[j], 0));
    return odds / (1 + odds);
  }
  const loss = [];
  for (let i = 0; i < epochs; i++) {
    const errors = examples.map(({ x, target }) => target - predict(x));
    beta = beta.map((w, j) => {
      const sum = examples.reduce((s, { x }, k) => s + errors[k] * x[j], 0);
      return w + sum / (2 * examples.length);
    });
    const costs = examples.map(({ x, target }) => -Math.log(target ? predict(x) : 1 - predict(x)));
    loss.push(costs.reduce((sum, v) => sum + v, 0) / costs.length);
  }

  // The short training window never erases older films from the watch history.
  const watched = rows.length === 100 ? ratings : rows;
  function lists(userId, delivery) {
    const seen = (delivery ? watched : history).filter((r) => r.userId === userId).map((r) => r.movieId);
    const candidates = ids(movies).filter((id) => !seen.includes(id));
    const data = new Map(candidates.map((id) => [id, features(userId, id, cutoff)]));
    const best = (score) => [...candidates].sort((a, b) =>
      score(b) - score(a) || a.localeCompare(b)).slice(0, 10);
    const popular = best((id) => data.get(id)[2]);
    const content = best((id) => data.get(id)[1] * (users.size + 1) + data.get(id)[2]);
    const reciprocal = (list, id) => list.includes(id) ? 1 / (61 + list.indexOf(id)) : 0;
    const hybrid = best((id) => reciprocal(popular, id) + reciprocal(content, id));
    const rank = [...hybrid].sort((a, b) => predict(data.get(b)) - predict(data.get(a)));
    return { popular, content, hybrid, rank };
  }

  const metrics = {};
  const evaluation = test.map((row) => ({ ...row, lists: lists(row.userId, false) }));
  for (const model of models) {
    const hits = evaluation.map((r) => r.lists[model].slice(0, 3).indexOf(r.movieId))
      .filter((n) => n >= 0);
    const gain = hits.reduce((sum, n) => sum + 1 / Math.log2(n + 2), 0);
    metrics[model] = { hit: hits.length / test.length, ndcg: gain / test.length };
  }
  return {
    loss, metrics, trainCount: history.length, testCount: test.length, positiveCount: liked.length,
    watched, delivery: new Map(test.map(({ userId }) => [userId, lists(userId, true)])),
  };
}

function check(result, expected) {
  for (const key of ["trainCount", "testCount", "positiveCount"])
    assert.equal(result[key], expected[key]);
  assert.equal(result.loss.length, expected.loss.length);
  result.loss.forEach((value, i) => close(value, expected.loss[i]));
  for (const model of models) {
    assert.equal(result.metrics[model].hit, expected.metrics[model].hit);
    close(result.metrics[model].ndcg, expected.metrics[model].ndcg);
    for (const [userId, lists] of expected.delivery) {
      const delivered = result.recommend(userId, model);
      assert.deepEqual(ids(delivered), lists[model].slice(0, 3));
      for (const { reason, value, ...movie } of delivered) {
        assert.ok(Number.isFinite(value) && value >= 0);
        assert.ok(!expected.watched.some((r) => r.userId === userId && r.movieId === movie.id));
        assert.ok(reason.trim());
        assert.deepEqual(movie, movies.find((m) => m.id === movie.id));
      }
    }
  }
}

assert.equal(ratings.length, 140);
assert.equal(new Set(ratings.slice(-100).map((r) => r.time)).size, 5);
for (const rows of [ratings, ratings.slice(-100)]) {
  for (const threshold of [4, 5]) {
    for (const epochs of [10, 20, 40]) {
      const expected = reference(rows, threshold, epochs);
      const baseline = train(threshold, { epochs, ratings: rows });
      assert.ok(baseline.loss.at(-1) < baseline.loss[0]);
      check(baseline, expected);
      for (const shards of [2, 4]) {
        const run = train(threshold, { epochs, ratings: rows, shards });
        check(run, expected);
        assert.deepEqual(run.metrics, baseline.metrics);
      }
    }
  }
}

const four = train(4);
const five = train(5);
check(four, reference(ratings, 4, 20));
check(five, reference(ratings, 5, 20));
check(train(4, { ratings: [...ratings].reverse() }), reference(ratings, 4, 20));
assert.ok(four.positiveCount > five.positiveCount);
assert.notDeepEqual(four.metrics, five.metrics);
const examples = viewers.slice(0, 3).map(({ id }) => {
  const content = four.recommend(id, "content");
  assert.notDeepEqual(ids(content), ids(four.recommend(id, "popular")));
  assert.notDeepEqual(ids(content), ids(five.recommend(id, "content")));
  return content[0].genre;
});
assert.equal(new Set(examples).size, examples.length);

// Substitute an unseen movie in a future label. Evaluation must change, but
// training losses and every other viewer's output must stay identical.
const changed = ratings.map((r) => r.time === ratings.at(-1).time && r.userId === "U01"
  ? { ...r, movieId: "M20" } : r);
const retrained = train(4, { ratings: changed });
check(retrained, reference(changed, 4, 20));
assert.deepEqual(retrained.loss, four.loss);
assert.notDeepEqual(retrained.metrics, four.metrics);
for (const viewer of viewers.slice(1))
  for (const model of models)
    assert.deepEqual(retrained.recommend(viewer.id, model), four.recommend(viewer.id, model));

assert.throws(() => train(4, { ratings: ratings.slice(0, -1) }));
assert.throws(() => train(4, { epochs: 0 }), RangeError);
assert.throws(() => train(4, { shards: 3 }), RangeError);
console.log("电影推荐四种模型、时间切分、精排损失、分片与离线名单校验通过");
