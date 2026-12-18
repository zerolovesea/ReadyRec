package trainer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"

	"readyrec/internal/dataset/history"
	"readyrec/internal/engine/course"
	"readyrec/internal/studio/data"
)

type edge struct {
	Item   string  `json:"item"`
	Weight float64 `json:"weight"`
}

type recIndex struct {
	Groups    map[string]string `json:"groups"`
	Popular   []edge            `json:"popular"`
	Neighbors map[string][]edge `json:"neighbors"`
}

type counts struct{ total, positives int }
type profile struct {
	user  counts
	group map[string]counts
	seen  map[string]bool
	seeds []string
}

type observations struct {
	users map[string]*profile
	items map[string]counts
}

func observationsFor(rows []data.Sample) *observations {
	o := &observations{map[string]*profile{}, map[string]counts{}}
	for _, r := range rows {
		o.add(r)
	}
	return o
}
func (o *observations) user(user string) *profile {
	if o.users[user] == nil {
		o.users[user] = &profile{group: map[string]counts{}, seen: map[string]bool{}}
	}
	return o.users[user]
}
func (o *observations) add(r data.Sample) {
	u := o.user(r.User)
	if r.Weight == 0 {
		return
	}
	u.seen[r.Item] = true
	v, g := o.items[r.Item], u.group[r.Group]
	v.total++
	g.total++
	u.user.total++
	if r.Y == 1 {
		u.user.positives++
		v.positives++
		g.positives++
		u.seeds = append(u.seeds, r.Item)
	}
	u.group[r.Group] = g
	o.items[r.Item] = v
}

// rankFeatures are strictly lagged rates, not predictions from a model trained on
// the same target. Equal timestamps are handled as a group before any updates.
func (o *observations) rankFeatures(user, item, group string) []float64 {
	rate := func(c counts) float64 { return float64(c.positives+1) / float64(c.total+2) }
	u := o.user(user)
	it, g := o.items[item], u.group[group]
	return []float64{rate(u.user), rate(it), rate(g), math.Log1p(float64(it.total)), math.Log1p(float64(g.total))}
}

