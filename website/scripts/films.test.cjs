const assert = require("node:assert/strict");
require("../public/films.js");
const { viewers, movies, ratings, train } = globalThis.ReadyRecFilms;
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

// Verify the shared time boundary independently of the per-viewer split.
const cutoff = Math.max(...ratings.map((r) => r.time));
const history = ratings.filter((r) => r.time < cutoff);
const test = ratings.filter((r) => r.time === cutoff);
assert.equal(test.length, users.size);
assert.deepEqual(new Set(test.map((r) => r.userId)), users);
assert.ok(test.every((r) => r.rating === 5));

function check(threshold) {
  const result = train(threshold);
  const liked = history.filter((r) => r.rating >= threshold);
  assert.equal(result.trainCount, history.length);
  assert.equal(result.testCount, test.length);
  assert.equal(result.positiveCount, liked.length);
  for (const model of ["popular", "content"]) {
    let hits = 0;
    let gain = 0;
    for (const { userId, movieId } of test) {
      const seen = history.filter((r) => r.userId === userId).map((r) => r.movieId);
      // A single genre match outweighs even unanimous popularity. Count from
      // the original rating table, without using the app's training indexes.
      const scores = movies.filter((m) => !seen.includes(m.id)).map((m) => {
        const fans = liked.filter((r) => r.movieId === m.id).length;
        const affinity = model === "popular" ? 0 : liked.filter(
          (r) => r.userId === userId && genres.get(r.movieId) === m.genre,
        ).length;
        return { id: m.id, score: affinity * (users.size + 1) + fans };
      });
      const order = ids(scores.sort((a, b) => b.score - a.score || a.id.localeCompare(b.id)));
      const rank = order.indexOf(movieId) + 1;
      assert.ok(rank > 0, "The held-out movie must remain eligible during evaluation");
      if (rank <= 3) {
        hits++;
        gain += 1 / Math.log2(rank + 1);
      }
      const delivered = result.recommend(userId, model);
      assert.deepEqual(ids(delivered), order.filter((id) => id !== movieId).slice(0, 3));
      for (const { reason, ...movie } of delivered) {
        assert.ok(reason.trim());
        assert.deepEqual(movie, movies.find((m) => m.id === movie.id));
      }
    }
    assert.equal(result.metrics[model].hit, hits / test.length);
    assert.ok(Math.abs(result.metrics[model].ndcg - gain / test.length) < 1e-12);
  }
  return result;
}

const four = check(4);
ratings.reverse(); // Training must use timestamps, not input array order.
assert.deepEqual(check(4).metrics, four.metrics);
const five = check(5);
assert.ok(four.positiveCount > five.positiveCount);
assert.notDeepEqual(four.metrics, five.metrics);
const examples = viewers.slice(0, 3).map(({ id }) => {
  const content = four.recommend(id, "content");
  assert.notDeepEqual(ids(content), ids(four.recommend(id, "popular")));
  assert.notDeepEqual(ids(content), ids(five.recommend(id, "content")));
  return content[0].genre;
});
assert.equal(new Set(examples).size, examples.length);

// Change only future labels. Scores fitted on the first six nights must
// remain intact, while evaluation must reflect the new targets.
const changed = test[0];
const original = changed.movieId;
const alternatives = movies.filter((m) =>
  !ratings.some((r) => r.userId === changed.userId && r.movieId === m.id),
);
let updated = false;
for (const { id } of alternatives) {
  changed.movieId = id;
  const retrained = check(4);
  for (const viewer of viewers.slice(1)) {
    for (const model of ["popular", "content"]) {
      assert.deepEqual(retrained.recommend(viewer.id, model), four.recommend(viewer.id, model));
    }
  }
  if (retrained.metrics.content.ndcg !== four.metrics.content.ndcg) updated = true;
}
changed.movieId = original;
assert.ok(updated, "Metrics must respond to new holdout labels");
console.log("电影推荐计算、时间切分与离线名单校验通过");
