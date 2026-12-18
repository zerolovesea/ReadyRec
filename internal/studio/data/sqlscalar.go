package data

import (
	"context"
	"math"
	"time"
)

const (
	scalarDialect = "scalar-v1"
	maxScalarWork = 32000000
)

// Apply the same parser and evaluator to preview, version sealing and replay.
// CPU work is bounded independently of the parent request's cancellation.
var scalarWorkers = make(chan struct{}, 2)

type scalarPlan struct {
	Name     string `json:"name"`
	Dialect  string `json:"dialect"`
	Rows     int    `json:"rows"`
	TreeSize int    `json:"tree_size"`
}

func (e *sqlExpr) size() int {
	count := 1
	for _, arg := range e.args {
		count += arg.size()
	}
	return count
}

// Predicates are statically distinguished in the syntax tree. Null remains
// separate from zero for both numeric results and three-valued logic.
type scalar struct {
	value float64
	valid bool
}

func predicate(v bool) scalar {
	if v {
		return scalar{1, true}
	}
	return scalar{0, true}
}
func finiteScalar(x float64) bool { return math.Abs(x) <= 1e100 }

func (e *sqlExpr) eval(in [2]scalar) (scalar, error) {
	var null scalar
	switch e.op {
	case "X":
		return in[0], nil
	case "Y":
		return in[1], nil
	case "#number", "#param":
		return scalar{e.value, true}, nil
	case "NULL":
		return null, nil
	case "COALESCE":
		for _, arg := range e.args {
			value, err := arg.eval(in)
			if err != nil || value.valid {
				return value, err
			}
		}
		return null, nil
	}
	left, err := e.args[0].eval(in)
	if err != nil {
		return null, err
	}
	switch e.op {
	case "CASE":
		if left.valid && left.value != 0 {
			return e.args[1].eval(in)
		}
		return e.args[2].eval(in)
	case "IS":
		return predicate(!left.valid), nil
	case "IS NOT":
		return predicate(left.valid), nil
	case "AND":
		if left.valid && left.value == 0 {
			return predicate(false), nil
		}
	case "OR":
		if left.valid && left.value != 0 {
			return predicate(true), nil
		}
	}
	x := left.value
	if len(e.args) == 1 {
		if !left.valid {
			return null, nil
		}
		switch e.op {
		case "NOT":
			return predicate(x == 0), nil
		case "+":
		case "-":
			x = -x
		case "ABS":
			x = math.Abs(x)
		case "ROUND":
			x = math.Round(x)
		case "CEIL":
			x = math.Ceil(x)
		case "FLOOR":
			x = math.Floor(x)
		case "SQRT":
			x = math.Sqrt(x)
		case "LN":
			x = math.Log(x)
		case "EXP":
			x = math.Exp(x)
		default:
			return null, e.problem("不支持的一元表达式")
		}
	} else {
		right, err := e.args[1].eval(in)
		if err != nil {
			return null, err
		}
		y := right.value
		switch e.op {
		case "AND":
			if right.valid && y == 0 {
				return predicate(false), nil
			}
		case "OR":
			if right.valid && y != 0 {
				return predicate(true), nil
			}
		case "NULLIF":
			if left.valid && right.valid && x == y {
				return null, nil
			}
			return left, nil
		}
		if !left.valid || !right.valid {
			return null, nil
		}
		switch e.op {
		case "AND", "OR":
			return right, nil
		case "=":
			return predicate(x == y), nil
		case "<>", "!=":
			return predicate(x != y), nil
		case "<":
			return predicate(x < y), nil
		case ">":
			return predicate(x > y), nil
		case "<=":
			return predicate(x <= y), nil
		case ">=":
			return predicate(x >= y), nil
		case "+":
			x += y
		case "-":
			x -= y
		case "*":
			x *= y
		case "/":
			if y == 0 {
				return null, e.problem("除数为零，请使用 NULLIF 和 COALESCE")
			}
			x /= y
		case "POWER":
			x = math.Pow(x, y)
		case "LEAST":
			x = math.Min(x, y)
		case "GREATEST":
			x = math.Max(x, y)
		default:
			return null, e.problem("不支持的二元表达式")
		}
	}
	if !finiteScalar(x) {
		return null, e.problem("计算结果超出有限数值范围，请检查函数定义域")
	}
	return scalar{x, true}, nil
}

func runScalar(ctx context.Context, rows []timed, n Node, out int, d *Dataset, x, y operand) error {
	root, err := compileSQL(n)
	if err != nil {
		return invalid("特征 %s，%s", n.Name, err)
	}
	plan := scalarPlan{Name: n.Name, Dialect: scalarDialect, Rows: len(rows), TreeSize: root.size()}
	work := plan.Rows * plan.TreeSize
	for _, other := range d.plans {
		work += other.Rows * other.TreeSize
	}
	if work > maxScalarWork {
		return invalid("SQL 计算超过本机预算，请减少行数或简化表达式")
	}
	d.plans = append(d.plans, plan)
	for i, row := range rows {
		if i%256 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		var inputs [2]scalar
		for port, source := range [2]operand{x, y} {
			if source == nil {
				continue
			}
			text := source(row)
			if text == "" {
				continue
			}
			value, ok := number(text)
			if !ok {
				return invalid("特征 %s，样本 %s 的 %s 需要数值，文本列可先做哈希编码", n.Name, row.row.ID, []string{"X", "Y"}[port])
			}
			inputs[port] = scalar{value, true}
		}
		v, err := root.eval(inputs)
		if err != nil {
			return invalid("特征 %s，样本 %s，%s", n.Name, row.row.ID, err)
		}
		if !v.valid {
			return invalid("特征 %s，样本 %s 结果为空，请用 COALESCE 指定缺失值处理", n.Name, row.row.ID)
		}
		row.row.X[out] = v.value
	}
	return nil
}

func (r Recipe) hasSQL() bool {
	for _, n := range r.Nodes {
		if n.Op == "sql" {
			return true
		}
	}
	return false
}

func (r Recipe) evaluateSQLBounded(ctx context.Context, s evaluateInput, preview bool) (*Dataset, error) {
	timeout := 15 * time.Second
	if preview {
		timeout = 4 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case scalarWorkers <- struct{}{}:
		defer func() { <-scalarWorkers }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return s(ctx)
}

type evaluateInput func(context.Context) (*Dataset, error)