func rankedDataset(rows []data.Sample) *data.Dataset {
	d := &data.Dataset{Columns: []string{"user_rate", "item_rate", "group_rate", "item_count", "group_count"}}
	o := observationsFor(nil)
	// A delayed rating cannot influence features while it is still unavailable.
	available := split(rows, "train")
	slices.SortStableFunc(available, func(a, b data.Sample) int { return cmp.Compare(max(a.Time, a.Known), max(b.Time, b.Known)) })
	n := 0
	for _, r := range rows {
		if r.Split == "test" {
			continue
		}
		for n < len(available) && available[n].Time < r.Time && available[n].Known <= r.Time {
			o.add(available[n])
			n++
		}
		r.X = o.rankFeatures(r.User, r.Item, r.Group)
		d.Rows = append(d.Rows, r)
	}
	return d
}
func chronological(rows []data.Sample) []data.Sample {
	sorted := slices.Clone(rows)
	slices.SortFunc(sorted, func(a, b data.Sample) int {
		if t := cmp.Compare(a.Time, b.Time); t != 0 {
			return t
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return sorted
}

func routes(c Config) []string {
	if len(c.Params.Routes) > 0 {
		return c.Params.Routes
	}
	return []string{c.Algorithm}
}

func fitRecommendation(ctx context.Context, m *model, d *data.Dataset, emit report) error {
	rows := chronological(d.Rows)
	train := split(rows, "train")
	byUser := map[string][]history.Event{}
	x := &recIndex{Groups: map[string]string{}, Neighbors: map[string][]edge{}}
	catalog := map[string]history.Version{}
	for _, r := range train {
		if g, ok := x.Groups[r.Item]; ok && g != r.Group {
			return errors.New("物品所属分组在训练快照中不唯一")
		}
		x.Groups[r.Item] = r.Group
		catalog[r.Item] = history.Version{Active: true, Group: r.Group}
		if r.Y == 1 {
			byUser[r.User] = append(byUser[r.User], history.Event{ID: r.ID, Subject: r.User, Item: r.Item, At: r.Time, Scene: "home"})
		}
	}
	if len(byUser) == 0 {
		return errors.New("训练分区没有正反馈，无法建立候选索引")
	}
	if slices.Contains(routes(m.Config), "content") {
		found := false
		for _, g := range x.Groups {
			if g != "" {
				found = true
				break
			}
		}
		if !found {
			return errors.New("内容召回需要物品分组，请设置电影类型或移除该路")
		}
	}
	// Reuse the installed engine's distinct-user popularity, cosine co-occurrence
	// and bounded top-100 neighbor lists, avoiding another ItemCF implementation.
	scene := course.Scene{}
	if slices.Contains(routes(m.Config), "itemcf") {
		scene.Recall = []course.Route{{Name: "item_cf", Params: map[string]any{"unit": "subject"}}}
	}
	tr := course.NewTrainer(scene)
	for _, user := range slices.Sorted(maps.Keys(byUser)) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := tr.Add(byUser[user], []string{"home"}, catalog); err != nil {
			return errors.New("协同矩阵超过本机预算，请减少物品或历史样本")
		}
	}
	weights, _ := tr.Finish("home")
	for _, v := range weights {
		e := edge{v.Item, v.Score}
		if v.Seed == "" {
			x.Popular = append(x.Popular, e)
		} else {
			x.Neighbors[v.Seed] = append(x.Neighbors[v.Seed], e)
		}
	}
	m.Index = x
	if err := emit(metrics{"index/items": float64(len(x.Groups)), "index/users": float64(len(byUser))}, fmt.Sprintf("完成召回索引，共 %d 个物品与 %d 个正反馈主体", len(x.Groups), len(byUser))); err != nil {
		return err
	}
	if m.Config.Algorithm == "rank_lr" || m.Config.Algorithm == "rank_fm" {
		rank := rankedDataset(rows)
		return fitNumeric(ctx, m, rank, emit)
	}
	return nil
}

func ordered(scores map[string]float64, limit int) []edge {
	out := make([]edge, 0, len(scores))
	for item, score := range scores {
		out = append(out, edge{item, score})
	}
	slices.SortFunc(out, func(a, b edge) int {
		if d := cmp.Compare(b.Weight, a.Weight); d != 0 {
			return d
		}
		return cmp.Compare(a.Item, b.Item)
	})
	return out[:min(limit, len(out))]
}

func (x *recIndex) recall(u *profile, route string, limit int) []edge {
	scores := map[string]float64{}
	switch route {
	case "popular":
		var out []edge
		for _, e := range x.Popular {
			if u.seen[e.Item] {
				continue
			}
			out = append(out, e)
			if len(out) == min(limit, 30) {
				break
			}
		}
		return out
	case "itemcf":
		n := len(u.seeds)
		for i := 0; i < min(50, n); i++ {
			for _, e := range x.Neighbors[u.seeds[n-1-i]] {
				if !u.seen[e.Item] {
					scores[e.Item] += e.Weight / float64(i+1)
				}
			}
		}
	case "content":
		limit = min(limit, 50)
		for _, e := range x.Popular {
			if u.seen[e.Item] {
				continue
			}
			g := x.Groups[e.Item]
			if v := u.group[g]; g != "" && v.positives > 0 {
				scores[e.Item] = float64(v.positives) + 1 - 1/(1+e.Weight)
			}
		}
	}
	return ordered(scores, limit)
}

func (m *model) recommend(user string, o *observations) []Prediction {
	u := o.user(user)
	pool := m.Config.Params.Pool
	scores := map[string]float64{}
	from := routes(m.Config)
	for _, route := range from {
		for i, e := range m.Index.recall(u, route, pool) {
			if len(from) > 1 {
				scores[e.Item] += 1 / float64(61+i)
			} else {
				scores[e.Item] = e.Weight
			}
		}
	}
	shortlist := ordered(scores, pool)
	if m.Config.Algorithm == "rank_lr" || m.Config.Algorithm == "rank_fm" {
		// Fusion chooses the candidate set, not a second source of ranking
		// scores. Otherwise a discarded item's RRF score may exceed the
		// probabilities of the evaluated candidates and bypass the ranker.
		clear(scores)
		for _, e := range shortlist {
			f := o.rankFeatures(user, e.Item, m.Index.Groups[e.Item])
			scores[e.Item] = m.score(m.transform(f))
		}
		shortlist = ordered(scores, pool)
	}
	out := make([]Prediction, 0, len(shortlist))
	for i, e := range shortlist {
		out = append(out, Prediction{user, e.Item, m.Index.Groups[e.Item], e.Weight, i + 1})
	}
	return out
}

// evaluateRanking treats unseen, reachable positives as a set. Users with no
// reachable targets are not silently mixed into the denominator.
func evaluateRanking(ctx context.Context, m *model, prior, truth []data.Sample, paired map[string]contribution) (metrics, error) {
	o := observationsFor(prior)
	targets := map[string]map[string]bool{}
	var excluded int
	for _, r := range truth {
		if r.Y != 1 || r.Weight == 0 {
			continue
		}
		if _, ok := m.Index.Groups[r.Item]; !ok || o.user(r.User).seen[r.Item] {
			excluded++
			continue
		}
		if targets[r.User] == nil {
			targets[r.User] = map[string]bool{}
		}
		targets[r.User][r.Item] = true
	}
	k := m.Config.Params.TopK
	out := metrics{"subjects": float64(len(targets)), "excluded": float64(excluded)}
	if len(targets) == 0 {
		return out, nil
	}
	seen := map[string]bool{}
	var recall, hr, mrr, ap, ndcg float64
	for _, user := range slices.Sorted(maps.Keys(targets)) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		group := map[string]int{}
		var n, hits int
		var dcg, idcg, prec float64
		y := targets[user]
		if paired != nil {
			paired[user] = contribution{weight: 1}
		}
		for i := 1; i <= min(len(y), k); i++ {
			idcg += 1 / math.Log2(float64(i+1))
		}
		for _, p := range m.recommend(user, o) {
			if p.Group != "" && group[p.Group] >= m.Config.Params.GroupLimit {
				continue
			}
			group[p.Group]++
			seen[p.Item] = true
			n++
			if y[p.Item] {
				if hits == 0 {
					mrr += 1 / float64(n)
					if paired != nil {
						paired[user] = contribution{weight: 1, numerator: 1 / float64(n)}
					}
					hr++
				}
				hits++
				prec += float64(hits) / float64(n)
				dcg += 1 / math.Log2(float64(n+1))
			}
			if n == k {
				break
			}
		}
		recall += float64(hits) / float64(len(y))
		ndcg += dcg / idcg
		ap += prec / float64(min(len(y), k))
	}
	for name, v := range map[string]float64{"hr": hr, "recall": recall, "mrr": mrr, "map": ap, "ndcg": ndcg} {
		out[fmt.Sprintf("%s@%d", name, k)] = v / float64(len(targets))
	}
	out["coverage"] = float64(len(seen)) / float64(len(m.Index.Groups))
	return out, nil
}

func predictRecommendation(ctx context.Context, m *model, d *data.Dataset, assess bool) ([]Prediction, metrics, error) {
	rows := chronological(d.Rows)
	out := metrics{}
	if assess {
		train, valid, test := split(rows, "train"), split(rows, "valid"), split(rows, "test")
		for _, cut := range []struct {
			fold         string
			prior, truth []data.Sample
		}{{"valid", train, valid}, {"test", append(slices.Clip(train), valid...), test}} {
			if len(cut.truth) == 0 {
				continue
			}
			measures, err := evaluateRanking(ctx, m, cut.prior, cut.truth, nil)
			if err != nil {
				return nil, nil, err
			}
			out.add(cut.fold, measures)
		}
	}
	o := observationsFor(rows)
	var values []Prediction
	for _, user := range slices.Sorted(maps.Keys(o.users)) {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		result := m.recommend(user, o)
		if len(result) == 0 {
			result = []Prediction{{Subject: user}}
		}
		values = append(values, result...)
	}
	return values, out, nil
}

func predict(ctx context.Context, m *model, d *data.Dataset, assess bool) ([]Prediction, metrics, error) {
	if m.Signature != d.Signature {
		return nil, nil, errors.New("输入特征签名发生变化，需要重新训练")
	}
	if m.Index != nil {
		return predictRecommendation(ctx, m, d, assess)
	}
	if m.Config.Algorithm == "kmeans" {
		return predictClusters(ctx, m, d)
	}
	if m.Config.Params.Forest != nil {
		if err := m.checkForestBundle(d); err != nil {
			return nil, nil, err
		}
		if m.Config.Algorithm == "isolation_forest" {
			return predictAnomalies(ctx, m, d, assess)
		}
	}
	return predictNumeric(ctx, m, d, assess)
}
